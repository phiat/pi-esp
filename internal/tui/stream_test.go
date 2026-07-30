package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/phiat/pi-esp/internal/parser"
)

// newTestStream returns a stream view sized for rendering, showing one session.
func newTestStream(filters ...EnabledFilter) *StreamView {
	s := NewStreamView()
	s.SetSize(80, 24)
	if len(filters) == 0 {
		filters = []EnabledFilter{{SessionID: "s1"}}
	}
	s.SetEnabledFilters(filters)
	return s
}

func item(t parser.StreamItemType, sessionID, agentID, entryID, content string) parser.StreamItem {
	return parser.StreamItem{
		Type:      t,
		SessionID: sessionID,
		AgentID:   agentID,
		EntryID:   entryID,
		AgentName: "Main",
		Content:   content,
		Timestamp: time.Now(),
	}
}

func TestAddItemDedupesIdenticalEntries(t *testing.T) {
	s := newTestStream()
	it := item(parser.TypeThinking, "s1", "", "e1", "pondering")

	s.AddItem(it)
	s.AddItem(it) // same line re-read

	if len(s.items) != 1 {
		t.Errorf("items = %d, want 1", len(s.items))
	}
}

func TestAddItemKeepsDistinctBlocksFromSameEntry(t *testing.T) {
	s := newTestStream()
	// One assistant message can hold several thinking blocks.
	s.AddItem(item(parser.TypeThinking, "s1", "", "e1", "first thought"))
	s.AddItem(item(parser.TypeThinking, "s1", "", "e1", "second thought"))
	s.AddItem(item(parser.TypeToolInput, "s1", "", "e1", "ls"))

	if len(s.items) != 3 {
		t.Errorf("items = %d, want 3: %+v", len(s.items), s.items)
	}
}

func TestAddItemKeepsRepeatedToolIDsAcrossSessions(t *testing.T) {
	// pi tool-call ids ("write_0") are provider-generated and repeat across
	// sessions, so they must not be the dedupe key.
	s := newTestStream(EnabledFilter{SessionID: "s1"}, EnabledFilter{SessionID: "s2"})

	a := item(parser.TypeToolInput, "s1", "", "e1", "/a.txt")
	a.ToolID = "write_0"
	a.ToolName = "write"
	b := item(parser.TypeToolInput, "s2", "", "e1", "/b.txt")
	b.ToolID = "write_0"
	b.ToolName = "write"

	s.AddItem(a)
	s.AddItem(b)

	if len(s.items) != 2 {
		t.Fatalf("items = %d, want both sessions' calls kept", len(s.items))
	}
	out := s.viewport.View()
	if !strings.Contains(out, "/a.txt") || !strings.Contains(out, "/b.txt") {
		t.Errorf("both tool calls should render:\n%s", out)
	}
}

func TestAddItemKeepsSameEntryIDAcrossTranscripts(t *testing.T) {
	// Entry ids are 8-char hex and only unique within a session file.
	s := newTestStream(EnabledFilter{SessionID: "s1"}, EnabledFilter{SessionID: "s1", AgentID: "c1"})
	s.AddItem(item(parser.TypeThinking, "s1", "", "e1", "main thought"))
	s.AddItem(item(parser.TypeThinking, "s1", "c1", "e1", "fork thought"))

	if len(s.items) != 2 {
		t.Errorf("items = %d, want 2", len(s.items))
	}
}

func TestAddItemWithoutEntryIDIsAlwaysKept(t *testing.T) {
	s := newTestStream()
	it := item(parser.TypeToolOutput, "s1", "", "", "output")
	s.AddItem(it)
	s.AddItem(it)
	if len(s.items) != 2 {
		t.Errorf("items = %d, want 2 (no id → no dedupe)", len(s.items))
	}
}

func TestAddItemTrimsToMaxAndRebuildsDedupeSet(t *testing.T) {
	s := newTestStream()
	for i := 0; i < MaxStreamItems+50; i++ {
		s.AddItem(item(parser.TypeThinking, "s1", "", string(rune(i)), "t"))
	}
	if len(s.items) != MaxStreamItems {
		t.Errorf("items = %d, want %d", len(s.items), MaxStreamItems)
	}
	if len(s.seenEntries) != MaxStreamItems {
		t.Errorf("dedupe set = %d entries, want it rebuilt to %d", len(s.seenEntries), MaxStreamItems)
	}
}

func TestSessionFilterHidesOtherSessions(t *testing.T) {
	s := newTestStream(EnabledFilter{SessionID: "s1"})
	s.AddItem(item(parser.TypeText, "s1", "", "e1", "visible text"))
	s.AddItem(item(parser.TypeText, "s2", "", "e2", "hidden text"))

	out := s.viewport.View()
	if !strings.Contains(out, "visible text") {
		t.Errorf("enabled session should render:\n%s", out)
	}
	if strings.Contains(out, "hidden text") {
		t.Errorf("disabled session should not render:\n%s", out)
	}
}

func TestTypeTogglesFilterContent(t *testing.T) {
	tests := []struct {
		name    string
		item    parser.StreamItem
		toggle  func(*StreamView)
		enabled func(*StreamView) bool
		marker  string
	}{
		{"thinking", item(parser.TypeThinking, "s1", "", "e1", "deep thoughts"),
			(*StreamView).ToggleThinking, (*StreamView).IsThinkingEnabled, "deep thoughts"},
		{"tool input", item(parser.TypeToolInput, "s1", "", "e2", "ls -la"),
			(*StreamView).ToggleToolInput, (*StreamView).IsToolInputEnabled, "ls -la"},
		{"tool output", item(parser.TypeToolOutput, "s1", "", "e3", "a.txt"),
			(*StreamView).ToggleToolOutput, (*StreamView).IsToolOutputEnabled, "a.txt"},
		{"text", item(parser.TypeText, "s1", "", "e4", "here you go"),
			(*StreamView).ToggleText, (*StreamView).IsTextEnabled, "here you go"},
		{"user prompt", item(parser.TypeUserPrompt, "s1", "", "e5", "make a grid"),
			(*StreamView).ToggleUser, (*StreamView).IsUserEnabled, "make a grid"},
		{"bash", item(parser.TypeBashExec, "s1", "", "e6", "build output"),
			(*StreamView).ToggleBash, (*StreamView).IsBashEnabled, "build output"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStream()
			s.AddItem(tc.item)

			if !tc.enabled(s) {
				t.Fatal("filter should start enabled")
			}
			if !strings.Contains(s.viewport.View(), tc.marker) {
				t.Fatalf("content missing while enabled:\n%s", s.viewport.View())
			}

			tc.toggle(s)
			if tc.enabled(s) {
				t.Fatal("filter should be disabled after toggle")
			}
			if strings.Contains(s.viewport.View(), tc.marker) {
				t.Errorf("content still rendered while disabled:\n%s", s.viewport.View())
			}
		})
	}
}

func TestMarkersRenderAsSingleLines(t *testing.T) {
	tests := []struct {
		name string
		item parser.StreamItem
		want string
	}{
		{"compaction", item(parser.TypeCompactMarker, "s1", "", "e1", "120k pre-tokens"), "── compacted (120k pre-tokens) ──"},
		{"compaction bare", item(parser.TypeCompactMarker, "s1", "", "e1", ""), "── compacted ──"},
		{"branch", item(parser.TypeBranchMarker, "s1", "", "e2", "branch left from f6g7"), "── branch left from f6g7 ──"},
		{"api error", item(parser.TypeAPIError, "s1", "", "e3", "529 Overloaded"), "── API error: 529 Overloaded ──"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStream()
			got := stripANSI(s.renderItem(tc.item, 60))
			if got != tc.want {
				t.Errorf("renderItem = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionEventMarker(t *testing.T) {
	s := newTestStream()
	it := item(parser.TypeSessionEvent, "s1", "", "e1", "opencode/kimi-k3")
	it.ToolName = "model"

	got := stripANSI(s.renderItem(it, 60))
	if got != "── model: opencode/kimi-k3 ──" {
		t.Errorf("renderItem = %q", got)
	}

	bare := item(parser.TypeSessionEvent, "s1", "", "e2", "")
	bare.ToolName = "aborted"
	if got := stripANSI(s.renderItem(bare, 60)); got != "── aborted ──" {
		t.Errorf("renderItem(bare) = %q", got)
	}
}

func TestToolOutputHeaderShowsNameDurationAndError(t *testing.T) {
	s := newTestStream()
	ok := item(parser.TypeToolOutput, "s1", "", "e1", "done")
	ok.ToolName = "bash"
	ok.DurationMs = 2500

	got := stripANSI(s.renderItem(ok, 60))
	if !strings.Contains(got, "bash result") {
		t.Errorf("header should name the tool: %q", got)
	}
	if !strings.Contains(got, "(2.5s)") {
		t.Errorf("header should show the derived duration: %q", got)
	}

	failed := item(parser.TypeToolOutput, "s1", "", "e2", "boom")
	failed.ToolName = "read"
	failed.IsError = true
	if got := stripANSI(s.renderItem(failed, 60)); !strings.Contains(got, "✗") {
		t.Errorf("failed result should be marked: %q", got)
	}
}

func TestBashExecItemShowsCommandAndOutput(t *testing.T) {
	s := newTestStream()
	it := item(parser.TypeBashExec, "s1", "", "e1", "3 tests failed")
	it.ToolName = "go test ./...  (exit 1)"

	got := stripANSI(s.renderItem(it, 60))
	if !strings.Contains(got, "go test ./...") || !strings.Contains(got, "exit 1") {
		t.Errorf("bash header = %q", got)
	}
	if !strings.Contains(got, "3 tests failed") {
		t.Errorf("bash output missing: %q", got)
	}
}

func TestForkTranscriptsGetDistinctNameStyle(t *testing.T) {
	s := newTestStream(EnabledFilter{SessionID: "s1", AgentID: "c1"})
	it := item(parser.TypeText, "s1", "c1", "e1", "from the fork")
	it.AgentName = "explore-b"

	got := stripANSI(s.renderItem(it, 60))
	if !strings.HasPrefix(got, "explore-b » ") {
		t.Errorf("fork item should be labelled with its name: %q", got)
	}
}

func TestTruncateContentCapsLines(t *testing.T) {
	s := newTestStream()
	lines := make([]string, MaxLinesPerItem+10)
	for i := range lines {
		lines[i] = "line"
	}

	got := s.truncateContent(strings.Join(lines, "\n"), 60)
	if !strings.Contains(stripANSI(got), "(10 more lines)") {
		t.Errorf("expected a truncation notice, got:\n%s", got)
	}
}

func TestTruncateContentWrapsWideRunes(t *testing.T) {
	s := newTestStream()
	// Each CJK rune is 2 columns, so 5 of them exceed a width of 6.
	got := s.truncateContent("日本語日本語", 6)
	lines := strings.Split(got, "\n")
	if len(lines) < 2 {
		t.Fatalf("expected wrapping, got %q", got)
	}
	for _, line := range lines {
		if w := displayWidth(line); w > 6 {
			t.Errorf("wrapped line width = %d, want ≤ 6: %q", w, line)
		}
	}
}

func TestScrollDisablesAutoScroll(t *testing.T) {
	s := newTestStream()
	if !s.IsAutoScrollEnabled() {
		t.Fatal("auto-scroll should start on")
	}
	s.ScrollUp(3)
	if s.IsAutoScrollEnabled() {
		t.Error("scrolling up should pin the viewport")
	}
	s.ToggleAutoScroll()
	if !s.IsAutoScrollEnabled() {
		t.Error("toggle should re-enable auto-scroll")
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		ms   int64
		want string
	}{
		{250, "(250ms)"},
		{2500, "(2.5s)"},
		{150_000, "(2.5m)"},
	}
	for _, tc := range tests {
		if got := formatDuration(tc.ms); got != tc.want {
			t.Errorf("formatDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

// stripANSI removes escape sequences so assertions can match plain text.
func stripANSI(s string) string {
	var b strings.Builder
	inEscape := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			inEscape = true
		case inEscape && r == 'm':
			inEscape = false
		case !inEscape:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// displayWidth measures terminal columns for the wrap assertions.
func displayWidth(s string) int {
	return lipglossWidth(stripANSI(s))
}
