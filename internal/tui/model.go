package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/phiat/pi-esp/internal/models"
	"github.com/phiat/pi-esp/internal/parser"
	"github.com/phiat/pi-esp/internal/watcher"
)

// Focus indicates which pane has focus
type Focus int

const (
	FocusTree Focus = iota
	FocusStream
)

// Config carries the CLI options the model needs.
type Config struct {
	SessionID     string
	SkipHistory   bool
	PollInterval  time.Duration
	ActiveWindow  time.Duration
	MaxSessions   int
	CollapseAfter time.Duration // 0 = disabled
	SessionsDir   string
	DebugAll      bool
}

// Model is the main TUI model
type Model struct {
	tree      *TreeView
	stream    *StreamView
	watcher   *watcher.Watcher
	cfg       Config
	focus     Focus
	showTree  bool
	width     int
	height    int
	treeWidth int
	err       error
	quitting  bool

	totalInputTokens  int64
	totalOutputTokens int64
	totalCacheRead    int64
	totalCacheWrite   int64
	totalCostUSD      float64
}

// NewModel creates a new TUI model. When cfg.CollapseAfter > 0, sessions idle
// for that long auto-collapse in the tree (and drop out of the stream).
func NewModel(cfg Config) *Model {
	return &Model{
		tree:      NewTreeView(),
		stream:    NewStreamView(),
		cfg:       cfg,
		focus:     FocusStream,
		showTree:  true,
		treeWidth: 30,
	}
}

// Messages
type (
	tickMsg         time.Time
	streamItemMsg   parser.StreamItem
	newChildMsg     watcher.NewChildMsg
	newSessionMsg   watcher.NewSessionMsg
	errMsg          error
	watcherReadyMsg struct{}
)

// Init initializes the model
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.initWatcher(), m.tick())
}

func (m *Model) initWatcher() tea.Cmd {
	return func() tea.Msg {
		w, err := watcher.New(watcher.Options{
			SessionID:    m.cfg.SessionID,
			PollInterval: m.cfg.PollInterval,
			ActiveWindow: m.cfg.ActiveWindow,
			MaxSessions:  m.cfg.MaxSessions,
			SessionsDir:  m.cfg.SessionsDir,
			DebugAll:     m.cfg.DebugAll,
		})
		if err != nil {
			return errMsg(err)
		}
		m.watcher = w

		if m.cfg.SkipHistory {
			w.SetSkipHistory(true)
		}

		for _, session := range w.GetSessions() {
			m.tree.AddSession(session.ID, session.ProjectPath, session.Name)
			for childID := range session.Children() {
				m.tree.AddChild(session.ID, childID, "")
			}
		}

		w.Start()
		return watcherReadyMsg{}
	}
}

func (m *Model) tick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// Update handles messages
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		if cmd := m.handleKey(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.updateLayout()

	case tickMsg:
		cmds = append(cmds, m.tick(), m.pollWatcher())
		m.updateActivityStatus()

	case streamItemMsg:
		m.handleStreamItem(parser.StreamItem(msg))

	case newChildMsg:
		m.tree.AddChild(msg.SessionID, msg.ChildID, msg.Name)
		m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())

	case newSessionMsg:
		m.tree.AddSession(msg.SessionID, msg.ProjectPath, msg.Name)
		m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())

	case errMsg:
		m.err = msg

	case watcherReadyMsg:
		m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
	}

	return m, tea.Batch(cmds...)
}

// handleStreamItem routes one parsed item into the tree and stream.
func (m *Model) handleStreamItem(item parser.StreamItem) {
	// A session name relabels its tree row rather than showing in the stream.
	if item.Type == parser.TypeSessionTitle {
		if item.AgentID != "" {
			m.tree.SetChildTitle(item.SessionID, item.AgentID, item.Content)
		} else {
			m.tree.SetSessionTitle(item.SessionID, item.Content)
		}
		return
	}

	// Totals include replayed history, so the header shows whole-session spend.
	m.totalInputTokens += item.InputTokens
	m.totalOutputTokens += item.OutputTokens
	m.totalCacheRead += item.CacheReadTokens
	m.totalCacheWrite += item.CacheWriteTokens
	m.totalCostUSD += item.CostUSD

	// Per-transcript context size: a rolling snapshot, not a sum. pi reports the
	// model per message, so the denominator follows mid-session model switches.
	if item.Model != "" {
		if ctx := item.ContextTokens(); ctx > 0 {
			m.tree.UpdateContext(item.SessionID, item.AgentID, ctx,
				models.ContextWindowFor(item.Provider, item.Model), item.Model)
		}
	}

	m.stream.AddItem(item)
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
}

func (m *Model) pollWatcher() tea.Cmd {
	if m.watcher == nil {
		return nil
	}

	return func() tea.Msg {
		select {
		case item := <-m.watcher.Items:
			return streamItemMsg(item)
		case child := <-m.watcher.NewChild:
			return newChildMsg(child)
		case session := <-m.watcher.NewSession:
			return newSessionMsg(session)
		case err := <-m.watcher.Errors:
			return errMsg(err)
		default:
			return nil
		}
	}
}

func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		if m.watcher != nil {
			m.watcher.Stop()
		}
		return tea.Quit

	case "h":
		m.showTree = !m.showTree
		m.updateLayout()

	case "tab":
		if m.focus == FocusTree {
			m.focus = FocusStream
		} else {
			m.focus = FocusTree
		}

	case "t":
		m.stream.ToggleThinking()

	case "i":
		m.stream.ToggleToolInput()

	case "o":
		m.stream.ToggleToolOutput()

	case "x":
		m.stream.ToggleText()

	case "u":
		m.stream.ToggleUser()

	case "b":
		m.stream.ToggleBash()

	case "a":
		m.stream.ToggleAutoScroll()

	case "j", "down":
		if m.focus == FocusTree {
			m.tree.MoveDown()
		} else {
			m.stream.ScrollDown(3)
		}

	case "k", "up":
		if m.focus == FocusTree {
			m.tree.MoveUp()
		} else {
			m.stream.ScrollUp(3)
		}

	case " ", "enter":
		if m.focus == FocusTree {
			m.tree.Toggle()
			m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
		}

	case "g":
		m.stream.ScrollUp(9999)

	case "G":
		m.stream.ScrollDown(9999)
		if !m.stream.IsAutoScrollEnabled() {
			m.stream.ToggleAutoScroll()
		}

	case "d":
		// Drop the selected session from the tree and the watcher. The watcher
		// remembers the ID so auto-discovery doesn't re-add it.
		if m.focus == FocusTree {
			if sessionID := m.tree.GetSelectedSession(); sessionID != "" {
				m.tree.RemoveSession(sessionID)
				if m.watcher != nil {
					m.watcher.RemoveSession(sessionID)
				}
				m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
			}
		}

	case "s":
		if m.focus == FocusTree {
			m.tree.Solo()
			m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
		}

	case "A":
		if m.watcher != nil {
			m.watcher.ToggleAutoDiscovery()
		}
	}

	return nil
}

func (m *Model) updateActivityStatus() {
	if m.watcher == nil {
		return
	}
	// One snapshot, so activity marks and the collapse policy agree.
	infos := m.watcher.GetActivityInfo(30 * time.Second)
	for _, info := range infos {
		m.tree.UpdateActivity(info.SessionID, info.ChildID, info.IsActive)
	}
	if m.cfg.CollapseAfter > 0 {
		m.applyCollapsePolicy(infos)
	}
}

// applyCollapsePolicy auto-collapses sessions whose newest-modified transcript
// is older than CollapseAfter. A session that wakes up loses its pin, so the
// next idle cycle collapses it again.
func (m *Model) applyCollapsePolicy(infos []watcher.ActivityInfo) {
	latest := map[string]time.Time{}
	for _, info := range infos {
		if t, ok := latest[info.SessionID]; !ok || info.LastModified.After(t) {
			latest[info.SessionID] = info.LastModified
		}
	}

	now := time.Now()
	for _, node := range m.tree.Root.Children {
		if node.Type != NodeTypeSession {
			continue
		}
		lastMod, ok := latest[node.ID]
		if !ok {
			continue
		}

		if now.Sub(lastMod) < 30*time.Second {
			if node.Pinned {
				m.tree.SetPinned(node.ID, false)
			}
			continue
		}

		if now.Sub(lastMod) >= m.cfg.CollapseAfter && !node.Collapsed && !node.Pinned {
			m.tree.SetCollapsed(node.ID, true)
		}
	}
}

// wrappedRows returns how many terminal rows a single-line string occupies at
// the current width. lipgloss.Render doesn't wrap unless Width() is set, so a
// long header comes back as one line even though the terminal will wrap it.
func (m *Model) wrappedRows(s string) int {
	if m.width <= 0 {
		return 1
	}
	visible := lipgloss.Width(s)
	newlines := lipgloss.Height(s)
	rowsPerLogicalLine := (visible + m.width - 1) / m.width // ceil
	if rowsPerLogicalLine < 1 {
		rowsPerLogicalLine = 1
	}
	rows := newlines * rowsPerLogicalLine
	if rows < 1 {
		return 1
	}
	return rows
}

// chromeHeight is the rows spent on the header + help bar + pane borders at the
// current width. Measured rather than assumed because the toggle bar wraps on
// narrow terminals.
func (m *Model) chromeHeight() int {
	return m.wrappedRows(m.renderHeader()) + m.wrappedRows(m.renderHelp()) + 2
}

// contentInnerHeight is the height handed to the tree/stream panes.
func (m *Model) contentInnerHeight() int {
	h := m.height - m.chromeHeight()
	if h < 1 {
		return 1
	}
	return h
}

func (m *Model) updateLayout() {
	if m.width == 0 || m.height == 0 {
		return
	}

	contentHeight := m.contentInnerHeight()
	if m.showTree {
		m.tree.SetSize(m.treeWidth, contentHeight)
		m.stream.SetSize(m.width-m.treeWidth-5, contentHeight) // -5 for borders/padding/gap
	} else {
		m.stream.SetSize(m.width-2, contentHeight)
	}
}

// View renders the UI
func (m *Model) View() string {
	if m.quitting {
		return "Goodbye!\n"
	}
	if m.err != nil {
		return fmt.Sprintf("Error: %v\n\nPress q to quit.\n", m.err)
	}
	if m.width == 0 {
		return "Loading..."
	}

	// Recompute in case the header wrapped to more rows than planned (resize,
	// or a widening session-count label).
	m.updateLayout()

	var b strings.Builder
	b.WriteString(m.renderHeader())
	b.WriteString("\n")
	if m.showTree {
		b.WriteString(m.renderWithTree())
	} else {
		b.WriteString(m.renderStreamOnly())
	}
	b.WriteString("\n")
	b.WriteString(m.renderHelp())

	return b.String()
}

func (m *Model) renderHeader() string {
	toggles := strings.Join([]string{
		m.renderToggle("Thinking", m.stream.IsThinkingEnabled(), "t"),
		m.renderToggle("Tools", m.stream.IsToolInputEnabled(), "i"),
		m.renderToggle("Output", m.stream.IsToolOutputEnabled(), "o"),
		m.renderToggle("Text", m.stream.IsTextEnabled(), "x"),
		m.renderToggle("Prompt", m.stream.IsUserEnabled(), "u"),
		m.renderToggle("Bash", m.stream.IsBashEnabled(), "b"),
		m.renderToggle("Scroll", m.stream.IsAutoScrollEnabled(), "a"),
		m.renderToggle("Tree", m.showTree, "h"),
	}, "  ")

	sessionInfo := ""
	if m.watcher != nil {
		sessions := m.watcher.GetSessions()
		autoDisc := ""
		if !m.watcher.IsAutoDiscoveryEnabled() {
			autoDisc = " [paused]"
		}
		switch len(sessions) {
		case 0:
			sessionInfo = "Waiting..."
		case 1:
			for _, s := range sessions {
				sessionInfo = fmt.Sprintf("Session: %s%s", truncate(s.ID, 12), autoDisc)
			}
		default:
			sessionInfo = fmt.Sprintf("%d sessions%s", len(sessions), autoDisc)
		}
	}

	// Token usage and, since pi reports per-message cost, spend so far.
	usageInfo := ""
	if m.totalInputTokens > 0 || m.totalOutputTokens > 0 ||
		m.totalCacheRead > 0 || m.totalCacheWrite > 0 {
		usageInfo = fmt.Sprintf("│ %s in / %s out",
			parser.FormatTokenCount(m.totalInputTokens),
			parser.FormatTokenCount(m.totalOutputTokens))
		if m.totalCacheRead > 0 || m.totalCacheWrite > 0 {
			usageInfo += fmt.Sprintf(" / %s+%s cache",
				parser.FormatTokenCount(m.totalCacheRead),
				parser.FormatTokenCount(m.totalCacheWrite))
		}
	}
	if m.totalCostUSD > 0 {
		usageInfo += fmt.Sprintf(" │ %s", formatCost(m.totalCostUSD))
	}

	headerText := fmt.Sprintf("%s  │  %s", toggles, sessionInfo)
	if usageInfo != "" {
		headerText += "  " + usageInfo
	}
	return headerStyle.Render(headerText)
}

// formatCost renders session spend: sub-cent amounts get more precision.
func formatCost(usd float64) string {
	if usd < 0.01 {
		return fmt.Sprintf("$%.4f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}

func (m *Model) renderToggle(name string, enabled bool, key string) string {
	// Disabled toggles get a leading mid-dot so the column widths stay aligned
	// without a checkbox glyph.
	marker := " "
	if !enabled {
		marker = "·"
	}
	return fmt.Sprintf("%s%s[%s]", marker, name, key)
}

func (m *Model) renderWithTree() string {
	innerHeight := m.contentInnerHeight()

	treeBorder := treeBorderStyle
	if m.focus == FocusTree {
		treeBorder = treeBorder.BorderForeground(primaryColor)
	}
	treePane := treeBorder.
		Width(m.treeWidth).
		Height(innerHeight).
		Render(m.tree.View())

	streamBorder := streamBorderStyle
	if m.focus == FocusStream {
		streamBorder = streamBorder.BorderForeground(primaryColor)
	}
	streamPane := streamBorder.
		Width(m.width - m.treeWidth - 5).
		Height(innerHeight).
		Render(m.stream.View())

	return lipgloss.JoinHorizontal(lipgloss.Top, treePane, " ", streamPane)
}

func (m *Model) renderStreamOnly() string {
	return streamBorderStyle.BorderForeground(primaryColor).
		Width(m.width - 2).
		Height(m.contentInnerHeight()).
		Render(m.stream.View())
}

func (m *Model) renderHelp() string {
	if m.focus == FocusTree {
		return helpStyle.Render("j/k: navigate │ space: toggle │ s: solo │ d: remove │ A: auto-discover │ q: quit")
	}
	return helpStyle.Render("j/k: scroll │ g/G: top/bottom │ A: auto-discover │ tab: tree │ q: quit")
}
