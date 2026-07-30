package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/mattn/go-runewidth"
	"github.com/phiat/pi-esp/internal/parser"
)

const (
	// MaxStreamItems is the maximum number of items kept in the stream
	MaxStreamItems = 1000
	// MaxLinesPerItem is the maximum lines displayed per stream item
	MaxLinesPerItem = 50
	// MarkerSnippetLen caps inline detail on one-line markers
	MarkerSnippetLen = 80
)

// StreamView displays the stacked stream of items
type StreamView struct {
	viewport    viewport.Model
	items       []parser.StreamItem
	seenEntries map[string]bool // dedupe by session+entry+type
	width       int
	height      int
	autoScroll  bool
	maxLines    int

	// Filters
	showThinking   bool
	showToolInput  bool
	showToolOutput bool
	showText       bool
	showUser       bool
	showBash       bool

	// Session/transcript filter (from the tree)
	enabledFilters []EnabledFilter
}

// NewStreamView creates a new stream view
func NewStreamView() *StreamView {
	return &StreamView{
		viewport:       viewport.New(80, 20),
		items:          make([]parser.StreamItem, 0),
		seenEntries:    make(map[string]bool),
		autoScroll:     true,
		maxLines:       MaxLinesPerItem,
		showThinking:   true,
		showToolInput:  true,
		showToolOutput: true,
		showText:       true,
		showUser:       true,
		showBash:       true,
		enabledFilters: []EnabledFilter{},
	}
}

// SetSize updates dimensions.
//
// width is the OUTER width of the bordered pane: streamBorderStyle spends
// 2 cols on borders plus 2 on horizontal padding, and 2 rows on borders.
func (s *StreamView) SetSize(width, height int) {
	s.width = width
	s.height = height
	innerWidth := width - 4
	if innerWidth < 1 {
		innerWidth = 1
	}
	innerHeight := height - 2
	if innerHeight < 1 {
		innerHeight = 1
	}
	s.viewport.Width = innerWidth
	s.viewport.Height = innerHeight
	s.updateContent()
}

// AddItem appends an item, skipping ones already seen.
//
// Dedupe keys on the pi entry id rather than the tool-call id: pi tool-call ids
// are provider-generated ("write_0", "bash_3") and repeat across sessions and
// branches, whereas entry ids are unique within a session file. A single entry
// can yield several items (thinking + toolCall), so the type and the item's
// position within the entry are part of the key.
func (s *StreamView) AddItem(item parser.StreamItem) {
	if item.EntryID != "" {
		key := s.dedupeKey(item)
		if s.seenEntries[key] {
			return
		}
		s.seenEntries[key] = true
	}

	s.items = append(s.items, item)
	if len(s.items) > MaxStreamItems {
		s.items = s.items[len(s.items)-MaxStreamItems:]
		s.rebuildSeenEntries()
	}
	s.updateContent()
}

// dedupeKey builds the identity for an item: session, transcript, entry, type,
// and how many same-shaped items already arrived from that entry.
func (s *StreamView) dedupeKey(item parser.StreamItem) string {
	seq := 0
	for _, existing := range s.items {
		if existing.SessionID == item.SessionID && existing.AgentID == item.AgentID &&
			existing.EntryID == item.EntryID && existing.Type == item.Type &&
			existing.Content == item.Content && existing.ToolID == item.ToolID {
			// Identical content from the same entry — a genuine re-read.
			return itemKey(item, 0)
		}
		if existing.SessionID == item.SessionID && existing.AgentID == item.AgentID &&
			existing.EntryID == item.EntryID && existing.Type == item.Type {
			seq++
		}
	}
	return itemKey(item, seq)
}

func itemKey(item parser.StreamItem, seq int) string {
	return fmt.Sprintf("%s|%s|%s|%s|%d", item.SessionID, item.AgentID, item.EntryID, item.Type, seq)
}

// rebuildSeenEntries recreates the dedupe set from surviving items so it can't
// grow without bound in long sessions.
func (s *StreamView) rebuildSeenEntries() {
	s.seenEntries = make(map[string]bool, len(s.items))
	counts := make(map[string]int, len(s.items))
	for _, it := range s.items {
		if it.EntryID == "" {
			continue
		}
		base := fmt.Sprintf("%s|%s|%s|%s", it.SessionID, it.AgentID, it.EntryID, it.Type)
		s.seenEntries[fmt.Sprintf("%s|%d", base, counts[base])] = true
		counts[base]++
	}
}

// SetEnabledFilters updates which transcripts are visible
func (s *StreamView) SetEnabledFilters(filters []EnabledFilter) {
	s.enabledFilters = filters
	s.updateContent()
}

// ToggleThinking toggles thinking visibility
func (s *StreamView) ToggleThinking() {
	s.showThinking = !s.showThinking
	s.updateContent()
}

// ToggleToolInput toggles tool input visibility
func (s *StreamView) ToggleToolInput() {
	s.showToolInput = !s.showToolInput
	s.updateContent()
}

// ToggleToolOutput toggles tool output visibility
func (s *StreamView) ToggleToolOutput() {
	s.showToolOutput = !s.showToolOutput
	s.updateContent()
}

// ToggleText toggles assistant response visibility
func (s *StreamView) ToggleText() {
	s.showText = !s.showText
	s.updateContent()
}

// ToggleUser toggles user prompt visibility
func (s *StreamView) ToggleUser() {
	s.showUser = !s.showUser
	s.updateContent()
}

// ToggleBash toggles `!` command visibility
func (s *StreamView) ToggleBash() {
	s.showBash = !s.showBash
	s.updateContent()
}

// ToggleAutoScroll toggles auto-scroll
func (s *StreamView) ToggleAutoScroll() {
	s.autoScroll = !s.autoScroll
}

// ScrollUp scrolls up and pins the viewport
func (s *StreamView) ScrollUp(lines int) {
	s.autoScroll = false
	s.viewport.ScrollUp(lines)
}

// ScrollDown scrolls down
func (s *StreamView) ScrollDown(lines int) {
	s.viewport.ScrollDown(lines)
}

// Filter-state accessors, used by the header bar.
func (s *StreamView) IsThinkingEnabled() bool   { return s.showThinking }
func (s *StreamView) IsToolInputEnabled() bool  { return s.showToolInput }
func (s *StreamView) IsToolOutputEnabled() bool { return s.showToolOutput }
func (s *StreamView) IsTextEnabled() bool       { return s.showText }
func (s *StreamView) IsUserEnabled() bool       { return s.showUser }
func (s *StreamView) IsBashEnabled() bool       { return s.showBash }
func (s *StreamView) IsAutoScrollEnabled() bool { return s.autoScroll }

func (s *StreamView) updateContent() {
	var b strings.Builder
	contentWidth := s.width - 4
	if contentWidth < 1 {
		contentWidth = 1
	}

	for _, item := range s.items {
		if !s.isItemEnabled(item) {
			continue
		}
		if !s.isTypeEnabled(item.Type) {
			continue
		}
		b.WriteString(s.renderItem(item, contentWidth))
		b.WriteString("\n")
	}

	s.viewport.SetContent(b.String())
	if s.autoScroll {
		s.viewport.GotoBottom()
	}
}

// isTypeEnabled applies the content-type toggles.
func (s *StreamView) isTypeEnabled(t parser.StreamItemType) bool {
	switch t {
	case parser.TypeThinking:
		return s.showThinking
	case parser.TypeToolInput:
		return s.showToolInput
	case parser.TypeToolOutput:
		return s.showToolOutput
	case parser.TypeText:
		return s.showText
	case parser.TypeUserPrompt:
		return s.showUser
	case parser.TypeBashExec:
		return s.showBash
	}
	return true
}

func (s *StreamView) isItemEnabled(item parser.StreamItem) bool {
	for _, f := range s.enabledFilters {
		if f.SessionID == item.SessionID && f.AgentID == item.AgentID {
			return true
		}
	}
	return false
}

func (s *StreamView) renderItem(item parser.StreamItem, width int) string {
	// Single-line markers stand alone: no transcript header, no trailing rule.
	switch item.Type {
	case parser.TypeCompactMarker:
		text := "── compacted ──"
		if item.Content != "" {
			text = fmt.Sprintf("── compacted (%s) ──", item.Content)
		}
		return mutedStyle.Render(text)
	case parser.TypeBranchMarker:
		return mutedStyle.Render(fmt.Sprintf("── %s ──", item.Content))
	case parser.TypeAPIError:
		text := "── API error ──"
		if item.Content != "" {
			text = fmt.Sprintf("── API error: %s ──", parser.Snippet(item.Content, MarkerSnippetLen))
		}
		return apiErrorStyle.Render(text)
	case parser.TypeSessionEvent:
		label := item.ToolName
		if label == "" {
			label = "event"
		}
		text := fmt.Sprintf("── %s ──", label)
		if item.Content != "" {
			text = fmt.Sprintf("── %s: %s ──", label, parser.Snippet(item.Content, MarkerSnippetLen))
		}
		return mutedStyle.Render(text)
	}

	var b strings.Builder

	agentStyle := mainAgentStyle
	if item.AgentID != "" {
		agentStyle = subAgentStyle
	}
	agentName := agentStyle.Render(item.AgentName)
	sep := separatorStyle.Render(" » ")

	switch item.Type {
	case parser.TypeThinking:
		header := thinkingStyle.Render(thinkingIcon + " Thinking")
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, header))
		b.WriteString(thinkingContentStyle.Render(s.truncateContent(item.Content, width)))

	case parser.TypeToolInput:
		header := toolInputStyle.Render(toolInputIcon + " " + item.ToolName)
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, header))
		b.WriteString(toolInputContentStyle.Render(s.truncateContent(item.Content, width)))

	case parser.TypeToolOutput:
		label := toolOutputIcon + " Output"
		if item.ToolName != "" {
			label = toolOutputIcon + " " + item.ToolName + " result"
		}
		if item.IsError {
			label += " ✗"
		}
		if item.DurationMs > 0 {
			label += " " + formatDuration(item.DurationMs)
		}
		style := toolOutputStyle
		if item.IsError {
			style = toolErrorStyle
		}
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, style.Render(label)))
		b.WriteString(toolOutputContentStyle.Render(s.truncateContent(item.Content, width)))

	case parser.TypeText:
		header := textStyle.Render(textIcon + " Response")
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, header))
		b.WriteString(s.truncateContent(item.Content, width))

	case parser.TypeUserPrompt:
		header := userStyle.Render(userIcon + " Prompt")
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, header))
		b.WriteString(userContentStyle.Render(s.truncateContent(item.Content, width)))

	case parser.TypeBashExec:
		label := bashIcon + " " + item.ToolName
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, bashStyle.Render(label)))
		if item.Content != "" {
			b.WriteString(bashContentStyle.Render(s.truncateContent(item.Content, width)))
		}

	case parser.TypeCustom:
		label := customIcon + " Extension"
		if item.ToolName != "" {
			label += " " + item.ToolName
		}
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, customStyle.Render(label)))
		if item.Content != "" {
			b.WriteString(customContentStyle.Render(s.truncateContent(item.Content, width)))
		}

	case parser.TypeDebug:
		label := debugIcon + " Debug"
		if item.ToolName != "" {
			label += " " + item.ToolName
		}
		b.WriteString(fmt.Sprintf("%s%s%s\n", agentName, sep, debugStyle.Render(label)))
		if item.Content != "" {
			b.WriteString(debugContentStyle.Render(s.truncateContent(item.Content, width)))
		}
	}

	sepWidth := min(width, 60)
	if sepWidth < 0 {
		sepWidth = 0
	}
	b.WriteString("\n" + separatorStyle.Render(strings.Repeat("─", sepWidth)))

	return b.String()
}

func (s *StreamView) truncateContent(content string, width int) string {
	lines := strings.Split(content, "\n")

	if len(lines) > s.maxLines {
		remaining := len(lines) - s.maxLines
		lines = lines[:s.maxLines]
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("... (%d more lines)", remaining)))
	}

	// Wrap on display width so CJK/emoji don't overflow the pane.
	var wrapped []string
	for _, line := range lines {
		if runewidth.StringWidth(line) <= width || width <= 0 {
			wrapped = append(wrapped, line)
			continue
		}
		for runewidth.StringWidth(line) > width {
			col := 0
			splitAt := 0
			for i, r := range line {
				cw := runewidth.RuneWidth(r)
				if col+cw > width {
					break
				}
				col += cw
				splitAt = i + len(string(r))
			}
			if splitAt == 0 {
				// A single rune wider than the pane — advance past it.
				_, size := utf8.DecodeRuneInString(line)
				splitAt = size
			}
			wrapped = append(wrapped, line[:splitAt])
			line = line[splitAt:]
		}
		if len(line) > 0 {
			wrapped = append(wrapped, line)
		}
	}

	return strings.Join(wrapped, "\n")
}

// formatDuration renders a tool's wall time.
func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("(%dms)", ms)
	}
	secs := float64(ms) / 1000.0
	if secs < 60 {
		return fmt.Sprintf("(%.1fs)", secs)
	}
	return fmt.Sprintf("(%.1fm)", secs/60.0)
}

// View renders the stream
func (s *StreamView) View() string {
	return s.viewport.View()
}
