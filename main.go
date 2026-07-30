// pi-esp streams a pi coding-agent session's hidden output (thinking, tool
// calls, `!` commands, forked sessions) to a separate terminal in real time.
//
// Usage:
//
//	pi-esp              # Watch all active sessions
//	pi-esp -n           # Skip history, live only
//	pi-esp -s <ID>      # Watch a specific session
//	pi-esp -a           # List active sessions
//	pi-esp -l           # List recent sessions
//
// See https://github.com/phiat/pi-esp for full documentation.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/phiat/pi-esp/internal/tui"
	"github.com/phiat/pi-esp/internal/watcher"
)

var version = "0.1.0"

func main() {
	sessionID := flag.String("s", "", "Watch a specific session by ID (partial UUID ok)")
	listSessions := flag.Bool("l", false, "List recent sessions")
	listActive := flag.Bool("a", false, "List active sessions (modified in last 5 min)")
	skipHistory := flag.Bool("n", false, "Start from newest (skip history, live only)")
	pollMs := flag.Int("p", 500, "Poll interval in milliseconds (min 100)")
	activeWindowStr := flag.String("w", "5m", "Active window duration (e.g. 30s, 2m, 5m)")
	maxSessions := flag.Int("m", 0, "Max sessions to show in tree (0=unlimited)")
	collapseAfterStr := flag.String("c", "0", "Auto-collapse sessions inactive ≥ this duration (0=disabled, e.g. 2m)")
	sessionsDir := flag.String("S", "", "Session directory (default <pi config dir>/sessions)")
	debugAll := flag.Bool("D", false, "Debug: surface every entry type the parser would otherwise drop")
	showVersion := flag.Bool("v", false, "Show version")
	showHelp := flag.Bool("h", false, "Show help")

	flag.Parse()

	if *showHelp {
		printHelp()
		return
	}
	if *showVersion {
		fmt.Printf("pi-esp v%s\n", version)
		return
	}

	activeWindow, err := time.ParseDuration(*activeWindowStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid active window duration %q: %v\n", *activeWindowStr, err)
		os.Exit(1)
	}

	var collapseAfter time.Duration
	if *collapseAfterStr != "0" && *collapseAfterStr != "" {
		collapseAfter, err = time.ParseDuration(*collapseAfterStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Invalid collapse duration %q: %v\n", *collapseAfterStr, err)
			os.Exit(1)
		}
	}

	if *listActive {
		listSessionsCmd(*sessionsDir, 0, activeWindow)
		return
	}
	if *listSessions {
		listSessionsCmd(*sessionsDir, 10, 0)
		return
	}

	pollInterval := time.Duration(*pollMs) * time.Millisecond
	if pollInterval < 100*time.Millisecond {
		pollInterval = 100 * time.Millisecond
	}

	model := tui.NewModel(tui.Config{
		SessionID:     *sessionID,
		SkipHistory:   *skipHistory,
		PollInterval:  pollInterval,
		ActiveWindow:  activeWindow,
		MaxSessions:   *maxSessions,
		CollapseAfter: collapseAfter,
		SessionsDir:   *sessionsDir,
		DebugAll:      *debugAll,
	})

	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// listSessionsCmd prints the -l / -a listings. A non-zero activeWithin filters
// to recently modified sessions; a non-zero limit caps the count.
func listSessionsCmd(sessionsDir string, limit int, activeWithin time.Duration) {
	var (
		sessions []watcher.SessionInfo
		err      error
	)
	if activeWithin > 0 {
		sessions, err = watcher.ListActiveSessions(sessionsDir, activeWithin)
	} else {
		sessions, err = watcher.ListSessions(sessionsDir, limit)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if len(sessions) == 0 {
		if activeWithin > 0 {
			fmt.Printf("No active sessions (none modified in last %s)\n", activeWithin)
		} else {
			fmt.Printf("No sessions found in %s\n", watcher.SessionsDir(sessionsDir))
		}
		return
	}

	if activeWithin > 0 {
		fmt.Println("Active sessions:")
	} else {
		fmt.Println("Recent sessions:")
	}
	for _, s := range sessions {
		status := "  "
		if s.IsActive {
			status = "● "
		}
		label := s.ProjectPath
		if s.Name != "" {
			label = fmt.Sprintf("%s  (%s)", s.Name, s.ProjectPath)
		}
		fmt.Printf("  %s%s  %s  %s\n",
			status,
			s.Modified.Format("15:04:05"),
			watcher.ShortID(s.ID),
			truncatePath(label, 60))
	}
}

func truncatePath(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return "..." + s[len(s)-max+3:]
}

func printHelp() {
	fmt.Printf(`pi-esp v%s

Stream a pi session's hidden output (thinking, tool calls, ! commands,
forked sessions) to a separate terminal.

USAGE:
    pi-esp [OPTIONS]

OPTIONS:
    -s <ID>     Watch a specific session by ID (partial UUID ok)
    -l          List recent sessions
    -a          List active sessions
    -n          Start from newest (skip history, live only)
    -p <ms>     Poll interval in ms, fallback mode only (default 500, min 100)
    -w <dur>    Active window duration (default 5m, e.g. 30s, 2m, 10m)
    -m <N>      Max sessions to show in tree (default 0=unlimited)
    -c <dur>    Auto-collapse sessions inactive ≥ dur (0=disabled, e.g. 2m, 30s)
    -S <dir>    Session directory (default <pi config dir>/sessions)
    -D          Debug: show every entry type the parser would otherwise drop
    -v          Show version
    -h          Show this help

ENVIRONMENT:
    PI_CODING_AGENT_DIR   Override pi's config dir (default: ~/.pi/agent)

KEYBINDINGS:
    t           Toggle thinking visibility
    i           Toggle tool input visibility
    o           Toggle tool output visibility
    x           Toggle assistant text visibility
    u           Toggle user prompt visibility
    b           Toggle ! command (bash execution) visibility
    a           Toggle auto-scroll
    h           Hide/show tree pane
    A           Toggle auto-discovery of new sessions
    d           Remove selected session (in tree)
    s           Solo selected session/transcript
    tab         Switch focus between tree and stream
    j/k         Navigate (tree) or scroll (stream)
    space       On session: collapse/expand (pins on manual expand)
                On transcript: toggle visibility
    g/G         Go to top/bottom of stream
    q           Quit

USAGE:
    # In one terminal, run pi as normal
    pi

    # In another terminal, run the watcher
    pi-esp

The watcher discovers every session active in the last 5 minutes.
`, version)
}
