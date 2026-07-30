package tui

import (
	"strings"
	"testing"
)

func TestAddSessionCreatesMainNode(t *testing.T) {
	tree := NewTreeView()
	session := tree.AddSession("s1", "/home/u/my-project", "")

	if session.Name != "my-project" {
		t.Errorf("session label = %q, want the last cwd segment", session.Name)
	}
	if len(session.Children) != 1 || session.Children[0].Type != NodeTypeMain {
		t.Fatalf("children = %+v, want one Main node", session.Children)
	}
	if len(tree.nodes) != 2 {
		t.Errorf("flattened nodes = %d, want session + Main", len(tree.nodes))
	}
}

func TestAddSessionPrefersSessionName(t *testing.T) {
	tree := NewTreeView()
	session := tree.AddSession("s1", "/home/u/my-project", "Refactor auth")
	if session.Name != "Refactor auth" {
		t.Errorf("session label = %q, want the pi session name", session.Name)
	}
}

func TestAddSessionIsIdempotent(t *testing.T) {
	tree := NewTreeView()
	first := tree.AddSession("s1", "/home/u/proj", "")
	second := tree.AddSession("s1", "/home/u/proj", "")
	if first != second {
		t.Error("re-adding a session should return the existing node")
	}
	if len(tree.Root.Children) != 1 {
		t.Errorf("root children = %d, want 1", len(tree.Root.Children))
	}
}

func TestSessionLabelTruncates(t *testing.T) {
	long := strings.Repeat("x", 40)
	if got := sessionLabel("/home/u/"+long, ""); len(got) != 20 {
		t.Errorf("label length = %d, want 20", len(got))
	}
}

func TestAddChildNestsUnderSession(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "c1", "explore-b")
	tree.AddChild("s1", "c1", "explore-b") // duplicate ignored

	session := tree.findSession("s1")
	if len(session.Children) != 2 {
		t.Fatalf("children = %+v, want Main + one fork", session.Children)
	}
	child := session.Children[1]
	if child.Type != NodeTypeChild || child.Name != "explore-b" || child.SessionID != "s1" {
		t.Errorf("child node = %+v", child)
	}
}

func TestAddChildDefaultsToForkLabel(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "abcdef123456", "")

	child := tree.findSession("s1").Children[1]
	if child.Name != "fork-abcdef12" {
		t.Errorf("child label = %q, want fork-abcdef12", child.Name)
	}
}

func TestAddChildWithUnknownSessionIsNoop(t *testing.T) {
	tree := NewTreeView()
	tree.AddChild("missing", "c1", "x")
	if len(tree.nodes) != 0 {
		t.Errorf("nodes = %d, want 0", len(tree.nodes))
	}
}

func TestGetEnabledFilters(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "c1", "fork")

	filters := tree.GetEnabledFilters()
	if len(filters) != 2 {
		t.Fatalf("filters = %+v, want Main + fork", filters)
	}
	if !tree.IsEnabled("s1", "") || !tree.IsEnabled("s1", "c1") {
		t.Error("both transcripts should start enabled")
	}
	if tree.IsEnabled("s1", "nope") {
		t.Error("unknown transcript should not be enabled")
	}
}

func TestToggleDisablesTranscript(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")

	tree.cursor = 1 // the Main node
	tree.Toggle()

	if tree.IsEnabled("s1", "") {
		t.Error("Main should be disabled after toggle")
	}
	if len(tree.GetEnabledFilters()) != 0 {
		t.Errorf("filters = %+v, want none", tree.GetEnabledFilters())
	}
}

func TestToggleCollapsesSessionAndHidesChildren(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "c1", "fork")

	tree.cursor = 0 // the session node
	tree.Toggle()

	session := tree.findSession("s1")
	if !session.Collapsed {
		t.Fatal("session should be collapsed")
	}
	if len(tree.nodes) != 1 {
		t.Errorf("visible nodes = %d, want just the session row", len(tree.nodes))
	}
	if len(tree.GetEnabledFilters()) != 0 {
		t.Errorf("collapsed session should contribute no stream filters, got %+v", tree.GetEnabledFilters())
	}

	tree.Toggle() // expand again
	if session.Collapsed {
		t.Error("session should be expanded")
	}
	if !session.Pinned {
		t.Error("manual expand should pin the session against auto-collapse")
	}
	if len(tree.GetEnabledFilters()) != 2 {
		t.Errorf("filters after expand = %+v", tree.GetEnabledFilters())
	}
}

func TestSetCollapsedMovesCursorOutOfHiddenSubtree(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "c1", "fork")

	tree.cursor = 2 // the fork node
	tree.SetCollapsed("s1", true)

	if node := tree.GetSelectedNode(); node == nil || node.Type != NodeTypeSession {
		t.Errorf("cursor should jump to the session row, got %+v", node)
	}
	if tree.findSession("s1").Pinned {
		t.Error("auto-collapse must not pin the session")
	}
}

func TestSetCollapsedIsIdempotent(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.SetCollapsed("s1", false) // already expanded
	if tree.findSession("s1").Collapsed {
		t.Error("session should still be expanded")
	}
	tree.SetCollapsed("missing", true) // no panic on unknown session
}

func TestSoloIsolatesAndRestores(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddSession("s2", "/home/u/b", "")

	// Solo the first session.
	tree.cursor = 0
	tree.Solo()

	if !tree.IsEnabled("s1", "") {
		t.Error("soloed session's Main should stay enabled")
	}
	if tree.IsEnabled("s2", "") {
		t.Error("other sessions should be disabled")
	}

	// Solo again → everything back on.
	tree.Solo()
	if !tree.IsEnabled("s1", "") || !tree.IsEnabled("s2", "") {
		t.Error("re-soloing should re-enable everything")
	}
}

func TestSoloExpandsCollapsedSession(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork")
	tree.SetCollapsed("s1", true)

	tree.cursor = 0
	tree.Solo()

	session := tree.findSession("s1")
	if session.Collapsed {
		t.Error("soloing a collapsed session should expand it")
	}
	if !session.Pinned {
		t.Error("force-expanding via Solo should pin the session")
	}
	if len(tree.GetEnabledFilters()) != 2 {
		t.Errorf("filters = %+v, want Main + fork", tree.GetEnabledFilters())
	}
}

func TestSoloOnTranscriptKeepsParentEnabled(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork")

	tree.cursor = 2 // the fork
	tree.Solo()

	if !tree.IsEnabled("s1", "c1") {
		t.Error("soloed fork should be enabled")
	}
	if tree.IsEnabled("s1", "") {
		t.Error("sibling Main should be disabled")
	}
	if !tree.findSession("s1").Enabled {
		t.Error("the parent session row should stay enabled")
	}
}

func TestGetSelectedSession(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork")

	for cursor, want := range map[int]string{0: "s1", 1: "s1", 2: "s1"} {
		tree.cursor = cursor
		if got := tree.GetSelectedSession(); got != want {
			t.Errorf("cursor %d → %q, want %q", cursor, got, want)
		}
	}

	empty := NewTreeView()
	if got := empty.GetSelectedSession(); got != "" {
		t.Errorf("empty tree → %q", got)
	}
}

func TestRemoveSession(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddSession("s2", "/home/u/b", "")

	tree.RemoveSession("s1")

	if tree.findSession("s1") != nil {
		t.Error("session should be gone")
	}
	if len(tree.Root.Children) != 1 {
		t.Errorf("root children = %d, want 1", len(tree.Root.Children))
	}
	if len(tree.GetEnabledFilters()) != 1 {
		t.Errorf("filters = %+v, want only s2", tree.GetEnabledFilters())
	}
}

func TestSetSessionTitleAndChildTitle(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork-c1")

	tree.SetSessionTitle("s1", "Auth refactor")
	if got := tree.findSession("s1").Name; got != "Auth refactor" {
		t.Errorf("session name = %q", got)
	}

	tree.SetChildTitle("s1", "c1", "explore-b")
	if got := tree.findSession("s1").Children[1].Name; got != "explore-b" {
		t.Errorf("child name = %q", got)
	}

	// Empty titles and unknown targets are no-ops.
	tree.SetSessionTitle("s1", "")
	tree.SetChildTitle("s1", "missing", "x")
	tree.SetChildTitle("missing", "c1", "x")
	if got := tree.findSession("s1").Name; got != "Auth refactor" {
		t.Errorf("name changed unexpectedly: %q", got)
	}
}

func TestSetSessionTitleTruncates(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.SetSessionTitle("s1", strings.Repeat("y", 40))
	if got := len(tree.findSession("s1").Name); got != 25 {
		t.Errorf("title length = %d, want 25", got)
	}
}

func TestUpdateContextAndSuffix(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork")

	tree.UpdateContext("s1", "", 200_000, 1_000_000, "claude-opus-4-5")
	main := tree.findSession("s1").Children[0]
	if got := contextSuffix(main); got != "20%" {
		t.Errorf("Main context suffix = %q, want 20%%", got)
	}
	if main.Model != "claude-opus-4-5" {
		t.Errorf("Main model = %q", main.Model)
	}

	// A later, smaller snapshot overwrites rather than accumulating.
	tree.UpdateContext("s1", "", 100_000, 1_000_000, "claude-opus-4-5")
	if got := contextSuffix(main); got != "10%" {
		t.Errorf("context suffix after second snapshot = %q, want 10%%", got)
	}

	tree.UpdateContext("s1", "c1", 50_000, 200_000, "kimi-k3")
	if got := contextSuffix(tree.findSession("s1").Children[1]); got != "25%" {
		t.Errorf("fork context suffix = %q, want 25%%", got)
	}

	// Sessions and un-observed transcripts show nothing.
	if got := contextSuffix(tree.findSession("s1")); got != "" {
		t.Errorf("session suffix = %q, want empty", got)
	}
	tree.UpdateContext("missing", "", 1, 2, "m") // no panic
}

func TestUpdateActivityRollsUpToSession(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork")

	tree.UpdateActivity("s1", "", false)
	tree.UpdateActivity("s1", "c1", false)
	if tree.findSession("s1").IsActive {
		t.Error("session should be inactive when no transcript is active")
	}

	tree.UpdateActivity("s1", "c1", true)
	if !tree.findSession("s1").IsActive {
		t.Error("session should be active when a fork is active")
	}
}

func TestUpdateActivitySortsActiveFirstKeepingMainOnTop(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/a", "")
	tree.AddChild("s1", "c1", "fork-1")
	tree.AddChild("s1", "c2", "fork-2")

	tree.UpdateActivity("s1", "c1", false)
	tree.UpdateActivity("s1", "c2", true)

	children := tree.findSession("s1").Children
	if children[0].Type != NodeTypeMain {
		t.Errorf("Main should stay first, got %+v", children[0])
	}
	if children[1].ID != "c2" {
		t.Errorf("active fork should bubble above the idle one, order = %q,%q", children[1].ID, children[2].ID)
	}
}

func TestNavigationClamps(t *testing.T) {
	tree := NewTreeView()
	tree.MoveUp()   // no panic on an empty tree
	tree.MoveDown() // no panic

	tree.AddSession("s1", "/home/u/a", "")
	tree.MoveUp()
	if tree.cursor != 0 {
		t.Errorf("cursor = %d, want 0", tree.cursor)
	}
	for i := 0; i < 5; i++ {
		tree.MoveDown()
	}
	if tree.cursor != len(tree.nodes)-1 {
		t.Errorf("cursor = %d, want %d", tree.cursor, len(tree.nodes)-1)
	}
}

func TestViewRendersRowsWithinPaneWidth(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/my-project", "")
	tree.AddChild("s1", "c1", "explore-branch")
	tree.UpdateContext("s1", "", 100_000, 1_000_000, "claude-opus-4-5")
	tree.SetSize(30, 10)

	out := tree.View()
	for i, line := range strings.Split(out, "\n") {
		if w := lipglossWidth(line); w > 26 { // 30 - border(2) - padding(2)
			t.Errorf("line %d width = %d, want ≤ 26: %q", i, w, line)
		}
	}
	if !strings.Contains(out, "my-project") {
		t.Errorf("tree should show the session label:\n%s", out)
	}
	if !strings.Contains(out, "10%") {
		t.Errorf("tree should show the context suffix:\n%s", out)
	}
}

func TestViewShowsHiddenForkCountWhenCollapsed(t *testing.T) {
	tree := NewTreeView()
	tree.AddSession("s1", "/home/u/proj", "")
	tree.AddChild("s1", "c1", "fork-1")
	tree.AddChild("s1", "c2", "fork-2")
	tree.SetCollapsed("s1", true)
	tree.SetSize(30, 10)

	if out := tree.View(); !strings.Contains(out, "(+2)") {
		t.Errorf("collapsed session should advertise hidden forks:\n%s", out)
	}
}

func TestViewOnEmptyTree(t *testing.T) {
	tree := NewTreeView()
	tree.SetSize(30, 10)
	if out := tree.View(); !strings.Contains(out, "Waiting for pi sessions") {
		t.Errorf("empty tree view = %q", out)
	}
}

func TestViewCapsRowsToHeight(t *testing.T) {
	tree := NewTreeView()
	for i := 0; i < 10; i++ {
		id := string(rune('a' + i))
		tree.AddSession(id, "/home/u/"+id, "")
	}
	tree.SetSize(30, 6) // inner height 4

	lines := strings.Split(tree.View(), "\n")
	if len(lines) != 4 {
		t.Errorf("rendered %d rows, want 4", len(lines))
	}
}
