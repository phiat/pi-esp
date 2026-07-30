// Package watcher discovers pi sessions and tails their JSONL transcripts.
//
// pi stores one append-only JSONL file per session:
//
//	~/.pi/agent/sessions/--<cwd with / replaced by ->--/<timestamp>_<uuid>.jsonl
//
// Unlike Claude Code there are no per-session subdirectories: no subagent
// files, no background-task output. Hierarchy comes from the session header
// instead — a session created with /fork, /clone, or a subagent extension
// records `parentSession` (the parent's file path), which we use to nest it
// under its parent in the tree.
package watcher

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/phiat/pi-esp/internal/models"
	"github.com/phiat/pi-esp/internal/parser"
)

const (
	// DefaultPollInterval is how often to check for new content in fallback mode
	DefaultPollInterval = 500 * time.Millisecond
	// DefaultActiveWindow is how recent a session must be modified to count as active
	DefaultActiveWindow = 5 * time.Minute
	// ItemChannelBuffer is the buffer size for the Items channel
	ItemChannelBuffer = 100
	// ErrorChannelBuffer is the buffer size for the notification channels
	ErrorChannelBuffer = 10
	// AutoSkipLineThreshold is the total line count above which we auto-skip history
	AutoSkipLineThreshold = 100
	// KeepRecentLines is how many recent lines to show when auto-skipping
	KeepRecentLines = 10
	// CleanupInterval is how often to drop stale file-position entries
	CleanupInterval = 5 * time.Minute
	// FileReadBufferSize is the buffer size for raw file reads (32KB)
	FileReadBufferSize = 32 * 1024
	// ScannerInitBufferSize is the initial JSON line scanner buffer (64KB)
	ScannerInitBufferSize = 64 * 1024
	// ScannerMaxBufferSize is the max JSON line scanner buffer (10MB).
	// pi embeds base64 images inline, so single lines can be large.
	ScannerMaxBufferSize = 10 * 1024 * 1024
	// SessionIDDisplayLength is how many chars of a session UUID to show
	SessionIDDisplayLength = 8
	// RecentActivityThreshold is how recent a session must be to list as "active"
	RecentActivityThreshold = 2 * time.Minute
	// DebounceInterval coalesces rapid write events before reading
	DebounceInterval = 50 * time.Millisecond
	// HeaderScanLimit is how many leading lines to scan for a session header
	HeaderScanLimit = 4
)

// SessionsDir returns pi's session-storage root. An explicit override (from
// --session-dir) wins; otherwise it's <pi config dir>/sessions, where the
// config dir honours $PI_CODING_AGENT_DIR.
func SessionsDir(override string) string {
	if override != "" {
		return override
	}
	return filepath.Join(models.ConfigDir(), "sessions")
}

// decodeProjectDir converts pi's encoded directory name back to a path.
// pi wraps the encoding in double dashes and replaces "/" with "-":
//
//	/home/phiat/lab/jul/pi-esp  →  --home-phiat-lab-jul-pi-esp--
//
// That is lossy for directories containing dashes, so we probe the filesystem
// from right to left to find the real split. This is only a fallback: the
// session header carries the exact cwd.
func decodeProjectDir(encoded string) string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(encoded, "--"), "--")
	trimmed = strings.TrimPrefix(trimmed, "-")
	if trimmed == "" {
		return ""
	}

	parts := strings.Split(trimmed, "-")
	for joinFrom := len(parts) - 1; joinFrom >= 1; joinFrom-- {
		pathPart := strings.Join(parts[:joinFrom], "/")
		dirPart := strings.Join(parts[joinFrom:], "-")
		testPath := "/" + pathPart + "/" + dirPart
		if _, err := os.Stat(testPath); err == nil {
			return pathPart + "/" + dirPart
		}
	}

	return strings.ReplaceAll(trimmed, "-", "/")
}

// sessionIDFromFile extracts the UUID from "<timestamp>_<uuid>.jsonl". Files
// that don't follow the convention fall back to the whole basename.
func sessionIDFromFile(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := strings.LastIndex(base, "_"); i >= 0 && i < len(base)-1 {
		return base[i+1:]
	}
	return base
}

// ShortID truncates a session UUID for display.
func ShortID(id string) string {
	if len(id) <= SessionIDDisplayLength {
		return id
	}
	return id[:SessionIDDisplayLength]
}

// isSessionFile reports whether a path looks like a pi session transcript.
func isSessionFile(path string, info os.FileInfo) bool {
	if info == nil || info.IsDir() {
		return false
	}
	return strings.HasSuffix(path, ".jsonl")
}

// Session is one pi session transcript, plus any sessions forked from it.
type Session struct {
	ID          string
	File        string
	ProjectPath string // cwd from the session header
	ParentFile  string // parentSession from the header ("" for a root session)
	Name        string // session_info display name, if the session has one

	children map[string]string // child session ID → file path
	mu       sync.RWMutex
}

// Children returns a copy of the session's child-session map.
func (s *Session) Children() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string, len(s.children))
	for k, v := range s.children {
		out[k] = v
	}
	return out
}

// NewChildMsg signals that a forked/child session was discovered.
type NewChildMsg struct {
	SessionID string // parent session
	ChildID   string
	Name      string // display label for the child
}

// NewSessionMsg signals that a new top-level session was discovered.
type NewSessionMsg struct {
	SessionID   string
	ProjectPath string
	Name        string
}

// fileCtx maps a watched file back to its session and child context.
type fileCtx struct {
	sessionID string
	childID   string // empty for the session's own file
	name      string
}

// Options configures a Watcher.
type Options struct {
	SessionID    string        // watch only this session (partial UUID ok)
	PollInterval time.Duration // fallback poll interval
	ActiveWindow time.Duration // how recent counts as active
	MaxSessions  int           // 0 = unlimited
	SessionsDir  string        // override for pi's sessions root
	DebugAll     bool          // surface dropped entry types
}

// Watcher monitors pi session files for new content.
type Watcher struct {
	sessionsDir  string
	pollInterval time.Duration
	activeWindow time.Duration
	maxSessions  int
	debugAll     bool

	sessions   map[string]*Session
	removed    map[string]bool // sessions the user dropped; never re-added
	sessionsMu sync.RWMutex

	filePositions map[string]int64 // byte offset per file
	parsers       map[string]*parser.Parser
	filePosMu     sync.RWMutex

	Items      chan parser.StreamItem
	Errors     chan error
	NewSession chan NewSessionMsg
	NewChild   chan NewChildMsg

	ctx         context.Context
	cancel      context.CancelFunc
	watchActive atomic.Bool
	skipHistory atomic.Bool

	fsWatcher      *fsnotify.Watcher
	useFsnotify    bool
	fileContexts   map[string]fileCtx
	fileCtxMu      sync.RWMutex
	debounceTimers map[string]*time.Timer
	debounceMu     sync.Mutex
}

// New creates a watcher. Zero values in Options fall back to the package
// defaults.
func New(opts Options) (*Watcher, error) {
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.ActiveWindow <= 0 {
		opts.ActiveWindow = DefaultActiveWindow
	}

	ctx, cancel := context.WithCancel(context.Background())

	w := &Watcher{
		sessionsDir:    SessionsDir(opts.SessionsDir),
		pollInterval:   opts.PollInterval,
		activeWindow:   opts.ActiveWindow,
		maxSessions:    opts.MaxSessions,
		debugAll:       opts.DebugAll,
		sessions:       make(map[string]*Session),
		removed:        make(map[string]bool),
		filePositions:  make(map[string]int64),
		parsers:        make(map[string]*parser.Parser),
		Items:          make(chan parser.StreamItem, ItemChannelBuffer),
		Errors:         make(chan error, ErrorChannelBuffer),
		NewSession:     make(chan NewSessionMsg, ErrorChannelBuffer),
		NewChild:       make(chan NewChildMsg, ErrorChannelBuffer),
		ctx:            ctx,
		cancel:         cancel,
		fileContexts:   make(map[string]fileCtx),
		debounceTimers: make(map[string]*time.Timer),
	}

	if fsw, err := fsnotify.NewWatcher(); err == nil {
		w.fsWatcher = fsw
		w.useFsnotify = true
	}
	w.watchActive.Store(opts.SessionID == "")

	if opts.SessionID != "" {
		if session, err := w.findSession(opts.SessionID); err == nil {
			w.sessions[session.ID] = session
		}
		// Not found yet is fine — the watch loop will pick it up.
	} else {
		_ = w.discoverActiveSessions()
	}

	return w, nil
}

// SessionsPath returns the directory this watcher scans.
func (w *Watcher) SessionsPath() string { return w.sessionsDir }

// GetSessions returns a copy of the watched session map.
func (w *Watcher) GetSessions() map[string]*Session {
	w.sessionsMu.RLock()
	defer w.sessionsMu.RUnlock()
	out := make(map[string]*Session, len(w.sessions))
	for k, v := range w.sessions {
		out[k] = v
	}
	return out
}

// findSession locates a session by partial ID (or the most recent one when id
// is empty).
func (w *Watcher) findSession(id string) (*Session, error) {
	files, err := w.listSessionFiles()
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no session files found in %s", w.sessionsDir)
	}

	if id == "" {
		return w.buildSession(files[0].path)
	}
	for _, f := range files {
		if strings.Contains(filepath.Base(f.path), id) {
			return w.buildSession(f.path)
		}
	}
	return nil, fmt.Errorf("session %s not found", id)
}

// sessionFile is a discovered transcript plus its mod time.
type sessionFile struct {
	path    string
	modTime time.Time
}

// listSessionFiles returns every transcript under the sessions root, newest
// first.
func (w *Watcher) listSessionFiles() ([]sessionFile, error) {
	var files []sessionFile
	err := filepath.Walk(w.sessionsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		if isSessionFile(path, info) {
			files = append(files, sessionFile{path: path, modTime: info.ModTime()})
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	return files, err
}

// buildSession reads a transcript's header to recover its identity.
func (w *Watcher) buildSession(path string) (*Session, error) {
	header, _ := readHeader(path)

	id := header.SessionID
	if id == "" {
		id = sessionIDFromFile(path)
	}

	projectPath := header.Cwd
	if projectPath == "" {
		projectPath = decodeProjectDir(filepath.Base(filepath.Dir(path)))
	}

	return &Session{
		ID:          id,
		File:        path,
		ProjectPath: projectPath,
		ParentFile:  header.ParentSession,
		Name:        readSessionName(path),
		children:    make(map[string]string),
	}, nil
}

// readHeader parses the session header from the first lines of a transcript.
// The header is line 1 in practice; we scan a few lines in case a future
// version reorders.
func readHeader(path string) (parser.Header, bool) {
	file, err := os.Open(path)
	if err != nil {
		return parser.Header{}, false
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, ScannerInitBufferSize), ScannerMaxBufferSize)
	for i := 0; i < HeaderScanLimit && scanner.Scan(); i++ {
		if h, ok := parser.ParseHeader(scanner.Text()); ok {
			return h, true
		}
	}
	return parser.Header{}, false
}

// readSessionName returns the latest session_info name in a transcript, or ""
// when the session was never named. Used so the tree can label a session
// before its history is streamed.
func readSessionName(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()

	var name string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, ScannerInitBufferSize), ScannerMaxBufferSize)
	for scanner.Scan() {
		line := scanner.Text()
		// Cheap pre-filter: skip the JSON parse for the vast majority of lines.
		if !strings.Contains(line, `"session_info"`) {
			continue
		}
		p := parser.New()
		for _, item := range p.ParseLine(line) {
			if item.Type == parser.TypeSessionTitle && item.Content != "" {
				name = item.Content
			}
		}
	}
	return name
}

// discoveredSession pairs a session with its mod time for sorting.
type discoveredSession struct {
	session *Session
	modTime time.Time
}

// discoverActiveSessions adds every session modified within the active window.
func (w *Watcher) discoverActiveSessions() error {
	now := time.Now()

	files, err := w.listSessionFiles()
	var discovered []discoveredSession
	for _, f := range files {
		if now.Sub(f.modTime) > w.activeWindow {
			continue
		}
		session, buildErr := w.buildSession(f.path)
		if buildErr != nil {
			continue
		}
		discovered = append(discovered, discoveredSession{session: session, modTime: f.modTime})
	}

	if w.maxSessions > 0 && len(discovered) > w.maxSessions {
		discovered = discovered[:w.maxSessions]
	}

	w.sessionsMu.Lock()
	for _, d := range discovered {
		if w.removed[d.session.ID] {
			continue
		}
		w.sessions[d.session.ID] = d.session
	}
	w.attachChildrenLocked()
	w.sessionsMu.Unlock()

	return err
}

// attachChildrenLocked nests every watched session that declares a
// parentSession under that parent, and removes it from the top level. Sessions
// whose parent isn't watched stay top-level. Caller must hold sessionsMu.
func (w *Watcher) attachChildrenLocked() {
	byFile := make(map[string]*Session, len(w.sessions))
	for _, s := range w.sessions {
		byFile[s.File] = s
	}

	for id, s := range w.sessions {
		if s.ParentFile == "" {
			continue
		}
		parent, ok := byFile[s.ParentFile]
		if !ok || parent.ID == s.ID {
			continue
		}
		parent.mu.Lock()
		parent.children[s.ID] = s.File
		parent.mu.Unlock()
		delete(w.sessions, id)
	}
}

// childLabel builds the display name for a nested session.
func childLabel(s *Session) string {
	if s.Name != "" {
		return s.Name
	}
	return "fork-" + ShortID(s.ID)
}

// SetSkipHistory configures the watcher to start at the end of files.
func (w *Watcher) SetSkipHistory(skip bool) { w.skipHistory.Store(skip) }

// RemoveSession stops watching a session and prevents re-discovery.
func (w *Watcher) RemoveSession(sessionID string) {
	w.sessionsMu.Lock()
	delete(w.sessions, sessionID)
	w.removed[sessionID] = true
	w.sessionsMu.Unlock()
}

// ToggleAutoDiscovery flips discovery of newly created sessions.
func (w *Watcher) ToggleAutoDiscovery() {
	w.watchActive.Store(!w.watchActive.Load())
}

// IsAutoDiscoveryEnabled reports whether auto-discovery is on.
func (w *Watcher) IsAutoDiscoveryEnabled() bool { return w.watchActive.Load() }

// UsingFsnotify reports whether OS filesystem notifications are in use.
func (w *Watcher) UsingFsnotify() bool { return w.useFsnotify }

// ActivityInfo carries activity status for a session or nested child.
type ActivityInfo struct {
	SessionID    string
	ChildID      string // empty for the session's own transcript
	IsActive     bool
	LastModified time.Time
}

// GetActivityInfo reports which transcripts changed within activeWithin.
func (w *Watcher) GetActivityInfo(activeWithin time.Duration) []ActivityInfo {
	var info []ActivityInfo
	now := time.Now()

	w.sessionsMu.RLock()
	defer w.sessionsMu.RUnlock()

	for _, session := range w.sessions {
		if fi, err := os.Stat(session.File); err == nil {
			info = append(info, ActivityInfo{
				SessionID:    session.ID,
				IsActive:     now.Sub(fi.ModTime()) < activeWithin,
				LastModified: fi.ModTime(),
			})
		}
		for childID, path := range session.Children() {
			if fi, err := os.Stat(path); err == nil {
				info = append(info, ActivityInfo{
					SessionID:    session.ID,
					ChildID:      childID,
					IsActive:     now.Sub(fi.ModTime()) < activeWithin,
					LastModified: fi.ModTime(),
				})
			}
		}
	}

	return info
}

// Start begins watching for new content.
func (w *Watcher) Start() {
	if w.useFsnotify {
		go w.watchLoopFsnotify()
	} else {
		go w.watchLoopPolling()
	}
}

// Stop halts the watcher and releases its resources.
func (w *Watcher) Stop() {
	w.cancel()
	if w.fsWatcher != nil {
		w.fsWatcher.Close()
	}
	w.debounceMu.Lock()
	for _, timer := range w.debounceTimers {
		timer.Stop()
	}
	w.debounceMu.Unlock()
}

// getSessionsSnapshot copies the session list so callers can iterate lock-free.
func (w *Watcher) getSessionsSnapshot() []*Session {
	w.sessionsMu.RLock()
	defer w.sessionsMu.RUnlock()
	out := make([]*Session, 0, len(w.sessions))
	for _, s := range w.sessions {
		out = append(out, s)
	}
	return out
}

// initializeSessionReading either replays existing history or parks each read
// position near the end of the file so only recent activity streams in.
func (w *Watcher) initializeSessionReading(sessions []*Session) {
	shouldSkip := w.skipHistory.Load()
	if !shouldSkip {
		shouldSkip = w.countTotalLines(sessions) > AutoSkipLineThreshold
	}

	for _, session := range sessions {
		if shouldSkip {
			w.skipToEndOfFiles(session)
		}
		// Read from wherever the position now sits: the whole file when
		// replaying, the trailing KeepRecentLines when skipping.
		w.readSessionFiles(session)
	}
}

// watchLoopPolling is the fallback loop for filesystems without notifications.
func (w *Watcher) watchLoopPolling() {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	cleanupTicker := time.NewTicker(CleanupInterval)
	defer cleanupTicker.Stop()

	w.initializeSessionReading(w.getSessionsSnapshot())

	for {
		select {
		case <-w.ctx.Done():
			return
		case <-cleanupTicker.C:
			w.cleanupFilePositions()
		case <-ticker.C:
			w.handlePollTick()
		}
	}
}

// handlePollTick performs one discovery + read pass.
func (w *Watcher) handlePollTick() {
	if w.watchActive.Load() {
		w.checkForNewSessions()
	}
	for _, session := range w.getSessionsSnapshot() {
		w.readSessionFiles(session)
	}
}

// watchLoopFsnotify uses OS-native notifications for real-time streaming.
func (w *Watcher) watchLoopFsnotify() {
	cleanupTicker := time.NewTicker(CleanupInterval)
	defer cleanupTicker.Stop()

	if _, err := os.Stat(w.sessionsDir); err == nil {
		w.addDirectoryWatches(w.sessionsDir)
	} else {
		w.watchAncestorDirectory(w.sessionsDir)
	}

	sessions := w.getSessionsSnapshot()
	w.initializeSessionReading(sessions)
	for _, session := range sessions {
		w.registerSessionWatches(session)
	}

	for {
		select {
		case <-w.ctx.Done():
			return

		case event, ok := <-w.fsWatcher.Events:
			if !ok {
				return
			}
			w.handleFsEvent(event)

		case err, ok := <-w.fsWatcher.Errors:
			if !ok {
				return
			}
			select {
			case w.Errors <- fmt.Errorf("fsnotify: %w", err):
			default:
			}

		case <-cleanupTicker.C:
			w.cleanupFilePositions()
		}
	}
}

// watchAncestorDirectory watches the nearest existing ancestor so we notice
// the sessions directory being created later.
func (w *Watcher) watchAncestorDirectory(target string) {
	dir := target
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		if _, err := os.Stat(parent); err == nil {
			w.fsWatcher.Add(parent)
			return
		}
		dir = parent
	}
}

// addDirectoryWatches recursively watches directories under root.
func (w *Watcher) addDirectoryWatches(root string) {
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			w.fsWatcher.Add(path)
		}
		return nil
	})
}

// registerSessionWatches watches a session's transcript and its children's.
func (w *Watcher) registerSessionWatches(session *Session) {
	w.addFileWatch(session.File, session.ID, "", "")
	for childID, path := range session.Children() {
		w.addFileWatch(path, session.ID, childID, "")
	}
}

// addFileWatch watches one transcript and records its routing context.
func (w *Watcher) addFileWatch(path, sessionID, childID, name string) {
	if w.fsWatcher != nil {
		w.fsWatcher.Add(path)
	}
	w.fileCtxMu.Lock()
	w.fileContexts[path] = fileCtx{sessionID: sessionID, childID: childID, name: name}
	w.fileCtxMu.Unlock()
}

// handleFsEvent routes one filesystem event.
func (w *Watcher) handleFsEvent(event fsnotify.Event) {
	if event.Has(fsnotify.Create) {
		w.handleFsCreate(event.Name)
	}
	if event.Has(fsnotify.Write) {
		w.handleFsWrite(event.Name)
	}
}

// handleFsCreate reacts to new project directories and new transcripts.
func (w *Watcher) handleFsCreate(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}

	if info.IsDir() {
		w.fsWatcher.Add(path)
		// Files can be created between mkdir and the watch being armed, so
		// scan what's already inside.
		w.scanNewDirectory(path)
		if strings.HasPrefix(w.sessionsDir, path) || path == w.sessionsDir {
			if _, err := os.Stat(w.sessionsDir); err == nil {
				w.addDirectoryWatches(w.sessionsDir)
				_ = w.discoverActiveSessions()
			}
		}
		return
	}

	if strings.HasSuffix(path, ".jsonl") && w.watchActive.Load() {
		w.handleNewSessionFile(path)
	}
}

// scanNewDirectory picks up transcripts created before the watch was armed.
func (w *Watcher) scanNewDirectory(path string) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, entry := range entries {
		full := filepath.Join(path, entry.Name())
		if entry.IsDir() {
			w.fsWatcher.Add(full)
			w.scanNewDirectory(full)
			continue
		}
		if strings.HasSuffix(entry.Name(), ".jsonl") && w.watchActive.Load() {
			w.handleNewSessionFile(full)
		}
	}
}

// handleFsWrite debounces bursty writes before reading a transcript.
func (w *Watcher) handleFsWrite(path string) {
	w.fileCtxMu.RLock()
	ctx, ok := w.fileContexts[path]
	w.fileCtxMu.RUnlock()
	if !ok {
		return
	}

	w.debounceMu.Lock()
	defer w.debounceMu.Unlock()

	if timer, exists := w.debounceTimers[path]; exists {
		timer.Reset(DebounceInterval)
		return
	}

	w.debounceTimers[path] = time.AfterFunc(DebounceInterval, func() {
		w.readFile(path, ctx.sessionID, ctx.childID, ctx.name)
		w.debounceMu.Lock()
		delete(w.debounceTimers, path)
		w.debounceMu.Unlock()
	})
}

// handleNewSessionFile registers a newly created transcript, either as a
// top-level session or nested under the parent it was forked from.
func (w *Watcher) handleNewSessionFile(path string) {
	info, err := os.Stat(path)
	if err != nil || !isSessionFile(path, info) {
		return
	}

	session, err := w.buildSession(path)
	if err != nil {
		return
	}

	// Forked/child session whose parent we already watch → nest it.
	if session.ParentFile != "" {
		if parent := w.sessionByFile(session.ParentFile); parent != nil {
			parent.mu.Lock()
			_, exists := parent.children[session.ID]
			if !exists {
				parent.children[session.ID] = session.File
			}
			parent.mu.Unlock()
			if exists {
				return
			}

			label := childLabel(session)
			w.addFileWatch(session.File, parent.ID, session.ID, label)
			select {
			case w.NewChild <- NewChildMsg{SessionID: parent.ID, ChildID: session.ID, Name: label}:
			default:
			}
			return
		}
	}

	w.sessionsMu.Lock()
	if _, exists := w.sessions[session.ID]; exists || w.removed[session.ID] {
		w.sessionsMu.Unlock()
		return
	}
	if w.maxSessions > 0 && len(w.sessions) >= w.maxSessions {
		w.sessionsMu.Unlock()
		return
	}
	w.sessions[session.ID] = session
	w.sessionsMu.Unlock()

	w.registerSessionWatches(session)

	select {
	case w.NewSession <- NewSessionMsg{SessionID: session.ID, ProjectPath: session.ProjectPath, Name: session.Name}:
	default:
	}

	// Children discovered on disk at build time need announcing too.
	for childID, childPath := range session.Children() {
		child, err := w.buildSession(childPath)
		label := "fork-" + ShortID(childID)
		if err == nil {
			label = childLabel(child)
		}
		w.addFileWatch(childPath, session.ID, childID, label)
		select {
		case w.NewChild <- NewChildMsg{SessionID: session.ID, ChildID: childID, Name: label}:
		default:
		}
	}
}

// sessionByFile returns the watched session whose transcript is path.
func (w *Watcher) sessionByFile(path string) *Session {
	w.sessionsMu.RLock()
	defer w.sessionsMu.RUnlock()
	for _, s := range w.sessions {
		if s.File == path {
			return s
		}
	}
	return nil
}

// checkForNewSessions is the polling-mode counterpart to handleNewSessionFile.
func (w *Watcher) checkForNewSessions() {
	now := time.Now()

	files, _ := w.listSessionFiles()
	for _, f := range files {
		select {
		case <-w.ctx.Done():
			return
		default:
		}

		if now.Sub(f.modTime) > w.activeWindow {
			continue
		}
		if w.isKnownFile(f.path) {
			continue
		}
		w.handleNewSessionFile(f.path)
	}
}

// isKnownFile reports whether a transcript is already tracked (as a session,
// as a child, or as explicitly removed).
func (w *Watcher) isKnownFile(path string) bool {
	w.sessionsMu.RLock()
	defer w.sessionsMu.RUnlock()
	for _, s := range w.sessions {
		if s.File == path {
			return true
		}
		s.mu.RLock()
		for _, childPath := range s.children {
			if childPath == path {
				s.mu.RUnlock()
				return true
			}
		}
		s.mu.RUnlock()
	}
	return w.removed[sessionIDFromFile(path)]
}

// countTotalLines sums line counts across the given sessions.
func (w *Watcher) countTotalLines(sessions []*Session) int {
	var total int
	for _, session := range sessions {
		total += countFileLines(session.File)
		for _, path := range session.Children() {
			total += countFileLines(path)
		}
	}
	return total
}

// countFileLines counts newlines without parsing content.
func countFileLines(path string) int {
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer file.Close()

	count := 0
	buf := make([]byte, FileReadBufferSize)
	for {
		n, err := file.Read(buf)
		for i := 0; i < n; i++ {
			if buf[i] == '\n' {
				count++
			}
		}
		if err != nil {
			break
		}
	}
	return count
}

// skipToEndOfFiles parks read positions near the end of each transcript.
func (w *Watcher) skipToEndOfFiles(session *Session) {
	positions := map[string]int64{
		session.File: findPositionForLastNLines(session.File, KeepRecentLines),
	}
	for _, path := range session.Children() {
		positions[path] = findPositionForLastNLines(path, KeepRecentLines)
	}

	w.filePosMu.Lock()
	for path, pos := range positions {
		w.filePositions[path] = pos
	}
	w.filePosMu.Unlock()
}

// findPositionForLastNLines returns the byte offset where the last n lines
// begin, using an O(n) ring buffer rather than one offset per line.
//
// Reading the last n lines means starting just after newline number
// (count - n), so the ring has to remember n+1 newline offsets: the n that end
// the lines we keep, plus the one that starts them.
func findPositionForLastNLines(path string, n int) int64 {
	if n <= 0 {
		return 0
	}
	file, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer file.Close()

	ringSize := int64(n + 1)
	ring := make([]int64, ringSize)
	var count, pos int64
	buf := make([]byte, FileReadBufferSize)
	for {
		read, err := file.Read(buf)
		for i := 0; i < read; i++ {
			if buf[i] == '\n' {
				ring[count%ringSize] = pos + int64(i) + 1
				count++
			}
		}
		pos += int64(read)
		if err != nil {
			break
		}
	}

	// n lines or fewer in the file: stream all of it.
	if count <= int64(n) {
		return 0
	}
	// The oldest offset still in the ring is newline (count - n).
	return ring[count%ringSize]
}

// readSessionFiles tails a session's transcript and its children's.
func (w *Watcher) readSessionFiles(session *Session) {
	w.readFile(session.File, session.ID, "", "")
	for childID, path := range session.Children() {
		w.readFile(path, session.ID, childID, "")
	}
}

// parserFor returns the per-file parser, creating it on first use. Parser
// state (tool-call timing, last model) is per transcript.
func (w *Watcher) parserFor(path string) *parser.Parser {
	w.filePosMu.Lock()
	defer w.filePosMu.Unlock()
	p, ok := w.parsers[path]
	if !ok {
		p = parser.New()
		p.DebugAll = w.debugAll
		w.parsers[path] = p
	}
	return p
}

// readFile streams any bytes appended since the last read.
func (w *Watcher) readFile(path string, sessionID, childID, childName string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	w.filePosMu.RLock()
	pos, exists := w.filePositions[path]
	w.filePosMu.RUnlock()

	// pi rewrites a session file when it migrates an older version on load, so
	// the file can shrink under us. A stored offset past EOF means the file we
	// were tailing is gone; restart from the top rather than reading garbage.
	if fi, statErr := file.Stat(); statErr == nil && pos > fi.Size() {
		pos = 0
		exists = false
		w.filePosMu.Lock()
		delete(w.filePositions, path)
		delete(w.parsers, path)
		w.filePosMu.Unlock()
	}
	if exists {
		if _, err := file.Seek(pos, 0); err != nil {
			return
		}
	}

	p := w.parserFor(path)

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, ScannerInitBufferSize), ScannerMaxBufferSize)

	for scanner.Scan() {
		for _, item := range p.ParseLine(scanner.Text()) {
			item.SessionID = sessionID
			item.AgentID = childID
			item.AgentName = w.displayName(sessionID, childID, childName)

			select {
			case w.Items <- item:
			case <-w.ctx.Done():
				return
			}
		}
	}

	if err := scanner.Err(); err != nil {
		select {
		case w.Errors <- fmt.Errorf("scanner error reading %s: %w", path, err):
		default:
		}
	}

	newPos, _ := file.Seek(0, 1)
	w.filePosMu.Lock()
	w.filePositions[path] = newPos
	w.filePosMu.Unlock()
}

// displayName labels items in the stream: "Main" for a session's own
// transcript, the fork/child label otherwise.
func (w *Watcher) displayName(sessionID, childID, childName string) string {
	if childID == "" {
		return "Main"
	}
	if childName != "" {
		return childName
	}
	w.fileCtxMu.RLock()
	defer w.fileCtxMu.RUnlock()
	for _, ctx := range w.fileContexts {
		if ctx.sessionID == sessionID && ctx.childID == childID && ctx.name != "" {
			return ctx.name
		}
	}
	return "fork-" + ShortID(childID)
}

// cleanupFilePositions drops state for files that no longer exist.
func (w *Watcher) cleanupFilePositions() {
	w.filePosMu.Lock()
	defer w.filePosMu.Unlock()
	for path := range w.filePositions {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			delete(w.filePositions, path)
			delete(w.parsers, path)
		}
	}
}

// SessionInfo is a listing entry for -l / -a.
type SessionInfo struct {
	ID          string
	Path        string
	ProjectPath string
	Name        string
	Modified    time.Time
	IsActive    bool
}

// ListSessions returns the most recent sessions, newest first.
func ListSessions(sessionsDir string, limit int) ([]SessionInfo, error) {
	return listSessionsFiltered(sessionsDir, limit, 0)
}

// ListActiveSessions returns sessions modified within the given window.
func ListActiveSessions(sessionsDir string, within time.Duration) ([]SessionInfo, error) {
	return listSessionsFiltered(sessionsDir, 0, within)
}

func listSessionsFiltered(sessionsDir string, limit int, activeWithin time.Duration) ([]SessionInfo, error) {
	root := SessionsDir(sessionsDir)
	now := time.Now()

	var sessions []SessionInfo
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !isSessionFile(path, info) {
			return nil
		}
		if activeWithin > 0 && now.Sub(info.ModTime()) > activeWithin {
			return nil
		}

		header, _ := readHeader(path)
		id := header.SessionID
		if id == "" {
			id = sessionIDFromFile(path)
		}
		projectPath := header.Cwd
		if projectPath == "" {
			projectPath = decodeProjectDir(filepath.Base(filepath.Dir(path)))
		}

		sessions = append(sessions, SessionInfo{
			ID:          id,
			Path:        path,
			ProjectPath: projectPath,
			Name:        readSessionName(path),
			Modified:    info.ModTime(),
			IsActive:    now.Sub(info.ModTime()) < RecentActivityThreshold,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].Modified.After(sessions[j].Modified)
	})
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}
	return sessions, nil
}
