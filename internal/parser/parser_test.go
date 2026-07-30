package parser

import (
	"strings"
	"testing"
)

func TestParseHeader(t *testing.T) {
	line := `{"type":"session","version":3,"id":"019fb04f-06bd-76c4-aed8-5b70f608e8d4","timestamp":"2026-07-29T23:56:36.925Z","cwd":"/home/phiat/lab/jul/sposa"}`

	h, ok := ParseHeader(line)
	if !ok {
		t.Fatal("expected header to parse")
	}
	if h.Version != 3 {
		t.Errorf("version = %d, want 3", h.Version)
	}
	if h.SessionID != "019fb04f-06bd-76c4-aed8-5b70f608e8d4" {
		t.Errorf("session id = %q", h.SessionID)
	}
	if h.Cwd != "/home/phiat/lab/jul/sposa" {
		t.Errorf("cwd = %q", h.Cwd)
	}
	if h.Timestamp.IsZero() {
		t.Error("timestamp not parsed")
	}
}

func TestParseHeaderWithParentSession(t *testing.T) {
	line := `{"type":"session","version":3,"id":"child","timestamp":"2026-07-29T23:56:36.925Z","cwd":"/tmp/x","parentSession":"/home/u/.pi/agent/sessions/--tmp-x--/a_parent.jsonl"}`

	h, ok := ParseHeader(line)
	if !ok {
		t.Fatal("expected header to parse")
	}
	if h.ParentSession != "/home/u/.pi/agent/sessions/--tmp-x--/a_parent.jsonl" {
		t.Errorf("parentSession = %q", h.ParentSession)
	}
}

func TestParseHeaderRejectsNonHeader(t *testing.T) {
	for _, line := range []string{
		`{"type":"message","id":"a1","message":{"role":"user","content":"hi"}}`,
		`not json`,
	} {
		if _, ok := ParseHeader(line); ok {
			t.Errorf("ParseHeader(%q) = ok, want not ok", line)
		}
	}
}

func TestParseHeaderLineEmitsNoItems(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"session","version":3,"id":"s","timestamp":"2026-07-29T23:56:36.925Z","cwd":"/tmp"}`)
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

func TestParseAssistantThinkingAndToolCall(t *testing.T) {
	line := `{"type":"message","id":"6ca6b5ab","parentId":"ce852d01","timestamp":"2026-07-30T00:00:28.314Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"pondering"},{"type":"toolCall","id":"write_0","name":"write","arguments":{"path":"/tmp/a.html","content":"abc"}}],"api":"openai-completions","provider":"opencode","model":"kimi-k3","usage":{"input":1542,"output":4335,"cacheRead":10,"cacheWrite":20,"reasoning":489,"totalTokens":5877,"cost":{"input":0.004626,"output":0.065025,"total":0.069651}},"stopReason":"toolUse"}}`

	p := New()
	items := p.ParseLine(line)
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(items), items)
	}

	if items[0].Type != TypeThinking {
		t.Errorf("items[0].Type = %s, want %s", items[0].Type, TypeThinking)
	}
	if items[0].Content != "pondering" {
		t.Errorf("thinking content = %q", items[0].Content)
	}
	if items[0].EntryID != "6ca6b5ab" {
		t.Errorf("entry id = %q", items[0].EntryID)
	}

	// Usage rides on the first item only.
	if items[0].InputTokens != 1542 || items[0].OutputTokens != 4335 {
		t.Errorf("tokens = %d/%d, want 1542/4335", items[0].InputTokens, items[0].OutputTokens)
	}
	if items[0].CacheReadTokens != 10 || items[0].CacheWriteTokens != 20 {
		t.Errorf("cache tokens = %d/%d, want 10/20", items[0].CacheReadTokens, items[0].CacheWriteTokens)
	}
	if items[0].ReasoningTokens != 489 {
		t.Errorf("reasoning = %d, want 489", items[0].ReasoningTokens)
	}
	if items[0].CostUSD != 0.069651 {
		t.Errorf("cost = %v, want 0.069651", items[0].CostUSD)
	}
	if items[0].Model != "kimi-k3" || items[0].Provider != "opencode" {
		t.Errorf("model/provider = %q/%q", items[0].Model, items[0].Provider)
	}
	if items[1].InputTokens != 0 {
		t.Error("usage should attach to the first item only")
	}

	if items[1].Type != TypeToolInput {
		t.Errorf("items[1].Type = %s, want %s", items[1].Type, TypeToolInput)
	}
	if items[1].ToolName != "write" || items[1].ToolID != "write_0" {
		t.Errorf("tool = %q/%q", items[1].ToolName, items[1].ToolID)
	}
	if !strings.Contains(items[1].Content, "/tmp/a.html") {
		t.Errorf("tool input content = %q", items[1].Content)
	}
}

func TestContextTokensExcludesOutput(t *testing.T) {
	item := StreamItem{InputTokens: 100, OutputTokens: 500, CacheReadTokens: 20, CacheWriteTokens: 5}
	if got := item.ContextTokens(); got != 125 {
		t.Errorf("ContextTokens() = %d, want 125", got)
	}
}

func TestParseToolResultDerivesDuration(t *testing.T) {
	p := New()
	call := `{"type":"message","id":"e1","timestamp":"2026-07-30T00:00:00.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"bash_0","name":"bash","arguments":{"command":"ls"}}],"stopReason":"toolUse"}}`
	result := `{"type":"message","id":"e2","timestamp":"2026-07-30T00:00:02.500Z","message":{"role":"toolResult","toolCallId":"bash_0","toolName":"bash","content":[{"type":"text","text":"a.txt"}],"isError":false}}`

	p.ParseLine(call)
	items := p.ParseLine(result)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].Type != TypeToolOutput {
		t.Errorf("type = %s, want %s", items[0].Type, TypeToolOutput)
	}
	if items[0].DurationMs != 2500 {
		t.Errorf("duration = %dms, want 2500", items[0].DurationMs)
	}
	if items[0].ToolName != "bash" {
		t.Errorf("tool name = %q", items[0].ToolName)
	}
	if items[0].Content != "a.txt" {
		t.Errorf("content = %q", items[0].Content)
	}
	if items[0].IsError {
		t.Error("IsError should be false")
	}
}

func TestParseToolResultWithoutMatchingCall(t *testing.T) {
	p := New()
	result := `{"type":"message","id":"e2","timestamp":"2026-07-30T00:00:02.500Z","message":{"role":"toolResult","toolCallId":"orphan_0","toolName":"read","content":"boom","isError":true}}`

	items := p.ParseLine(result)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].DurationMs != 0 {
		t.Errorf("duration = %d, want 0 for an orphan result", items[0].DurationMs)
	}
	if !items[0].IsError {
		t.Error("IsError should be true")
	}
	if items[0].Content != "boom" {
		t.Errorf("content = %q, want string content flattened", items[0].Content)
	}
}

func TestToolResultNameFallsBackToCall(t *testing.T) {
	p := New()
	p.ParseLine(`{"type":"message","id":"e1","timestamp":"2026-07-30T00:00:00.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"grep_1","name":"grep","arguments":{"pattern":"x"}}],"stopReason":"toolUse"}}`)
	items := p.ParseLine(`{"type":"message","id":"e2","timestamp":"2026-07-30T00:00:00.100Z","message":{"role":"toolResult","toolCallId":"grep_1","content":"none"}}`)

	if items[0].ToolName != "grep" {
		t.Errorf("tool name = %q, want grep from the remembered call", items[0].ToolName)
	}
}

func TestParseUserMessage(t *testing.T) {
	p := New()

	blocks := p.ParseLine(`{"type":"message","id":"u1","timestamp":"2026-07-29T23:59:25.839Z","message":{"role":"user","content":[{"type":"text","text":"make a grid"}]}}`)
	if len(blocks) != 1 || blocks[0].Type != TypeUserPrompt {
		t.Fatalf("block-content user message = %+v", blocks)
	}
	if blocks[0].Content != "make a grid" {
		t.Errorf("content = %q", blocks[0].Content)
	}

	bare := p.ParseLine(`{"type":"message","id":"u2","timestamp":"2026-07-29T23:59:25.839Z","message":{"role":"user","content":"hello"}}`)
	if len(bare) != 1 || bare[0].Content != "hello" {
		t.Fatalf("string-content user message = %+v", bare)
	}

	empty := p.ParseLine(`{"type":"message","id":"u3","timestamp":"2026-07-29T23:59:25.839Z","message":{"role":"user","content":"   "}}`)
	if len(empty) != 0 {
		t.Errorf("blank user message should be dropped, got %+v", empty)
	}
}

func TestParseUserMessageWithImage(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"u1","timestamp":"2026-07-29T23:59:25.839Z","message":{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}}`)
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	if !strings.Contains(items[0].Content, "[image/png]") {
		t.Errorf("content = %q, want an image placeholder", items[0].Content)
	}
}

func TestParseBashExecution(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"b1","timestamp":"2026-07-30T00:01:00.000Z","message":{"role":"bashExecution","command":"go test ./...","output":"FAIL","exitCode":1,"cancelled":false,"truncated":false}}`)

	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].Type != TypeBashExec {
		t.Errorf("type = %s, want %s", items[0].Type, TypeBashExec)
	}
	if !strings.Contains(items[0].ToolName, "go test ./...") {
		t.Errorf("label = %q", items[0].ToolName)
	}
	if !strings.Contains(items[0].ToolName, "exit 1") {
		t.Errorf("label = %q, want the non-zero exit surfaced", items[0].ToolName)
	}
	if !items[0].IsError {
		t.Error("non-zero exit should mark IsError")
	}
	if items[0].Content != "FAIL" {
		t.Errorf("content = %q", items[0].Content)
	}
}

func TestParseBashExecutionSuccessIsNotError(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"b1","timestamp":"2026-07-30T00:01:00.000Z","message":{"role":"bashExecution","command":"true","output":"","exitCode":0}}`)
	if items[0].IsError {
		t.Error("exit 0 should not mark IsError")
	}
	if items[0].ToolName != "true" {
		t.Errorf("label = %q, want the bare command", items[0].ToolName)
	}
}

func TestParseAssistantError(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"a1","timestamp":"2026-07-30T00:01:00.000Z","message":{"role":"assistant","content":[],"provider":"anthropic","model":"claude-opus-4-5","stopReason":"error","errorMessage":"529 Overloaded"}}`)

	if len(items) != 1 {
		t.Fatalf("got %d items, want 1: %+v", len(items), items)
	}
	if items[0].Type != TypeAPIError {
		t.Errorf("type = %s, want %s", items[0].Type, TypeAPIError)
	}
	if items[0].Content != "529 Overloaded" {
		t.Errorf("content = %q", items[0].Content)
	}
}

func TestParseAssistantAborted(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"a1","timestamp":"2026-07-30T00:01:00.000Z","message":{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"aborted"}}`)

	if len(items) != 2 {
		t.Fatalf("got %d items, want text + aborted marker: %+v", len(items), items)
	}
	if items[1].Type != TypeSessionEvent || items[1].ToolName != "aborted" {
		t.Errorf("items[1] = %+v, want an aborted session event", items[1])
	}
}

func TestParseSessionEntryTypes(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantType StreamItemType
		wantHas  string // substring expected in ToolName+Content
	}{
		{
			name:     "model_change",
			line:     `{"type":"model_change","id":"m1","timestamp":"2026-07-29T23:57:36.327Z","provider":"opencode","modelId":"kimi-k3"}`,
			wantType: TypeSessionEvent,
			wantHas:  "opencode/kimi-k3",
		},
		{
			name:     "thinking_level_change",
			line:     `{"type":"thinking_level_change","id":"t1","timestamp":"2026-07-29T23:57:36.327Z","thinkingLevel":"max"}`,
			wantType: TypeSessionEvent,
			wantHas:  "max",
		},
		{
			name:     "compaction",
			line:     `{"type":"compaction","id":"c1","timestamp":"2026-07-29T23:57:36.327Z","summary":"we did things","tokensBefore":50000}`,
			wantType: TypeCompactMarker,
			wantHas:  "50k pre-tokens",
		},
		{
			name:     "branch_summary",
			line:     `{"type":"branch_summary","id":"b1","timestamp":"2026-07-29T23:57:36.327Z","fromId":"f6g7h8i9","summary":"tried A"}`,
			wantType: TypeBranchMarker,
			wantHas:  "f6g7h8i9",
		},
		{
			name:     "label",
			line:     `{"type":"label","id":"l1","timestamp":"2026-07-29T23:57:36.327Z","targetId":"a1","label":"checkpoint-1"}`,
			wantType: TypeSessionEvent,
			wantHas:  "checkpoint-1",
		},
		{
			name:     "session_info",
			line:     `{"type":"session_info","id":"i1","timestamp":"2026-07-29T23:57:36.327Z","name":"Refactor auth"}`,
			wantType: TypeSessionTitle,
			wantHas:  "Refactor auth",
		},
		{
			name:     "custom_message displayed",
			line:     `{"type":"custom_message","id":"x1","timestamp":"2026-07-29T23:57:36.327Z","customType":"my-ext","content":"injected","display":true}`,
			wantType: TypeCustom,
			wantHas:  "injected",
		},
		{
			name:     "custom_message hidden",
			line:     `{"type":"custom_message","id":"x2","timestamp":"2026-07-29T23:57:36.327Z","customType":"my-ext","content":"injected","display":false}`,
			wantType: TypeSessionEvent,
			wantHas:  "my-ext",
		},
		{
			name:     "custom entry",
			line:     `{"type":"custom","id":"x3","timestamp":"2026-07-29T23:57:36.327Z","customType":"plan-mode","data":{"count":42}}`,
			wantType: TypeSessionEvent,
			wantHas:  "plan-mode",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := New()
			items := p.ParseLine(tc.line)
			if len(items) != 1 {
				t.Fatalf("got %d items, want 1: %+v", len(items), items)
			}
			if items[0].Type != tc.wantType {
				t.Errorf("type = %s, want %s", items[0].Type, tc.wantType)
			}
			combined := items[0].ToolName + " " + items[0].Content
			if !strings.Contains(combined, tc.wantHas) {
				t.Errorf("item text = %q, want it to contain %q", combined, tc.wantHas)
			}
		})
	}
}

func TestParseCompactionSummaryRole(t *testing.T) {
	p := New()
	items := p.ParseLine(`{"type":"message","id":"c9","timestamp":"2026-07-29T23:57:36.327Z","message":{"role":"compactionSummary","summary":"stuff","tokensBefore":120000}}`)
	if len(items) != 1 || items[0].Type != TypeCompactMarker {
		t.Fatalf("items = %+v", items)
	}
	if !strings.Contains(items[0].Content, "120k") {
		t.Errorf("content = %q", items[0].Content)
	}
}

func TestParseMalformedAndEmptyLines(t *testing.T) {
	p := New()
	for _, line := range []string{"", "   ", "{not json", `{"type":"message","id":"x","message":"nope"}`} {
		if items := p.ParseLine(line); len(items) != 0 {
			t.Errorf("ParseLine(%q) = %+v, want no items", line, items)
		}
	}
}

func TestUnknownEntryTypeIsDroppedUnlessDebug(t *testing.T) {
	line := `{"type":"future_entry","id":"z1","timestamp":"2026-07-29T23:57:36.327Z","whatever":true}`

	p := New()
	if items := p.ParseLine(line); len(items) != 0 {
		t.Errorf("unknown type should be dropped, got %+v", items)
	}

	d := New()
	d.DebugAll = true
	items := d.ParseLine(line)
	if len(items) != 1 || items[0].Type != TypeDebug {
		t.Fatalf("DebugAll items = %+v", items)
	}
	if items[0].ToolName != "future_entry" {
		t.Errorf("debug label = %q", items[0].ToolName)
	}
	if !strings.Contains(items[0].Content, "future_entry") {
		t.Errorf("debug preview = %q", items[0].Content)
	}
}

func TestDebugAllLabelsMessageRole(t *testing.T) {
	d := New()
	d.DebugAll = true
	// A role the parser has no case for.
	items := d.ParseLine(`{"type":"message","id":"m9","timestamp":"2026-07-29T23:57:36.327Z","message":{"role":"mysteryRole","content":"x"}}`)
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].ToolName != "message:mysteryRole" {
		t.Errorf("debug label = %q, want message:mysteryRole", items[0].ToolName)
	}
}

func TestFormatToolArguments(t *testing.T) {
	tests := []struct {
		tool string
		args string
		want string
	}{
		{"bash", `{"command":"ls -la"}`, "ls -la"},
		{"bash", `{"command":"sleep 5","timeout":30}`, "sleep 5\n  # timeout 30s"},
		{"read", `{"path":"/tmp/a.go"}`, "/tmp/a.go"},
		{"read", `{"path":"/tmp/a.go","offset":10,"limit":20}`, "/tmp/a.go (offset 10, limit 20)"},
		{"write", `{"path":"/tmp/a.go","content":"abcde"}`, "/tmp/a.go (5 bytes)"},
		{"edit", `{"path":"/tmp/a.go","edits":[{"oldText":"a","newText":"b"}]}`, "/tmp/a.go (1 edit)"},
		{"edit", `{"path":"/tmp/a.go","edits":[{"oldText":"a"},{"oldText":"b"}]}`, "/tmp/a.go (2 edits)"},
		{"edit", `{"path":"/tmp/a.go"}`, "/tmp/a.go"},
		{"ls", `{"path":"/tmp"}`, "/tmp"},
		{"ls", `{}`, "."},
		{"find", `{"pattern":"*.go","path":"internal"}`, "*.go in internal"},
		{"find", `{"pattern":"*.go"}`, "*.go"},
		{"grep", `{"pattern":"TODO","glob":"*.go","path":"internal"}`, "/TODO/ *.go in internal"},
		{"grep", `{"pattern":"TODO"}`, "/TODO/"},
		// Extension tools fall back to a recognizable field, else raw JSON.
		{"web_search", `{"query":"pi coding agent"}`, "pi coding agent"},
		{"subagent", `{"prompt":"review this"}`, "review this"},
		{"weird", `{"foo":1}`, `{"foo":1}`},
	}

	for _, tc := range tests {
		if got := formatToolArguments(tc.tool, []byte(tc.args)); got != tc.want {
			t.Errorf("formatToolArguments(%q, %s) = %q, want %q", tc.tool, tc.args, got, tc.want)
		}
	}
}

func TestFormatToolArgumentsHandlesBadJSON(t *testing.T) {
	if got := formatToolArguments("bash", []byte(`{"command":`)); got != `{"command":` {
		t.Errorf("got %q, want the raw payload back", got)
	}
	if got := formatToolArguments("bash", nil); got != "" {
		t.Errorf("got %q, want empty for absent arguments", got)
	}
}

func TestFormatTokenCount(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1k"},
		{179_000, "179k"},
		{2_300_000, "2.3M"},
	}
	for _, tc := range tests {
		if got := FormatTokenCount(tc.in); got != tc.want {
			t.Errorf("FormatTokenCount(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSnippet(t *testing.T) {
	if got := Snippet("a\n  b   c", 20); got != "a b c" {
		t.Errorf("Snippet collapsed = %q", got)
	}
	if got := Snippet("abcdefghij", 4); got != "abcd…" {
		t.Errorf("Snippet truncated = %q", got)
	}
}

func TestToolCallStateIsPerParser(t *testing.T) {
	// pi tool-call ids are provider-generated and repeat across sessions, which
	// is why each transcript gets its own Parser.
	a := New()
	b := New()
	a.ParseLine(`{"type":"message","id":"e1","timestamp":"2026-07-30T00:00:00.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"write_0","name":"write","arguments":{"path":"/a"}}],"stopReason":"toolUse"}}`)

	items := b.ParseLine(`{"type":"message","id":"e2","timestamp":"2026-07-30T00:00:05.000Z","message":{"role":"toolResult","toolCallId":"write_0","toolName":"write","content":"ok"}}`)
	if items[0].DurationMs != 0 {
		t.Errorf("duration = %d, want 0 — parser b never saw the call", items[0].DurationMs)
	}
}
