package tui

import "github.com/charmbracelet/lipgloss"

var (
	// Colors
	primaryColor   = lipgloss.Color("#7C3AED") // Purple
	secondaryColor = lipgloss.Color("#10B981") // Green
	warningColor   = lipgloss.Color("#F59E0B") // Yellow/Orange
	errorColor     = lipgloss.Color("#EF4444") // Red
	mutedColor     = lipgloss.Color("#6B7280") // Gray

	// Thinking style - purple
	thinkingIcon  = "🧠"
	thinkingStyle = lipgloss.NewStyle().
			Foreground(primaryColor).
			Bold(true)
	thinkingContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#A78BFA"))

	// Tool input style - yellow
	toolInputIcon  = "🔧"
	toolInputStyle = lipgloss.NewStyle().
			Foreground(warningColor).
			Bold(true)
	toolInputContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FCD34D"))

	// Tool output style - green
	toolOutputIcon  = "📤"
	toolOutputStyle = lipgloss.NewStyle().
			Foreground(secondaryColor).
			Bold(true)
	toolOutputContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#6EE7B7"))

	// Failed tool result - red header, so errors stand out from output
	toolErrorStyle = lipgloss.NewStyle().
			Foreground(errorColor).
			Bold(true)

	// Assistant text style
	textIcon  = "💬"
	textStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F9FAFB"))

	// User prompt style - blue (what the user typed at the pi prompt)
	userIcon  = "🙋"
	userStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8")).
			Bold(true)
	userContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#7DD3FC"))

	// Bash execution style - cyan (pi's `!` commands, run outside the model)
	bashIcon  = "❯"
	bashStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#06B6D4")).
			Bold(true)
	bashContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#67E8F9"))

	// Extension message style - pink (custom entries from pi extensions)
	customIcon  = "🧩"
	customStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F472B6")).
			Bold(true)
	customContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FBCFE8"))

	// Debug style - dim grey, used for -D
	debugIcon  = "🔍"
	debugStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#9CA3AF")).
			Bold(true)
	debugContentStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#9CA3AF"))

	// Transcript-name styles
	mainAgentStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#60A5FA")).
			Bold(true)
	subAgentStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F472B6")).
			Bold(true)

	// Tree styles
	treeSelectedStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("#374151")).
				Foreground(lipgloss.Color("#F9FAFB")).
				Bold(true)
	treeNormalStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#D1D5DB"))

	// Border styles
	treeBorderStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(mutedColor).
			Padding(0, 1)

	streamBorderStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(mutedColor).
				Padding(0, 1)

	// Header/toggle bar
	headerBgColor = lipgloss.Color("#374151")
	headerFgColor = lipgloss.Color("#F9FAFB")

	headerStyle = lipgloss.NewStyle().
			Background(headerBgColor).
			Foreground(headerFgColor).
			Padding(0, 1)

	// Help bar at bottom
	helpStyle = lipgloss.NewStyle().
			Foreground(mutedColor)

	// Separator
	separatorStyle = lipgloss.NewStyle().
			Foreground(mutedColor)

	// Muted text (truncation notices, markers)
	mutedStyle = lipgloss.NewStyle().
			Foreground(mutedColor)

	// API error marker - red, so failed requests stand out
	apiErrorStyle = lipgloss.NewStyle().
			Foreground(errorColor)
)

// truncate shortens a string to max characters with an ellipsis.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}
