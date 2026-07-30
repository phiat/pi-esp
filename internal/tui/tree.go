package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// NodeType indicates the type of tree node
type NodeType int

const (
	NodeTypeRoot    NodeType = iota
	NodeTypeSession          // A pi session
	NodeTypeMain             // The session's own transcript
	NodeTypeChild            // A session forked from this one (/fork, /clone, subagent extensions)

	// ChildIDDisplayLength is how many chars of a child session ID to show
	ChildIDDisplayLength = 8
)

// TreeNode represents a node in the session tree
type TreeNode struct {
	Type      NodeType
	ID        string // session ID for sessions and children
	SessionID string // owning session (for main/child nodes)
	Name      string
	Enabled   bool
	IsActive  bool
	Children  []*TreeNode
	Parent    *TreeNode

	// Per-transcript context size (Main/Child nodes only). ContextTokens is the
	// most recent input+cacheRead+cacheWrite snapshot; ContextWindow is the
	// model's window from pi's model catalog. Both stay zero until an assistant
	// message with usage arrives.
	ContextTokens int64
	ContextWindow int64

	// Model is the provider/model last seen on this transcript, shown in the
	// tree because a pi session can switch models (and providers) mid-run.
	Model string

	// Session-only collapse state (used by -c / auto-collapse).
	Collapsed bool
	Pinned    bool
}

// TreeView manages the tree of sessions and their forks
type TreeView struct {
	Root   *TreeNode
	nodes  []*TreeNode // flattened list for navigation
	cursor int
	width  int
	height int
}

// NewTreeView creates a new tree view with a hidden root
func NewTreeView() *TreeView {
	return &TreeView{
		Root: &TreeNode{
			Type:    NodeTypeRoot,
			Name:    "Sessions",
			Enabled: true,
		},
		nodes:  []*TreeNode{},
		cursor: 0,
	}
}

// AddSession adds a session (with its Main child) to the tree. name, when
// non-empty, is pi's session_info display name and wins over the project path.
func (t *TreeView) AddSession(sessionID, projectPath, name string) *TreeNode {
	for _, child := range t.Root.Children {
		if child.ID == sessionID {
			return child
		}
	}

	session := &TreeNode{
		Type:     NodeTypeSession,
		ID:       sessionID,
		Name:     sessionLabel(projectPath, name),
		Enabled:  true,
		IsActive: true,
		Parent:   t.Root,
	}

	session.Children = append(session.Children, &TreeNode{
		Type:      NodeTypeMain,
		SessionID: sessionID,
		Name:      "Main",
		Enabled:   true,
		IsActive:  true,
		Parent:    session,
	})

	t.Root.Children = append(t.Root.Children, session)
	t.rebuildNodeList()
	return session
}

// sessionLabel picks a compact label: the session name if it has one, else the
// last path segment of its cwd.
func sessionLabel(projectPath, name string) string {
	label := name
	if label == "" {
		label = projectPath
		if parts := strings.Split(projectPath, "/"); len(parts) > 1 {
			label = parts[len(parts)-1]
		}
	}
	if len(label) > 20 {
		label = label[:20]
	}
	return label
}

// AddChild nests a forked/child session under its parent session.
func (t *TreeView) AddChild(sessionID, childID, name string) {
	session := t.findSession(sessionID)
	if session == nil {
		return
	}

	for _, child := range session.Children {
		if child.Type == NodeTypeChild && child.ID == childID {
			return
		}
	}

	displayName := name
	if displayName == "" {
		displayName = "fork-" + shortID(childID)
	}
	if len(displayName) > 20 {
		displayName = displayName[:20]
	}

	session.Children = append(session.Children, &TreeNode{
		Type:      NodeTypeChild,
		ID:        childID,
		SessionID: sessionID,
		Name:      displayName,
		Enabled:   true,
		IsActive:  true,
		Parent:    session,
	})
	t.rebuildNodeList()
}

func shortID(id string) string {
	if len(id) <= ChildIDDisplayLength {
		return id
	}
	return id[:ChildIDDisplayLength]
}

// findSession returns the session node with the given ID.
func (t *TreeView) findSession(sessionID string) *TreeNode {
	for _, child := range t.Root.Children {
		if child.Type == NodeTypeSession && child.ID == sessionID {
			return child
		}
	}
	return nil
}

// GetSelectedNode returns the currently selected node
func (t *TreeView) GetSelectedNode() *TreeNode {
	if t.cursor >= 0 && t.cursor < len(t.nodes) {
		return t.nodes[t.cursor]
	}
	return nil
}

// rebuildNodeList flattens the tree for navigation (excluding the hidden root)
func (t *TreeView) rebuildNodeList() {
	t.nodes = nil
	for _, child := range t.Root.Children {
		t.flattenNode(child)
	}
	if t.cursor >= len(t.nodes) {
		t.cursor = max(0, len(t.nodes)-1)
	}
}

func (t *TreeView) flattenNode(node *TreeNode) {
	t.nodes = append(t.nodes, node)
	// Collapsed sessions hide their children from navigation AND from the
	// stream's enabled-filter set (GetEnabledFilters walks t.nodes).
	if node.Type == NodeTypeSession && node.Collapsed {
		return
	}
	for _, child := range node.Children {
		t.flattenNode(child)
	}
}

// MoveUp moves the cursor up
func (t *TreeView) MoveUp() {
	if t.cursor > 0 {
		t.cursor--
	}
}

// MoveDown moves the cursor down
func (t *TreeView) MoveDown() {
	if t.cursor < len(t.nodes)-1 {
		t.cursor++
	}
}

// Toggle toggles the current node.
//
// On a session node, space collapses/expands (hiding children from the tree and
// the stream). Manually expanding pins the session so auto-collapse leaves it
// alone until it wakes again. On Main/Child nodes, space toggles that
// transcript's visibility.
func (t *TreeView) Toggle() {
	if t.cursor < 0 || t.cursor >= len(t.nodes) {
		return
	}
	node := t.nodes[t.cursor]
	if node.Type == NodeTypeSession {
		node.Collapsed = !node.Collapsed
		if !node.Collapsed {
			node.Pinned = true
		}
		t.rebuildNodeList()
		return
	}
	node.Enabled = !node.Enabled
}

// Solo isolates the selected node: everything else off, this one on. Soloing an
// already-soloed node re-enables everything. Soloing a collapsed session
// force-expands and pins it, since the point is to see its output.
func (t *TreeView) Solo() {
	if t.cursor < 0 || t.cursor >= len(t.nodes) {
		return
	}
	selected := t.nodes[t.cursor]

	if t.isSoloed(selected) {
		setAllEnabled(t.Root, true)
		return
	}

	for _, session := range t.Root.Children {
		setAllEnabled(session, false)
	}

	if selected.Type == NodeTypeSession && selected.Collapsed {
		selected.Collapsed = false
		selected.Pinned = true
		defer t.rebuildNodeList()
	}

	switch selected.Type {
	case NodeTypeSession:
		setAllEnabled(selected, true)
	case NodeTypeMain, NodeTypeChild:
		if selected.Parent != nil {
			selected.Parent.Enabled = true
		}
		selected.Enabled = true
	}
}

func (t *TreeView) isSoloed(selected *TreeNode) bool {
	if !selected.Enabled {
		return false
	}
	// A collapsed session contributes nothing to the stream, so it can't already
	// be soloed — otherwise soloing the only session in the tree would
	// short-circuit into "un-solo" and never force-expand it.
	if selected.Type == NodeTypeSession && selected.Collapsed {
		return false
	}

	for _, session := range t.Root.Children {
		if selected.Type == NodeTypeSession {
			if session != selected && session.Enabled {
				return false
			}
			continue
		}
		for _, child := range session.Children {
			if child != selected && child.Enabled {
				return false
			}
		}
	}
	return true
}

func setAllEnabled(node *TreeNode, enabled bool) {
	node.Enabled = enabled
	for _, child := range node.Children {
		setAllEnabled(child, enabled)
	}
}

// GetSelectedSession returns the session ID of the selected node (or of its
// parent session).
func (t *TreeView) GetSelectedSession() string {
	if t.cursor < 0 || t.cursor >= len(t.nodes) {
		return ""
	}
	node := t.nodes[t.cursor]
	switch node.Type {
	case NodeTypeSession:
		return node.ID
	case NodeTypeMain, NodeTypeChild:
		return node.SessionID
	}
	return ""
}

// SetCollapsed updates a session's collapse state. When collapsing, a cursor
// sitting on a now-hidden child jumps up to the session row. Expanding here
// does NOT pin — the caller decides (auto-wake vs. user Toggle).
func (t *TreeView) SetCollapsed(sessionID string, collapsed bool) {
	session := t.findSession(sessionID)
	if session == nil || session.Collapsed == collapsed {
		return
	}

	cursorNode := t.GetSelectedNode()
	session.Collapsed = collapsed
	t.rebuildNodeList()

	if collapsed && cursorNode != nil && cursorNode != session && t.nodeInSubtree(cursorNode, session) {
		for i, n := range t.nodes {
			if n == session {
				t.cursor = i
				break
			}
		}
	}
}

// SetPinned exempts a session from auto-collapse until it next wakes up.
func (t *TreeView) SetPinned(sessionID string, pinned bool) {
	if session := t.findSession(sessionID); session != nil {
		session.Pinned = pinned
	}
}

// nodeInSubtree reports whether needle appears anywhere under root.
func (t *TreeView) nodeInSubtree(needle, root *TreeNode) bool {
	if root == needle {
		return true
	}
	for _, c := range root.Children {
		if t.nodeInSubtree(needle, c) {
			return true
		}
	}
	return false
}

// SetSessionTitle relabels a session when pi reports a session_info name
// (/name, --name, or an extension calling setSessionName).
func (t *TreeView) SetSessionTitle(sessionID, title string) {
	if title == "" {
		return
	}
	if len(title) > 25 {
		title = title[:25]
	}
	if session := t.findSession(sessionID); session != nil {
		session.Name = title
	}
}

// SetChildTitle relabels a nested (forked) session when it reports a name.
func (t *TreeView) SetChildTitle(sessionID, childID, title string) {
	if title == "" {
		return
	}
	if len(title) > 25 {
		title = title[:25]
	}
	session := t.findSession(sessionID)
	if session == nil {
		return
	}
	for _, child := range session.Children {
		if child.Type == NodeTypeChild && child.ID == childID {
			child.Name = title
			return
		}
	}
}

// RemoveSession drops a session and its children from the tree.
func (t *TreeView) RemoveSession(sessionID string) {
	for i, child := range t.Root.Children {
		if child.Type == NodeTypeSession && child.ID == sessionID {
			t.Root.Children = append(t.Root.Children[:i], t.Root.Children[i+1:]...)
			break
		}
	}
	t.rebuildNodeList()
}

// UpdateContext records the latest context snapshot for a Main/Child node.
// childID == "" targets the session's Main node. Tokens overwrite rather than
// accumulate — context size is a rolling snapshot, not a sum.
func (t *TreeView) UpdateContext(sessionID, childID string, tokens, window int64, model string) {
	session := t.findSession(sessionID)
	if session == nil {
		return
	}
	for _, child := range session.Children {
		isTarget := (childID == "" && child.Type == NodeTypeMain) ||
			(childID != "" && child.Type == NodeTypeChild && child.ID == childID)
		if !isTarget {
			continue
		}
		child.ContextTokens = tokens
		child.ContextWindow = window
		if model != "" {
			child.Model = model
		}
		return
	}
}

// UpdateActivity refreshes active status and re-sorts nodes.
func (t *TreeView) UpdateActivity(sessionID, childID string, isActive bool) {
	session := t.findSession(sessionID)
	if session == nil {
		return
	}

	sessionHasActive := false
	for _, child := range session.Children {
		if child.Type == NodeTypeMain && childID == "" {
			child.IsActive = isActive
		} else if child.Type == NodeTypeChild && child.ID == childID {
			child.IsActive = isActive
		}
		if child.IsActive {
			sessionHasActive = true
		}
	}
	session.IsActive = sessionHasActive

	t.sortChildren(session)
	t.sortChildren(t.Root)
	t.rebuildNodeList()
}

// sortChildren bubbles active nodes up, keeping Main first within a session.
func (t *TreeView) sortChildren(parent *TreeNode) {
	if len(parent.Children) <= 1 {
		return
	}

	for i := 1; i < len(parent.Children); i++ {
		for j := i; j > 0; j-- {
			curr := parent.Children[j]
			prev := parent.Children[j-1]

			if prev.Type == NodeTypeMain {
				break
			}
			if curr.IsActive && !prev.IsActive {
				parent.Children[j], parent.Children[j-1] = parent.Children[j-1], parent.Children[j]
			} else {
				break
			}
		}
	}
}

// EnabledFilter identifies one visible transcript.
type EnabledFilter struct {
	SessionID string
	AgentID   string // empty means the session's own transcript
}

// GetEnabledFilters returns every enabled session/transcript pair.
func (t *TreeView) GetEnabledFilters() []EnabledFilter {
	var filters []EnabledFilter
	for _, node := range t.nodes {
		if !node.Enabled {
			continue
		}
		switch node.Type {
		case NodeTypeMain:
			filters = append(filters, EnabledFilter{SessionID: node.SessionID})
		case NodeTypeChild:
			filters = append(filters, EnabledFilter{SessionID: node.SessionID, AgentID: node.ID})
		}
	}
	return filters
}

// IsEnabled reports whether a session/transcript pair is visible.
func (t *TreeView) IsEnabled(sessionID, childID string) bool {
	for _, node := range t.nodes {
		if !node.Enabled {
			continue
		}
		if node.Type == NodeTypeMain && node.SessionID == sessionID && childID == "" {
			return true
		}
		if node.Type == NodeTypeChild && node.SessionID == sessionID && node.ID == childID {
			return true
		}
	}
	return false
}

// SetSize sets the pane dimensions.
func (t *TreeView) SetSize(width, height int) {
	t.width = width
	t.height = height
}

// View renders the tree.
func (t *TreeView) View() string {
	if len(t.nodes) == 0 {
		return mutedStyle.Render("Waiting for pi sessions...")
	}

	var b strings.Builder

	for i, node := range t.nodes {
		depth := t.getDepth(node) - 1 // -1 for the hidden root
		if depth < 0 {
			depth = 0
		}
		indent := strings.Repeat("  ", depth)

		branch := ""
		if depth > 0 {
			if t.isLastChild(node) {
				branch = "└─"
			} else {
				branch = "├─"
			}
		}

		icon := ""
		switch node.Type {
		case NodeTypeSession:
			arrow := "▾"
			if node.Collapsed {
				arrow = "▸"
			}
			if node.IsActive {
				icon = "📁" + arrow + " "
			} else {
				icon = "📂" + arrow + " "
			}
		case NodeTypeMain:
			if node.IsActive {
				icon = "💬 "
			} else {
				icon = "💤 "
			}
		case NodeTypeChild:
			if node.IsActive {
				icon = "🌱 "
			} else {
				icon = "💤 "
			}
		}

		name := node.Name
		// Collapsed sessions advertise how many forks are hidden underneath.
		if node.Type == NodeTypeSession && node.Collapsed {
			forks := 0
			for _, c := range node.Children {
				if c.Type == NodeTypeChild {
					forks++
				}
			}
			if forks > 0 {
				name = fmt.Sprintf("%s (+%d)", name, forks)
			}
		}
		if !node.IsActive && node.Type != NodeTypeSession {
			name = mutedStyle.Render(name)
		}

		line := indent + branch + icon + name

		// Context-usage suffix for Main/Child nodes, right-aligned when it fits.
		if suffix := contextSuffix(node); suffix != "" && t.width > 0 {
			innerWidth := t.width - 4
			if innerWidth < 1 {
				innerWidth = 1
			}
			gap := innerWidth - lipglossWidth(line) - lipglossWidth(suffix)
			if gap >= 1 {
				line += strings.Repeat(" ", gap) + mutedStyle.Render(suffix)
			} else {
				line += " " + mutedStyle.Render(suffix)
			}
		}

		switch {
		case i == t.cursor:
			line = treeSelectedStyle.Render(line)
		case !node.Enabled,
			!node.IsActive && node.Type != NodeTypeSession:
			line = mutedStyle.Render(line)
		default:
			line = treeNormalStyle.Render(line)
		}

		// Pad/truncate to the pane's content width. treeBorderStyle spends
		// 2 cols on borders and 2 on padding, so the content area is width-4;
		// overshooting makes the terminal wrap and doubles the tree's height.
		if t.width > 0 {
			innerWidth := t.width - 4
			if innerWidth < 1 {
				innerWidth = 1
			}
			lineLen := lipglossWidth(line)
			if lineLen < innerWidth {
				line += strings.Repeat(" ", innerWidth-lineLen)
			} else if lineLen > innerWidth {
				line = ansi.Truncate(line, innerWidth, "…")
			}
		}

		b.WriteString(line)
		if i < len(t.nodes)-1 {
			b.WriteString("\n")
		}
	}

	// Never emit more rows than the assigned inner height.
	innerHeight := t.height - 2
	if innerHeight < 1 {
		innerHeight = 1
	}
	allLines := strings.Split(b.String(), "\n")
	if len(allLines) > innerHeight {
		allLines = allLines[len(allLines)-innerHeight:]
	}
	for len(allLines) < innerHeight {
		allLines = append(allLines, "")
	}

	return strings.Join(allLines, "\n")
}

func (t *TreeView) getDepth(node *TreeNode) int {
	depth := 0
	for current := node; current.Parent != nil; current = current.Parent {
		depth++
	}
	return depth
}

func (t *TreeView) isLastChild(node *TreeNode) bool {
	if node.Parent == nil {
		return true
	}
	children := node.Parent.Children
	return len(children) > 0 && children[len(children)-1] == node
}

// contextSuffix returns "14%" for Main/Child nodes once usage has been seen:
// the share of the model's context window occupied by the last prompt.
func contextSuffix(node *TreeNode) string {
	if node.Type != NodeTypeMain && node.Type != NodeTypeChild {
		return ""
	}
	if node.ContextTokens <= 0 || node.ContextWindow <= 0 {
		return ""
	}
	return fmt.Sprintf("%d%%", node.ContextTokens*100/node.ContextWindow)
}

// lipglossWidth measures visible width, accounting for ANSI escapes and
// double-width runes (the emoji icons are 2 columns each).
func lipglossWidth(s string) int {
	return ansi.StringWidth(s)
}
