// Package parser turns lines of a pi session JSONL file into stream items.
//
// pi's session format (see the pi docs, session-format.md) is a tree of
// entries, one JSON object per line, each with an `id`/`parentId` pair. The
// entry types we care about:
//
//	session                 header: version, cwd, optional parentSession
//	message                 an AgentMessage (user / assistant / toolResult /
//	                        bashExecution / custom / branchSummary /
//	                        compactionSummary)
//	model_change            provider + modelId switched mid-session
//	thinking_level_change   reasoning level switched
//	compaction              context compacted, with tokensBefore
//	branch_summary          /tree switched away from a branch
//	label                   user bookmark on an entry
//	session_info            session display name
//	custom                  extension state (not in LLM context)
//	custom_message          extension-injected message (in LLM context)
package parser

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// StreamItemType represents the type of content in a stream
type StreamItemType string

const (
	TypeThinking      StreamItemType = "thinking"
	TypeToolInput     StreamItemType = "tool_input"
	TypeToolOutput    StreamItemType = "tool_output"
	TypeText          StreamItemType = "text"
	TypeUserPrompt    StreamItemType = "user_prompt"    // what the user typed (message.role=user)
	TypeBashExec      StreamItemType = "bash_exec"      // `!` command run from the pi prompt
	TypeCompactMarker StreamItemType = "compact_marker" // compaction entry
	TypeBranchMarker  StreamItemType = "branch_marker"  // branch_summary entry
	TypeSessionTitle  StreamItemType = "session_title"  // session_info name → tree label
	TypeSessionEvent  StreamItemType = "session_event"  // model/thinking/label/extension events
	TypeAPIError      StreamItemType = "api_error"      // assistant stopReason=error
	TypeCustom        StreamItemType = "custom"         // extension message with display=true
	TypeDebug         StreamItemType = "debug"          // raw entry type (only with DebugAll)

	// debugPreviewLen caps the raw-line preview shown in TypeDebug items.
	debugPreviewLen = 240
	// contentSnippetLen caps inline snippets in single-line markers.
	contentSnippetLen = 120
)

// StreamItem represents a single item in the output stream.
type StreamItem struct {
	Type       StreamItemType
	SessionID  string // which session this belongs to
	AgentID    string // empty for the session's own transcript; child-session ID for nested sessions
	AgentName  string // human-readable label ("Main", fork name, ...)
	EntryID    string // pi entry id — unique within a session, used for dedupe
	Timestamp  time.Time
	Content    string
	ToolName   string // for tool_input/tool_output
	ToolID     string // toolCallId, correlates input with output
	DurationMs int64  // tool wall time, derived from call→result timestamps
	IsError    bool   // toolResult.isError / bash non-zero exit

	// Usage, attached to the first item of an assistant message.
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	CostUSD          float64

	Model    string // e.g. "claude-opus-4-5", "kimi-k3"
	Provider string // e.g. "anthropic", "opencode"
}

// ContextTokens is the prompt size this message occupied: fresh input plus
// whatever was served from / written to the prompt cache. Output tokens don't
// fill the context window, so they're excluded.
func (s StreamItem) ContextTokens() int64 {
	return s.InputTokens + s.CacheReadTokens + s.CacheWriteTokens
}

// RawEntry is one line of a pi session file. Fields from different entry types
// share the struct — pi never reuses a name with a conflicting shape except
// `content`, which is kept as RawMessage.
type RawEntry struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	ParentID  string `json:"parentId,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`

	// session header
	Version       int    `json:"version,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	ParentSession string `json:"parentSession,omitempty"`

	// message
	Message json.RawMessage `json:"message,omitempty"`

	// model_change
	Provider string `json:"provider,omitempty"`
	ModelID  string `json:"modelId,omitempty"`

	// thinking_level_change
	ThinkingLevel string `json:"thinkingLevel,omitempty"`

	// compaction / branch_summary
	Summary      string `json:"summary,omitempty"`
	TokensBefore int64  `json:"tokensBefore,omitempty"`
	FromID       string `json:"fromId,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`

	// label
	TargetID string `json:"targetId,omitempty"`
	Label    string `json:"label,omitempty"`

	// session_info
	Name string `json:"name,omitempty"`

	// custom / custom_message
	CustomType string          `json:"customType,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	Display    bool            `json:"display,omitempty"`
}

// Message is pi's AgentMessage. Role selects which fields are populated.
type Message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content,omitempty"`

	// assistant
	API          string `json:"api,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`
	StopReason   string `json:"stopReason,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`

	// toolResult
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`
	IsError    bool   `json:"isError,omitempty"`

	// bashExecution
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	ExitCode  *int   `json:"exitCode,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`

	// custom
	CustomType string `json:"customType,omitempty"`
	Display    bool   `json:"display,omitempty"`

	// branchSummary / compactionSummary
	Summary      string `json:"summary,omitempty"`
	TokensBefore int64  `json:"tokensBefore,omitempty"`
}

// Usage is pi's token accounting. Unlike Claude Code, pi also reports cost in
// USD, so the header can show spend directly.
type Usage struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CacheRead   int64 `json:"cacheRead"`
	CacheWrite  int64 `json:"cacheWrite"`
	Reasoning   int64 `json:"reasoning"`
	TotalTokens int64 `json:"totalTokens"`
	Cost        *Cost `json:"cost,omitempty"`
}

// Cost is the USD breakdown attached to Usage.
type Cost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}

// ContentBlock is one element of a message's content array.
type ContentBlock struct {
	Type string `json:"type"`
	// text
	Text string `json:"text,omitempty"`
	// thinking
	Thinking string `json:"thinking,omitempty"`
	// image
	MimeType string `json:"mimeType,omitempty"`
	// toolCall
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Header is the parsed first line of a session file.
type Header struct {
	Version       int
	SessionID     string
	Cwd           string
	ParentSession string
	Timestamp     time.Time
}

// Parser converts JSONL lines into stream items. It is stateful: tool call
// timestamps are remembered so tool results can report a duration, and the
// last-seen model is remembered so entries without model info can still be
// attributed. Create one Parser per session file — pi tool-call ids
// ("write_0", "bash_3") are provider-generated and collide across sessions.
type Parser struct {
	// DebugAll surfaces every entry type the parser would otherwise drop as a
	// TypeDebug item.
	DebugAll bool

	toolCallAt   map[string]time.Time
	toolCallName map[string]string
	model        string
	provider     string
}

// New creates a Parser with empty correlation state.
func New() *Parser {
	return &Parser{
		toolCallAt:   make(map[string]time.Time),
		toolCallName: make(map[string]string),
	}
}

// ParseHeader parses a session header line. Returns ok=false for any line that
// isn't a `type:"session"` header.
func ParseHeader(line string) (Header, bool) {
	var raw RawEntry
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return Header{}, false
	}
	if raw.Type != "session" {
		return Header{}, false
	}
	h := Header{
		Version:       raw.Version,
		SessionID:     raw.ID,
		Cwd:           raw.Cwd,
		ParentSession: raw.ParentSession,
	}
	if t, err := time.Parse(time.RFC3339, raw.Timestamp); err == nil {
		h.Timestamp = t
	}
	return h, true
}

// ParseLine parses a single JSONL line into zero or more stream items.
// Malformed lines are skipped rather than surfaced as errors: a truncated
// write (or a base64 image that outgrew the scanner buffer) shouldn't kill
// the stream.
func (p *Parser) ParseLine(line string) []StreamItem {
	if strings.TrimSpace(line) == "" {
		return nil
	}

	var raw RawEntry
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil
	}

	timestamp, err := time.Parse(time.RFC3339, raw.Timestamp)
	if err != nil {
		timestamp = time.Now()
	}

	var items []StreamItem

	switch raw.Type {
	case "session":
		// Header — carries no stream content. The watcher reads cwd and
		// parentSession from it directly.
		return nil

	case "message":
		items = p.parseMessage(raw, timestamp)

	case "model_change":
		p.model = raw.ModelID
		p.provider = raw.Provider
		detail := raw.ModelID
		if raw.Provider != "" {
			detail = raw.Provider + "/" + raw.ModelID
		}
		items = sessionEvent(raw, timestamp, "model", detail)

	case "thinking_level_change":
		items = sessionEvent(raw, timestamp, "thinking", raw.ThinkingLevel)

	case "compaction":
		items = []StreamItem{{
			Type:      TypeCompactMarker,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   formatCompaction(raw),
		}}

	case "branch_summary":
		detail := "branch left"
		if raw.FromID != "" {
			detail = fmt.Sprintf("branch left from %s", raw.FromID)
		}
		items = []StreamItem{{
			Type:      TypeBranchMarker,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   detail,
		}}

	case "label":
		if raw.Label == "" {
			items = sessionEvent(raw, timestamp, "label cleared", raw.TargetID)
		} else {
			items = sessionEvent(raw, timestamp, "label", raw.Label)
		}

	case "session_info":
		if raw.Name != "" {
			items = []StreamItem{{
				Type:      TypeSessionTitle,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				Content:   raw.Name,
			}}
		}

	case "custom_message":
		if raw.Display {
			items = []StreamItem{{
				Type:      TypeCustom,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				ToolName:  raw.CustomType,
				Content:   contentText(raw.Content),
			}}
		} else {
			items = sessionEvent(raw, timestamp, "extension", raw.CustomType)
		}

	case "custom":
		// Extension state, never shown to the model. Surface only the type so
		// the stream shows that an extension did something.
		items = sessionEvent(raw, timestamp, "extension state", raw.CustomType)
	}

	if len(items) == 0 && p.DebugAll {
		items = []StreamItem{p.debugItem(raw, line, timestamp)}
	}

	// Every item inherits the entry id so the stream can dedupe on it.
	for i := range items {
		if items[i].EntryID == "" {
			items[i].EntryID = raw.ID
		}
	}

	return items
}

// parseMessage dispatches on message.role.
func (p *Parser) parseMessage(raw RawEntry, timestamp time.Time) []StreamItem {
	var msg Message
	if err := json.Unmarshal(raw.Message, &msg); err != nil {
		return nil
	}

	switch msg.Role {
	case "assistant":
		return p.parseAssistant(raw, msg, timestamp)
	case "toolResult":
		return p.parseToolResult(raw, msg, timestamp)
	case "user":
		text := contentText(msg.Content)
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []StreamItem{{
			Type:      TypeUserPrompt,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   text,
		}}
	case "bashExecution":
		return []StreamItem{parseBashExecution(raw, msg, timestamp)}
	case "custom":
		if msg.Display {
			return []StreamItem{{
				Type:      TypeCustom,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				ToolName:  msg.CustomType,
				Content:   contentText(msg.Content),
			}}
		}
		return sessionEvent(raw, timestamp, "extension", msg.CustomType)
	case "compactionSummary":
		return []StreamItem{{
			Type:      TypeCompactMarker,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   formatTokensBefore(msg.TokensBefore),
		}}
	case "branchSummary":
		return []StreamItem{{
			Type:      TypeBranchMarker,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   "branch left",
		}}
	}
	return nil
}

// parseAssistant turns thinking / text / toolCall blocks into items and
// attaches usage to the first one.
func (p *Parser) parseAssistant(raw RawEntry, msg Message, timestamp time.Time) []StreamItem {
	if msg.Model != "" {
		p.model = msg.Model
	}
	if msg.Provider != "" {
		p.provider = msg.Provider
	}

	var blocks []ContentBlock
	if err := json.Unmarshal(msg.Content, &blocks); err != nil {
		// Older/odd payloads may carry a bare string.
		if text := contentText(msg.Content); text != "" {
			blocks = []ContentBlock{{Type: "text", Text: text}}
		}
	}

	var items []StreamItem
	for _, block := range blocks {
		switch block.Type {
		case "thinking":
			if block.Thinking == "" {
				continue
			}
			items = append(items, StreamItem{
				Type:      TypeThinking,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				Content:   block.Thinking,
			})
		case "text":
			if block.Text == "" {
				continue
			}
			items = append(items, StreamItem{
				Type:      TypeText,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				Content:   block.Text,
			})
		case "toolCall":
			// Remember when the call was issued so the matching result can
			// report a duration; pi doesn't store one.
			if block.ID != "" {
				p.toolCallAt[block.ID] = timestamp
				p.toolCallName[block.ID] = block.Name
			}
			items = append(items, StreamItem{
				Type:      TypeToolInput,
				EntryID:   raw.ID,
				Timestamp: timestamp,
				Content:   formatToolArguments(block.Name, block.Arguments),
				ToolName:  block.Name,
				ToolID:    block.ID,
			})
		}
	}

	if len(items) > 0 {
		if msg.Usage != nil {
			items[0].InputTokens = msg.Usage.Input
			items[0].OutputTokens = msg.Usage.Output
			items[0].CacheReadTokens = msg.Usage.CacheRead
			items[0].CacheWriteTokens = msg.Usage.CacheWrite
			items[0].ReasoningTokens = msg.Usage.Reasoning
			if msg.Usage.Cost != nil {
				items[0].CostUSD = msg.Usage.Cost.Total
			}
		}
		items[0].Model = msg.Model
		items[0].Provider = msg.Provider
	}

	// A failed request has no content blocks, only stopReason + errorMessage.
	switch msg.StopReason {
	case "error":
		detail := msg.ErrorMessage
		if detail == "" {
			detail = "request failed"
		}
		items = append(items, StreamItem{
			Type:      TypeAPIError,
			EntryID:   raw.ID,
			Timestamp: timestamp,
			Content:   detail,
			Model:     msg.Model,
			Provider:  msg.Provider,
		})
	case "aborted":
		items = append(items, sessionEvent(raw, timestamp, "aborted", "")...)
	case "length":
		items = append(items, sessionEvent(raw, timestamp, "hit output limit", "")...)
	}

	return items
}

// parseToolResult builds a tool-output item, deriving wall time from the
// remembered toolCall timestamp.
func (p *Parser) parseToolResult(raw RawEntry, msg Message, timestamp time.Time) []StreamItem {
	toolName := msg.ToolName
	if toolName == "" {
		toolName = p.toolCallName[msg.ToolCallID]
	}

	var durationMs int64
	if started, ok := p.toolCallAt[msg.ToolCallID]; ok {
		if d := timestamp.Sub(started); d > 0 {
			durationMs = d.Milliseconds()
		}
		delete(p.toolCallAt, msg.ToolCallID)
	}

	return []StreamItem{{
		Type:       TypeToolOutput,
		EntryID:    raw.ID,
		Timestamp:  timestamp,
		Content:    contentText(msg.Content),
		ToolName:   toolName,
		ToolID:     msg.ToolCallID,
		DurationMs: durationMs,
		IsError:    msg.IsError,
	}}
}

// parseBashExecution renders a `!` command run from the pi prompt. Claude Code
// has no equivalent — these never reach the model unless the user wants them
// to, but they're part of what happened in the session.
func parseBashExecution(raw RawEntry, msg Message, timestamp time.Time) StreamItem {
	label := msg.Command
	var suffix []string
	if msg.ExitCode != nil && *msg.ExitCode != 0 {
		suffix = append(suffix, fmt.Sprintf("exit %d", *msg.ExitCode))
	}
	if msg.Cancelled {
		suffix = append(suffix, "cancelled")
	}
	if msg.Truncated {
		suffix = append(suffix, "truncated")
	}
	if len(suffix) > 0 {
		label = fmt.Sprintf("%s  (%s)", label, strings.Join(suffix, ", "))
	}

	return StreamItem{
		Type:      TypeBashExec,
		EntryID:   raw.ID,
		Timestamp: timestamp,
		ToolName:  label,
		Content:   msg.Output,
		IsError:   msg.Cancelled || (msg.ExitCode != nil && *msg.ExitCode != 0),
	}
}

// sessionEvent builds a one-line TypeSessionEvent marker. The label goes in
// ToolName so the renderer can show "<label>: <detail>" or bare "<label>".
func sessionEvent(raw RawEntry, timestamp time.Time, label, detail string) []StreamItem {
	return []StreamItem{{
		Type:      TypeSessionEvent,
		EntryID:   raw.ID,
		Timestamp: timestamp,
		ToolName:  label,
		Content:   detail,
	}}
}

// debugItem builds a TypeDebug item describing a dropped line.
func (p *Parser) debugItem(raw RawEntry, line string, timestamp time.Time) StreamItem {
	label := raw.Type
	if raw.Type == "message" {
		var msg struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(raw.Message, &msg) == nil && msg.Role != "" {
			label = "message:" + msg.Role
		}
	}
	preview := line
	if len(preview) > debugPreviewLen {
		preview = preview[:debugPreviewLen] + "…"
	}
	return StreamItem{
		Type:      TypeDebug,
		EntryID:   raw.ID,
		Timestamp: timestamp,
		ToolName:  label,
		Content:   preview,
	}
}

// formatCompaction renders "179k pre-tokens" (plus the summary's first line
// when short enough) for a compaction entry.
func formatCompaction(raw RawEntry) string {
	parts := []string{}
	if s := formatTokensBefore(raw.TokensBefore); s != "" {
		parts = append(parts, s)
	}
	if raw.Summary != "" {
		parts = append(parts, Snippet(raw.Summary, contentSnippetLen))
	}
	return strings.Join(parts, ", ")
}

func formatTokensBefore(n int64) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%s pre-tokens", FormatTokenCount(n))
}

// FormatTokenCount renders a token count as 1.2k / 179k / 2.3M.
func FormatTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dk", n/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// Snippet collapses whitespace and truncates to max runes.
func Snippet(s string, max int) string {
	flat := strings.Join(strings.Fields(s), " ")
	runes := []rune(flat)
	if len(runes) <= max {
		return flat
	}
	return string(runes[:max]) + "…"
}

// contentText flattens a message content field, which pi allows to be either a
// bare string or an array of typed blocks.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}

	var blocks []ContentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return string(raw)
	}

	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		case "thinking":
			if b.Thinking != "" {
				parts = append(parts, b.Thinking)
			}
		case "image":
			mime := b.MimeType
			if mime == "" {
				mime = "image"
			}
			parts = append(parts, fmt.Sprintf("[%s]", mime))
		case "toolCall":
			parts = append(parts, fmt.Sprintf("%s(%s)", b.Name, string(b.Arguments)))
		}
	}
	return strings.Join(parts, "\n")
}

// toolArgs covers the argument names used by pi's built-in tools (bash, read,
// write, edit, find, grep, ls) plus common extension-tool spellings.
type toolArgs struct {
	Command    string          `json:"command,omitempty"`
	Timeout    int64           `json:"timeout,omitempty"`
	Path       string          `json:"path,omitempty"`
	Content    string          `json:"content,omitempty"`
	Edits      json.RawMessage `json:"edits,omitempty"`
	Pattern    string          `json:"pattern,omitempty"`
	Glob       string          `json:"glob,omitempty"`
	Offset     int64           `json:"offset,omitempty"`
	Limit      int64           `json:"limit,omitempty"`
	Context    int64           `json:"context,omitempty"`
	IgnoreCase bool            `json:"ignoreCase,omitempty"`
	Literal    bool            `json:"literal,omitempty"`
	Prompt     string          `json:"prompt,omitempty"`
	Query      string          `json:"query,omitempty"`
	URL        string          `json:"url,omitempty"`
}

// formatToolArguments renders a tool call's arguments as a compact one-liner
// for the built-in tools, falling back to raw JSON for extension tools.
func formatToolArguments(name string, argsRaw json.RawMessage) string {
	if len(argsRaw) == 0 {
		return ""
	}

	var a toolArgs
	if err := json.Unmarshal(argsRaw, &a); err != nil {
		return string(argsRaw)
	}

	switch name {
	case "bash":
		if a.Timeout > 0 {
			return fmt.Sprintf("%s\n  # timeout %ds", a.Command, a.Timeout)
		}
		return a.Command
	case "read":
		if a.Offset > 0 || a.Limit > 0 {
			return fmt.Sprintf("%s (offset %d, limit %d)", a.Path, a.Offset, a.Limit)
		}
		return a.Path
	case "write":
		return fmt.Sprintf("%s (%d bytes)", a.Path, len(a.Content))
	case "edit":
		if n := countEdits(a.Edits); n > 0 {
			return fmt.Sprintf("%s (%d edit%s)", a.Path, n, plural(n))
		}
		return a.Path
	case "ls":
		if a.Path == "" {
			return "."
		}
		return a.Path
	case "find":
		if a.Path != "" {
			return fmt.Sprintf("%s in %s", a.Pattern, a.Path)
		}
		return a.Pattern
	case "grep":
		out := fmt.Sprintf("/%s/", a.Pattern)
		if a.Glob != "" {
			out += " " + a.Glob
		}
		if a.Path != "" {
			out += " in " + a.Path
		}
		return out
	}

	// Extension tools: prefer a recognizable single field, else raw JSON.
	switch {
	case a.Prompt != "":
		return a.Prompt
	case a.Query != "":
		return a.Query
	case a.URL != "":
		return a.URL
	case a.Command != "":
		return a.Command
	case a.Path != "":
		return a.Path
	}
	return string(argsRaw)
}

// countEdits reports how many edit operations an `edit` call carries.
func countEdits(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var edits []json.RawMessage
	if err := json.Unmarshal(raw, &edits); err != nil {
		return 0
	}
	return len(edits)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
