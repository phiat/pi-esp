package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/phiat/pi-esp/internal/models"
	"github.com/phiat/pi-esp/internal/parser"
)

// useCatalog points the model catalog at a fixture so context percentages are
// deterministic instead of depending on the developer's ~/.pi.
func useCatalog(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	body := `{"opencode":{"models":[{"id":"kimi-k3","contextWindow":200000}]},
	          "anthropic":{"models":[{"id":"claude-opus-4-5","contextWindow":1000000}]}}`
	if err := os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	models.Reset()
	t.Cleanup(models.Reset)
}

// sizedModel returns a laid-out model with no watcher attached (the watcher is
// only consulted for the session count and activity polling).
func sizedModel(t *testing.T, w, h int) *Model {
	t.Helper()
	m := NewModel(Config{})
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func assistantItem(sessionID, agentID, entryID, content string) parser.StreamItem {
	return parser.StreamItem{
		Type:         parser.TypeText,
		SessionID:    sessionID,
		AgentID:      agentID,
		EntryID:      entryID,
		AgentName:    "Main",
		Content:      content,
		Timestamp:    time.Now(),
		InputTokens:  1000,
		OutputTokens: 200,
		Provider:     "opencode",
		Model:        "kimi-k3",
		CostUSD:      0.02,
	}
}

func TestViewRendersEverySessionAndTranscript(t *testing.T) {
	useCatalog(t)
	m := sizedModel(t, 170, 45)

	m.tree.AddSession("s1", "/home/phiat/lab/jul/sposa", "")
	m.tree.AddSession("s2", "/tmp/scratch/pi-live", "")
	m.tree.AddChild("s2", "c1", "explore-b")
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())

	m.handleStreamItem(assistantItem("s1", "", "e1", "first session output"))
	m.handleStreamItem(assistantItem("s2", "", "e2", "second session output"))
	m.handleStreamItem(assistantItem("s2", "c1", "e3", "fork output"))

	view := stripANSI(m.View())

	for _, want := range []string{"sposa", "pi-live", "explore-b", "Main"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	for _, want := range []string{"first session output", "second session output", "fork output"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing stream content %q:\n%s", want, view)
		}
	}
	if strings.Count(view, "📂") + strings.Count(view, "📁") < 2 {
		t.Errorf("expected two session rows:\n%s", view)
	}
}

func TestHeaderAggregatesTokensAndCost(t *testing.T) {
	useCatalog(t)
	m := sizedModel(t, 170, 45)
	m.tree.AddSession("s1", "/home/u/proj", "")
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())

	first := assistantItem("s1", "", "e1", "one")
	first.CacheReadTokens = 500
	m.handleStreamItem(first)

	second := assistantItem("s1", "", "e2", "two")
	second.CacheWriteTokens = 250
	m.handleStreamItem(second)

	header := stripANSI(m.renderHeader())
	if !strings.Contains(header, "2k in") {
		t.Errorf("header should sum input tokens: %q", header)
	}
	if !strings.Contains(header, "400 out") {
		t.Errorf("header should sum output tokens: %q", header)
	}
	if !strings.Contains(header, "cache") {
		t.Errorf("header should report cache tokens: %q", header)
	}
	if !strings.Contains(header, "$0.04") {
		t.Errorf("header should sum cost: %q", header)
	}
}

func TestFormatCost(t *testing.T) {
	tests := []struct {
		usd  float64
		want string
	}{
		{0.0001234, "$0.0001"},
		{0.42, "$0.42"},
		{12.5, "$12.50"},
	}
	for _, tc := range tests {
		if got := formatCost(tc.usd); got != tc.want {
			t.Errorf("formatCost(%v) = %q, want %q", tc.usd, got, tc.want)
		}
	}
}

func TestContextPercentUsesCatalogWindow(t *testing.T) {
	useCatalog(t)
	m := sizedModel(t, 170, 45)
	m.tree.AddSession("s1", "/home/u/proj", "")

	// 20k of a 200k window → 10%.
	item := assistantItem("s1", "", "e1", "hi")
	item.InputTokens = 19_000
	item.CacheReadTokens = 1_000
	m.handleStreamItem(item)

	main := m.tree.findSession("s1").Children[0]
	if got := contextSuffix(main); got != "10%" {
		t.Errorf("context suffix = %q, want 10%% (20k of kimi-k3's 200k)", got)
	}

	// Switching to a 1M-window model rescales the denominator.
	switched := assistantItem("s1", "", "e2", "hi again")
	switched.Provider = "anthropic"
	switched.Model = "claude-opus-4-5"
	switched.InputTokens = 100_000
	switched.CacheReadTokens = 0
	m.handleStreamItem(switched)

	if got := contextSuffix(main); got != "10%" {
		t.Errorf("context suffix = %q, want 10%% (100k of claude-opus-4-5's 1M)", got)
	}
	if main.Model != "claude-opus-4-5" {
		t.Errorf("tree model = %q, want the switched model", main.Model)
	}
}

func TestSessionTitleItemRelabelsTreeInsteadOfStreaming(t *testing.T) {
	m := sizedModel(t, 170, 45)
	m.tree.AddSession("s1", "/home/u/proj", "")
	m.tree.AddChild("s1", "c1", "fork-c1")
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())

	m.handleStreamItem(parser.StreamItem{
		Type: parser.TypeSessionTitle, SessionID: "s1", EntryID: "e1", Content: "Auth refactor",
	})
	m.handleStreamItem(parser.StreamItem{
		Type: parser.TypeSessionTitle, SessionID: "s1", AgentID: "c1", EntryID: "e2", Content: "explore-b",
	})

	if got := m.tree.findSession("s1").Name; got != "Auth refactor" {
		t.Errorf("session label = %q", got)
	}
	if got := m.tree.findSession("s1").Children[1].Name; got != "explore-b" {
		t.Errorf("fork label = %q", got)
	}
	if len(m.stream.items) != 0 {
		t.Errorf("title items should not enter the stream: %+v", m.stream.items)
	}
}

func TestKeyTogglesAndFocus(t *testing.T) {
	m := sizedModel(t, 170, 45)

	press := func(key string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}

	press("t")
	if m.stream.IsThinkingEnabled() {
		t.Error("t should toggle thinking off")
	}
	press("i")
	if m.stream.IsToolInputEnabled() {
		t.Error("i should toggle tool input off")
	}
	press("o")
	if m.stream.IsToolOutputEnabled() {
		t.Error("o should toggle tool output off")
	}
	press("x")
	if m.stream.IsTextEnabled() {
		t.Error("x should toggle text off")
	}
	press("u")
	if m.stream.IsUserEnabled() {
		t.Error("u should toggle prompts off")
	}
	press("b")
	if m.stream.IsBashEnabled() {
		t.Error("b should toggle bash off")
	}
	press("a")
	if m.stream.IsAutoScrollEnabled() {
		t.Error("a should toggle auto-scroll off")
	}

	press("h")
	if m.showTree {
		t.Error("h should hide the tree pane")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != FocusTree {
		t.Error("tab should move focus to the tree")
	}
}

func TestSpaceOnTreeTogglesTranscriptVisibility(t *testing.T) {
	m := sizedModel(t, 170, 45)
	m.tree.AddSession("s1", "/home/u/proj", "")
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
	m.focus = FocusTree
	m.tree.cursor = 1 // Main

	m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})

	if m.tree.IsEnabled("s1", "") {
		t.Error("space on Main should disable that transcript")
	}
	if len(m.stream.enabledFilters) != 0 {
		t.Errorf("stream filters should follow the tree: %+v", m.stream.enabledFilters)
	}
}

func TestRemoveSessionKeyWithoutWatcher(t *testing.T) {
	m := sizedModel(t, 170, 45)
	m.tree.AddSession("s1", "/home/u/proj", "")
	m.focus = FocusTree
	m.tree.cursor = 0

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})

	if m.tree.findSession("s1") != nil {
		t.Error("d should remove the selected session from the tree")
	}
}

func TestQuitKeyStopsRendering(t *testing.T) {
	m := sizedModel(t, 170, 45)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if !m.quitting {
		t.Fatal("q should set quitting")
	}
	if got := m.View(); !strings.Contains(got, "Goodbye") {
		t.Errorf("view after quit = %q", got)
	}
}

func TestViewBeforeSizeAndOnError(t *testing.T) {
	m := NewModel(Config{})
	if got := m.View(); got != "Loading..." {
		t.Errorf("view before WindowSizeMsg = %q, want Loading...", got)
	}

	m2 := sizedModel(t, 100, 30)
	m2.Update(errMsg(os.ErrNotExist))
	if got := m2.View(); !strings.Contains(got, "Error:") {
		t.Errorf("view with error = %q", got)
	}
}

func TestNewSessionAndChildMessagesPopulateTree(t *testing.T) {
	m := sizedModel(t, 170, 45)

	m.Update(newSessionMsg{SessionID: "s1", ProjectPath: "/home/u/proj", Name: "Named run"})
	m.Update(newChildMsg{SessionID: "s1", ChildID: "c1", Name: "explore-b"})

	session := m.tree.findSession("s1")
	if session == nil {
		t.Fatal("session not added")
	}
	if session.Name != "Named run" {
		t.Errorf("session label = %q, want the pi session name", session.Name)
	}
	if len(session.Children) != 2 || session.Children[1].Name != "explore-b" {
		t.Errorf("children = %+v", session.Children)
	}
	if len(m.stream.enabledFilters) != 2 {
		t.Errorf("stream filters = %+v, want Main + fork", m.stream.enabledFilters)
	}
}

func TestNarrowTerminalKeepsPanesInsideViewport(t *testing.T) {
	useCatalog(t)
	// A width where the toggle bar must wrap: chromeHeight has to account for it
	// or the panes overflow the top of the screen.
	m := sizedModel(t, 60, 20)
	m.tree.AddSession("s1", "/home/u/proj", "")
	m.stream.SetEnabledFilters(m.tree.GetEnabledFilters())
	m.handleStreamItem(assistantItem("s1", "", "e1", strings.Repeat("long output ", 40)))

	view := m.View()
	rows := 0
	for _, line := range strings.Split(view, "\n") {
		w := lipglossWidth(stripANSI(line))
		rows += (w + 59) / 60 // how many terminal rows this line occupies
		if rows == 0 {
			rows = 1
		}
	}
	if rows > 20 {
		t.Errorf("render occupies %d rows, want ≤ 20:\n%s", rows, stripANSI(view))
	}
}
