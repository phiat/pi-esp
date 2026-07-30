package watcher

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/phiat/pi-esp/internal/parser"
)

// sessionLine helpers build the JSONL fixtures used across these tests.
func headerLine(id, cwd string) string {
	return fmt.Sprintf(`{"type":"session","version":3,"id":%q,"timestamp":"2026-07-29T23:56:36.925Z","cwd":%q}`, id, cwd)
}

func forkedHeaderLine(id, cwd, parentFile string) string {
	return fmt.Sprintf(`{"type":"session","version":3,"id":%q,"timestamp":"2026-07-29T23:56:36.925Z","cwd":%q,"parentSession":%q}`, id, cwd, parentFile)
}

func userLine(entryID, text string) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":"2026-07-29T23:59:25.839Z","message":{"role":"user","content":%q}}`, entryID, text)
}

func nameLine(entryID, name string) string {
	return fmt.Sprintf(`{"type":"session_info","id":%q,"timestamp":"2026-07-29T23:59:25.839Z","name":%q}`, entryID, name)
}

// writeSession creates <root>/sessions/--<encoded cwd>--/<stamp>_<id>.jsonl.
func writeSession(t *testing.T, sessionsDir, cwd, stamp, id string, lines ...string) string {
	t.Helper()
	encoded := "--" + strings.ReplaceAll(strings.TrimPrefix(cwd, "/"), "/", "-") + "--"
	dir := filepath.Join(sessionsDir, encoded)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%s_%s.jsonl", stamp, id))
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

// drainItems collects everything currently buffered on w.Items.
func drainItems(w *Watcher) []parser.StreamItem {
	var items []parser.StreamItem
	for {
		select {
		case item := <-w.Items:
			items = append(items, item)
		default:
			return items
		}
	}
}

func TestSessionsDirDefaultAndOverride(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "/custom/pi")
	if got := SessionsDir(""); got != "/custom/pi/sessions" {
		t.Errorf("SessionsDir(\"\") = %q, want /custom/pi/sessions", got)
	}
	if got := SessionsDir("/elsewhere"); got != "/elsewhere" {
		t.Errorf("SessionsDir override = %q", got)
	}
}

func TestSessionIDFromFile(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/x/2026-07-29T23-56-36-925Z_019fb04f-06bd-76c4.jsonl", "019fb04f-06bd-76c4"},
		{"/x/no-underscore.jsonl", "no-underscore"},
		{"/x/trailing_.jsonl", "trailing_"},
	}
	for _, tc := range tests {
		if got := sessionIDFromFile(tc.path); got != tc.want {
			t.Errorf("sessionIDFromFile(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestShortID(t *testing.T) {
	if got := ShortID("019fb04f-06bd-76c4"); got != "019fb04f" {
		t.Errorf("ShortID = %q", got)
	}
	if got := ShortID("abc"); got != "abc" {
		t.Errorf("ShortID short input = %q", got)
	}
}

func TestDecodeProjectDirProbesFilesystem(t *testing.T) {
	// pi's encoding is lossy for directories containing dashes, so the decoder
	// probes the filesystem to find the real split.
	base := t.TempDir()
	real := filepath.Join(base, "pi-esp")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}

	encoded := "--" + strings.ReplaceAll(strings.TrimPrefix(real, "/"), "/", "-") + "--"
	got := decodeProjectDir(encoded)
	if "/"+got != real {
		t.Errorf("decodeProjectDir(%q) = %q, want %q", encoded, "/"+got, real)
	}
}

func TestDecodeProjectDirFallsBackToNaiveSplit(t *testing.T) {
	got := decodeProjectDir("--nonexistent-path-here--")
	if got != "nonexistent/path/here" {
		t.Errorf("decodeProjectDir fallback = %q", got)
	}
	if got := decodeProjectDir("----"); got != "" {
		t.Errorf("decodeProjectDir(empty) = %q, want empty", got)
	}
}

func TestBuildSessionReadsHeader(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T23-56-36-925Z", "sess-1",
		headerLine("sess-1", "/home/u/proj"),
		nameLine("n1", "Refactor auth"),
		userLine("u1", "hi"),
	)

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	session, err := w.buildSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID != "sess-1" {
		t.Errorf("ID = %q, want the header's id", session.ID)
	}
	if session.ProjectPath != "/home/u/proj" {
		t.Errorf("ProjectPath = %q, want the header's cwd", session.ProjectPath)
	}
	if session.Name != "Refactor auth" {
		t.Errorf("Name = %q, want the session_info name", session.Name)
	}
	if session.ParentFile != "" {
		t.Errorf("ParentFile = %q, want empty", session.ParentFile)
	}
}

func TestBuildSessionWithoutHeaderFallsBackToFilename(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T23-56-36-925Z", "sess-2",
		userLine("u1", "no header here"),
	)

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	session, err := w.buildSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID != "sess-2" {
		t.Errorf("ID = %q, want the filename UUID", session.ID)
	}
	if session.ProjectPath == "" {
		t.Error("ProjectPath should fall back to the decoded directory name")
	}
}

func TestDiscoverActiveSessionsRespectsWindow(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	writeSession(t, sessionsDir, "/home/u/fresh", "2026-07-29T00-00-00-000Z", "fresh",
		headerLine("fresh", "/home/u/fresh"))
	stale := writeSession(t, sessionsDir, "/home/u/stale", "2026-07-28T00-00-00-000Z", "stale",
		headerLine("stale", "/home/u/stale"))

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	w, err := New(Options{SessionsDir: sessionsDir, ActiveWindow: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	sessions := w.GetSessions()
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1: %+v", len(sessions), sessions)
	}
	if _, ok := sessions["fresh"]; !ok {
		t.Errorf("expected the fresh session, got %+v", sessions)
	}
}

func TestDiscoverAppliesMaxSessions(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("sess-%d", i)
		writeSession(t, sessionsDir, "/home/u/p"+id, "2026-07-29T00-00-00-000Z", id, headerLine(id, "/home/u/p"+id))
	}

	w, err := New(Options{SessionsDir: sessionsDir, MaxSessions: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	if got := len(w.GetSessions()); got != 2 {
		t.Errorf("got %d sessions, want 2", got)
	}
}

func TestForkedSessionNestsUnderParent(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	parentPath := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "parent",
		headerLine("parent", "/home/u/proj"))
	writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-01-00-000Z", "child",
		forkedHeaderLine("child", "/home/u/proj", parentPath),
		nameLine("n1", "explore-b"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	sessions := w.GetSessions()
	if len(sessions) != 1 {
		t.Fatalf("got %d top-level sessions, want 1 (the fork should nest): %+v", len(sessions), sessions)
	}
	parent, ok := sessions["parent"]
	if !ok {
		t.Fatalf("parent session missing: %+v", sessions)
	}
	children := parent.Children()
	if len(children) != 1 {
		t.Fatalf("parent children = %+v, want the forked session", children)
	}
	if _, ok := children["child"]; !ok {
		t.Errorf("children = %+v, want key \"child\"", children)
	}
}

func TestForkWithUnwatchedParentStaysTopLevel(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-01-00-000Z", "child",
		forkedHeaderLine("child", "/home/u/proj", "/gone/parent.jsonl"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	if _, ok := w.GetSessions()["child"]; !ok {
		t.Errorf("a fork whose parent isn't watched should stay top-level: %+v", w.GetSessions())
	}
}

func TestChildLabelPrefersSessionName(t *testing.T) {
	named := &Session{ID: "abcdef1234", Name: "explore-b"}
	if got := childLabel(named); got != "explore-b" {
		t.Errorf("childLabel(named) = %q", got)
	}
	unnamed := &Session{ID: "abcdef1234567"}
	if got := childLabel(unnamed); got != "fork-abcdef12" {
		t.Errorf("childLabel(unnamed) = %q, want fork-abcdef12", got)
	}
}

func TestReadFileStreamsOnlyNewLines(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess",
		headerLine("sess", "/home/u/proj"),
		userLine("u1", "first"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.readFile(path, "sess", "", "")
	first := drainItems(w)
	if len(first) != 1 || first[0].Content != "first" {
		t.Fatalf("first read = %+v, want one user prompt", first)
	}
	if first[0].SessionID != "sess" || first[0].AgentID != "" || first[0].AgentName != "Main" {
		t.Errorf("routing = %+v, want session=sess agent=\"\" name=Main", first[0])
	}

	// Nothing new: no items.
	w.readFile(path, "sess", "", "")
	if extra := drainItems(w); len(extra) != 0 {
		t.Errorf("re-read emitted %+v, want nothing", extra)
	}

	appendLines(t, path, userLine("u2", "second"))
	w.readFile(path, "sess", "", "")
	second := drainItems(w)
	if len(second) != 1 || second[0].Content != "second" {
		t.Fatalf("second read = %+v, want only the appended line", second)
	}
}

func TestReadFileRestartsAfterFileShrinks(t *testing.T) {
	// pi rewrites a session file when migrating an older version, so the file
	// can shrink under a stored offset.
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess",
		headerLine("sess", "/home/u/proj"),
		userLine("u1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		userLine("u2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.readFile(path, "sess", "", "")
	drainItems(w)

	// Rewrite shorter, as a migration would.
	rewritten := strings.Join([]string{headerLine("sess", "/home/u/proj"), userLine("u3", "c")}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}

	w.readFile(path, "sess", "", "")
	items := drainItems(w)
	if len(items) != 1 || items[0].Content != "c" {
		t.Fatalf("after shrink got %+v, want the rewritten file replayed from the top", items)
	}
}

func TestReadFileLabelsChildTranscripts(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-01-00-000Z", "child",
		headerLine("child", "/home/u/proj"),
		userLine("u1", "in the fork"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.readFile(path, "parent", "child", "explore-b")
	items := drainItems(w)
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	if items[0].SessionID != "parent" || items[0].AgentID != "child" || items[0].AgentName != "explore-b" {
		t.Errorf("routing = session=%q agent=%q name=%q", items[0].SessionID, items[0].AgentID, items[0].AgentName)
	}
}

func TestSkipHistoryParksNearEndOfFile(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	lines := []string{headerLine("sess", "/home/u/proj")}
	for i := 0; i < 40; i++ {
		lines = append(lines, userLine(fmt.Sprintf("u%d", i), fmt.Sprintf("line-%d", i)))
	}
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess", lines...)

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	w.SetSkipHistory(true)

	session := w.GetSessions()["sess"]
	if session == nil {
		t.Fatal("session not discovered")
	}
	w.initializeSessionReading([]*Session{session})

	items := drainItems(w)
	if len(items) == 0 {
		t.Fatal("expected the tail of the file to stream in")
	}
	if len(items) > KeepRecentLines {
		t.Fatalf("got %d items, want at most the last %d lines", len(items), KeepRecentLines)
	}
	if items[len(items)-1].Content != "line-39" {
		t.Errorf("last item = %q, want line-39", items[len(items)-1].Content)
	}
	_ = path
}

func TestFindPositionForLastNLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("a\nbb\nccc\ndddd\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fewer lines than requested → start at the beginning.
	if got := findPositionForLastNLines(path, 10); got != 0 {
		t.Errorf("n=10 → %d, want 0", got)
	}
	// Last 2 of 4 lines start after "a\nbb\n" (5 bytes).
	if got := findPositionForLastNLines(path, 2); got != 5 {
		t.Errorf("n=2 → %d, want 5", got)
	}
	if got := findPositionForLastNLines(path, 0); got != 0 {
		t.Errorf("n=0 → %d, want 0", got)
	}
	if got := findPositionForLastNLines(filepath.Join(dir, "missing"), 2); got != 0 {
		t.Errorf("missing file → %d, want 0", got)
	}
}

func TestCountFileLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("1\n2\n3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := countFileLines(path); got != 3 {
		t.Errorf("countFileLines = %d, want 3", got)
	}
	if got := countFileLines(filepath.Join(dir, "missing")); got != 0 {
		t.Errorf("missing file = %d, want 0", got)
	}
}

func TestRemoveSessionBlocksRediscovery(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess",
		headerLine("sess", "/home/u/proj"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.RemoveSession("sess")
	if _, ok := w.GetSessions()["sess"]; ok {
		t.Fatal("session should be gone after RemoveSession")
	}

	w.checkForNewSessions()
	if _, ok := w.GetSessions()["sess"]; ok {
		t.Error("removed session should not be re-discovered")
	}
}

func TestCheckForNewSessionsDiscoversAndAnnounces(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	writeSession(t, sessionsDir, "/home/u/late", "2026-07-29T00-00-00-000Z", "late",
		headerLine("late", "/home/u/late"),
		nameLine("n1", "late arrival"))

	w.checkForNewSessions()

	if _, ok := w.GetSessions()["late"]; !ok {
		t.Fatalf("session not discovered: %+v", w.GetSessions())
	}
	select {
	case msg := <-w.NewSession:
		if msg.SessionID != "late" || msg.ProjectPath != "/home/u/late" || msg.Name != "late arrival" {
			t.Errorf("NewSessionMsg = %+v", msg)
		}
	default:
		t.Error("expected a NewSession notification")
	}
}

func TestCheckForNewSessionsAnnouncesForks(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	parentPath := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "parent",
		headerLine("parent", "/home/u/proj"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-02-00-000Z", "child",
		forkedHeaderLine("child", "/home/u/proj", parentPath),
		nameLine("n1", "explore-b"))

	w.checkForNewSessions()

	select {
	case msg := <-w.NewChild:
		if msg.SessionID != "parent" || msg.ChildID != "child" || msg.Name != "explore-b" {
			t.Errorf("NewChildMsg = %+v", msg)
		}
	default:
		t.Fatalf("expected a NewChild notification; sessions = %+v", w.GetSessions())
	}

	if _, ok := w.GetSessions()["child"]; ok {
		t.Error("a nested fork should not also appear as a top-level session")
	}
}

func TestGetActivityInfoCoversSessionAndForks(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	parentPath := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "parent",
		headerLine("parent", "/home/u/proj"))
	childPath := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-01-00-000Z", "child",
		forkedHeaderLine("child", "/home/u/proj", parentPath))

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(childPath, old, old); err != nil {
		t.Fatal(err)
	}

	w, err := New(Options{SessionsDir: sessionsDir, ActiveWindow: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	infos := w.GetActivityInfo(time.Minute)
	if len(infos) != 2 {
		t.Fatalf("got %d activity entries, want 2: %+v", len(infos), infos)
	}
	for _, info := range infos {
		switch info.ChildID {
		case "":
			if !info.IsActive {
				t.Error("the freshly written parent should be active")
			}
		case "child":
			if info.IsActive {
				t.Error("the hour-old fork should be inactive")
			}
		default:
			t.Errorf("unexpected child id %q", info.ChildID)
		}
	}
}

func TestAutoDiscoveryToggle(t *testing.T) {
	w, err := New(Options{SessionsDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	if !w.IsAutoDiscoveryEnabled() {
		t.Error("auto-discovery should default on when watching all sessions")
	}
	w.ToggleAutoDiscovery()
	if w.IsAutoDiscoveryEnabled() {
		t.Error("toggle should disable auto-discovery")
	}
}

func TestWatchSpecificSessionDisablesAutoDiscovery(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "target-uuid",
		headerLine("target-uuid", "/home/u/proj"))

	w, err := New(Options{SessionsDir: sessionsDir, SessionID: "target"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	if w.IsAutoDiscoveryEnabled() {
		t.Error("watching one session should disable auto-discovery")
	}
	if _, ok := w.GetSessions()["target-uuid"]; !ok {
		t.Errorf("partial-ID match failed: %+v", w.GetSessions())
	}
}

func TestListSessionsFiltered(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")

	writeSession(t, sessionsDir, "/home/u/fresh", "2026-07-29T00-00-00-000Z", "fresh",
		headerLine("fresh", "/home/u/fresh"), nameLine("n1", "fresh work"))
	stale := writeSession(t, sessionsDir, "/home/u/stale", "2026-07-28T00-00-00-000Z", "stale",
		headerLine("stale", "/home/u/stale"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	all, err := ListSessions(sessionsDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("ListSessions = %d entries, want 2", len(all))
	}
	if all[0].ID != "fresh" {
		t.Errorf("listing should be newest-first, got %q first", all[0].ID)
	}
	if all[0].Name != "fresh work" {
		t.Errorf("Name = %q, want the session_info name", all[0].Name)
	}
	if all[0].ProjectPath != "/home/u/fresh" {
		t.Errorf("ProjectPath = %q", all[0].ProjectPath)
	}

	limited, err := ListSessions(sessionsDir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 {
		t.Errorf("limit=1 returned %d entries", len(limited))
	}

	active, err := ListActiveSessions(sessionsDir, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != "fresh" {
		t.Errorf("ListActiveSessions = %+v, want only the fresh session", active)
	}
	if !active[0].IsActive {
		t.Error("fresh session should be marked active")
	}
}

func TestListSessionsOnMissingDirectory(t *testing.T) {
	sessions, err := ListSessions(filepath.Join(t.TempDir(), "nope"), 0)
	if err != nil {
		t.Fatalf("missing directory should not error: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("got %d sessions, want 0", len(sessions))
	}
}

func TestIsSessionFile(t *testing.T) {
	dir := t.TempDir()
	jsonl := filepath.Join(dir, "a.jsonl")
	other := filepath.Join(dir, "a.txt")
	for _, p := range []string{jsonl, other} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	jsonlInfo, _ := os.Stat(jsonl)
	otherInfo, _ := os.Stat(other)
	dirInfo, _ := os.Stat(dir)

	if !isSessionFile(jsonl, jsonlInfo) {
		t.Error(".jsonl should be a session file")
	}
	if isSessionFile(other, otherInfo) {
		t.Error(".txt should not be a session file")
	}
	if isSessionFile(dir, dirInfo) {
		t.Error("directories should not be session files")
	}
	if isSessionFile(jsonl, nil) {
		t.Error("nil FileInfo should not be a session file")
	}
}

func TestCleanupFilePositionsDropsMissingFiles(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess",
		headerLine("sess", "/home/u/proj"), userLine("u1", "x"))

	w, err := New(Options{SessionsDir: sessionsDir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.readFile(path, "sess", "", "")
	drainItems(w)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	w.cleanupFilePositions()

	w.filePosMu.RLock()
	_, posStillThere := w.filePositions[path]
	_, parserStillThere := w.parsers[path]
	w.filePosMu.RUnlock()

	if posStillThere || parserStillThere {
		t.Error("state for a deleted transcript should be released")
	}
}

func TestDebugAllPropagatesToParsers(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	path := writeSession(t, sessionsDir, "/home/u/proj", "2026-07-29T00-00-00-000Z", "sess",
		headerLine("sess", "/home/u/proj"),
		`{"type":"future_thing","id":"z1","timestamp":"2026-07-29T23:59:25.839Z"}`)

	w, err := New(Options{SessionsDir: sessionsDir, DebugAll: true})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	w.readFile(path, "sess", "", "")
	items := drainItems(w)
	if len(items) != 1 || items[0].Type != parser.TypeDebug {
		t.Fatalf("items = %+v, want one debug item", items)
	}
}
