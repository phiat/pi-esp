# pi-esp

Stream a [pi](https://pi.dev) coding-agent session's hidden output (thinking, tool calls, `!` commands, forked sessions) to a separate terminal in real time.

This is a port of [claude-esp](https://github.com/phiat/claude-esp) to pi's session format. Same idea, same TUI, different harness.

## The Problem

pi's TUI is deliberately compact: thinking is folded, tool output is truncated, and long-running work scrolls past. `pi-esp` gives you a **second terminal** that shows everything as it lands on disk — across every active session at once — without touching your main pi session.

## Features

- **Multi-session support** — watch every active pi session simultaneously
- **Hierarchical tree view** — sessions with nested Main/fork nodes
- **Real-time streaming** — thinking, tool calls, tool results, and responses as they happen
- **Fork tracking** — sessions created via `/fork`, `/clone`, or a subagent extension nest under their parent (pi records `parentSession` in the session header)
- **`!` command visibility** — `bashExecution` entries (commands you run from the pi prompt) get their own stream type, with exit code and output
- **Session events inline** — model changes, thinking-level changes, compactions, branch summaries, labels, extension entries, and failed requests
- **Token *and cost* tracking** — pi reports per-message USD cost, so the header shows spend alongside in/out/cache tokens
- **Per-transcript context size** — each Main/fork row shows the last prompt as a percentage of the model's context window, resolved from pi's own catalog (`~/.pi/agent/models-store.json`), so mid-session model switches change the denominator correctly
- **Tool durations** — pi doesn't store them; pi-esp derives wall time by correlating each `toolCall` with its `toolResult`
- **Filtering** — toggle thinking / tools / output / text / prompts / bash per session or fork
- **Auto-scroll** — follow new output, or scroll freely through history

## Requirements

- Go 1.25 or later
- pi (any version writing session format v2/v3)

## Installation

```bash
# Install directly via go install
go install github.com/phiat/pi-esp@latest

# Or clone and build from source
git clone https://github.com/phiat/pi-esp.git
cd pi-esp
go build -o pi-esp .

# Optional: install to PATH
cp pi-esp ~/.local/bin/
```

## Usage

```bash
# In your main terminal: run pi as normal
pi

# In a second terminal/tmux pane: run the watcher
pi-esp
```

### Options

| Option     | Description                                            |
| ---------- | ------------------------------------------------------ |
| `-s <ID>`  | Watch a specific session (partial UUID ok)             |
| `-n`       | Start from newest (skip history, live only)            |
| `-l`       | List recent sessions                                    |
| `-a`       | List active sessions                                    |
| `-p <ms>`  | Poll interval in ms (fallback mode only, default 500)   |
| `-w <dur>` | Active window duration (default `5m`, e.g. `30s`, `2m`) |
| `-m <N>`   | Max sessions to show in tree (default 0 = unlimited)    |
| `-c <dur>` | Auto-collapse sessions inactive ≥ dur (default 0 = disabled, e.g. `2m`) |
| `-S <dir>` | Session directory (default `<pi config dir>/sessions`)  |
| `-D`       | Debug: surface every entry type the parser would otherwise drop |
| `-v`       | Show version                                            |
| `-h`       | Show help                                               |

### Environment Variables

| Variable               | Description                                             |
| ---------------------- | ------------------------------------------------------- |
| `PI_CODING_AGENT_DIR`  | Override pi's config directory (default `~/.pi/agent`)  |

### Examples

```bash
pi-esp              # Watch all active sessions
pi-esp -n           # Skip history, only show new output
pi-esp -a           # List active sessions
pi-esp -s 019fb04f  # Watch a specific session
pi-esp -c 2m        # Auto-collapse sessions idle for 2 minutes
pi-esp -D           # Show entry types the parser doesn't render yet
```

## Keybindings

| Key       | Action                                                              |
| --------- | ------------------------------------------------------------------- |
| `t`       | Toggle thinking visibility                                          |
| `i`       | Toggle tool input visibility                                        |
| `o`       | Toggle tool output visibility                                       |
| `x`       | Toggle assistant response visibility                                |
| `u`       | Toggle user prompt visibility                                       |
| `b`       | Toggle `!` command (bash execution) visibility                      |
| `a`       | Toggle auto-scroll                                                  |
| `h`       | Hide/show tree pane                                                 |
| `A`       | Toggle auto-discovery of new sessions                               |
| `tab`     | Switch focus between tree and stream                                |
| `j/k/↑/↓` | Navigate tree or scroll stream                                      |
| `space`   | On session: collapse/expand (pins on manual expand) · On transcript: toggle visibility |
| `s`       | Solo selected session/transcript (toggle)                           |
| `d`       | Remove selected session from the tree                               |
| `g/G`     | Go to top/bottom of stream                                          |
| `q`       | Quit                                                                |

## Auto-Collapse

Run with `-c 2m` to automatically collapse sessions idle for 2 minutes. Collapsed
sessions show `▸` instead of `▾` and display the count of hidden forks (e.g.
`📂▸ my-session (+2)`). Their children are filtered out of the stream too — the
point is to stop sleeping sessions from dominating the view.

Press `space` on a collapsed session to expand it manually. Manual expansion
**pins** the session: it won't auto-collapse again until it wakes up and goes
idle once more. Press `s` to solo a session; if it's collapsed, Solo
force-expands and pins it.

## How It Works

pi stores each session as an append-only JSONL file:

```
~/.pi/agent/sessions/--<cwd with / replaced by ->--/<timestamp>_<uuid>.jsonl
```

Unlike Claude Code there are no per-session subdirectories — no subagent files,
no background-task output. Structure comes from two other places:

- **The session header** (line 1) carries `cwd` and, for sessions created with
  `/fork`, `/clone`, or a subagent extension, `parentSession` — the parent's file
  path. pi-esp nests those under their parent in the tree and routes their items
  as a child transcript. A fork whose parent isn't being watched stays top-level.
- **The entry tree** (`id`/`parentId` on every entry) records branching. Branch
  switches surface as `── branch left from <id> ──` markers in the stream.

The watcher:

1. Discovers sessions modified in the last 5 minutes
2. Uses OS-native filesystem notifications ([fsnotify](https://github.com/fsnotify/fsnotify)) for real-time updates (inotify on Linux, kqueue/FSEvents on macOS)
3. Falls back to polling (`-p`) on filesystems without notification support (NFS, some cross-FS WSL2 setups)
4. Debounces rapid writes (50ms) to handle burst output
5. Tails each file from its last byte offset — and restarts from the top if the file shrinks, which happens when pi migrates an older session version on load
6. Parses entries into stream items, correlating `toolCall` → `toolResult` for durations
7. Renders them in a TUI with tree navigation and filtering

### Entry-type coverage

| pi entry                        | Rendered as                                     |
| ------------------------------- | ----------------------------------------------- |
| `message` / `assistant`         | 🧠 thinking, 💬 response, 🔧 tool call (+ usage & cost) |
| `message` / `toolResult`        | 📤 output, with derived duration and error marking |
| `message` / `user`              | 🙋 prompt                                        |
| `message` / `bashExecution`     | ❯ command, exit code, output                    |
| `message` / `custom`            | 🧩 extension message                             |
| `compaction`                    | `── compacted (179k pre-tokens) ──`             |
| `branch_summary`                | `── branch left from <id> ──`                   |
| `model_change`                  | `── model: opencode/kimi-k3 ──`                 |
| `thinking_level_change`         | `── thinking: max ──`                           |
| `label`                         | `── label: checkpoint-1 ──`                     |
| `session_info`                  | Relabels the session in the tree                |
| `custom` / `custom_message`     | Extension state event, or 🧩 message when `display` is set |
| assistant `stopReason: error`   | `── API error: 529 Overloaded ──`               |

Anything pi adds later is invisible by default; run with `-D` to see it as a
`🔍 Debug` item with the raw JSON preview.

## tmux Setup

```bash
# Create a new tmux session with two panes
tmux new-session -s pi \; \
  split-window -h \; \
  send-keys 'pi-esp' C-m \; \
  select-pane -L \; \
  send-keys 'pi' C-m
```

Or add to your `.tmux.conf`:

```
bind-key C-p new-window -n pi \; \
  send-keys 'pi' C-m \; \
  split-window -h \; \
  send-keys 'pi-esp' C-m \; \
  select-pane -L
```

## Project Structure

```
pi-esp/
├── main.go                 # CLI entry point
├── internal/
│   ├── parser/
│   │   └── parser.go       # pi JSONL entry → stream item
│   ├── models/
│   │   └── models.go       # context windows from pi's model catalog
│   ├── watcher/
│   │   └── watcher.go      # session discovery + file tailing
│   └── tui/
│       ├── model.go        # Bubbletea main model
│       ├── tree.go         # session/fork tree view
│       ├── stream.go       # stacked output stream
│       └── styles.go       # Lipgloss styling
```

## Development

Built with [Bubbletea](https://github.com/charmbracelet/bubbletea) and [Lipgloss](https://github.com/charmbracelet/lipgloss).

```bash
go test ./...
go build -o pi-esp .

# Build with version injection
go build -ldflags "-X main.version=0.1.0" -o pi-esp .
```

## Related

- [claude-esp](https://github.com/phiat/claude-esp) — the original, for Claude Code
- [claude-esp-rs](https://github.com/phiat/claude-esp-rs) — Rust port of claude-esp
- [pi-agent-dashboard](https://github.com/BlackBeltTechnology/pi-agent-dashboard) — real-time *web* dashboard for pi sessions
- [pi-session-analyzer](https://github.com/catlain/pi-session-analyzer) — historical session search/audit extension

## License

MIT
