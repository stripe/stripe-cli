// Package ui provides shared visual styles and components for the TUI.
package ui

import (
	"image/color"
	"os"

	"charm.land/lipgloss/v2"
)

// palette is a semantic color palette for one terminal background.
type palette struct {
	text     color.Color // body text on surface/overlay fills
	onAccent color.Color // text on accent/success fills
	subdued  color.Color
	primary  color.Color
	accent   color.Color // deeper primary, for solid fills
	surface  color.Color // nav bar background
	overlay  color.Color // elevated surface
	success  color.Color
	danger   color.Color
	// failure and onFailure are a softer red fill, and the text on it, for
	// error alerts.
	failure   color.Color
	onFailure color.Color

	dotBright color.Color
	dotMid    color.Color
	dotDim    color.Color
}

var darkPalette = palette{
	text:     lipgloss.Color("#eceef1"),
	onAccent: lipgloss.Color("#eceef1"),
	subdued:  lipgloss.Color("#a9b2c2"),
	primary:  lipgloss.Color("#9289fe"),
	accent:   lipgloss.Color("#533afd"),
	surface:  lipgloss.Color("#1A2C44"),
	overlay:  lipgloss.Color("#273951"),
	success:  lipgloss.Color("#2b8700"),
	danger:   lipgloss.Color("#FF0000"),

	failure:   lipgloss.Color("#ec7a8c"),
	onFailure: lipgloss.Color("#2e0610"),

	dotBright: lipgloss.Color("#3c147c"),
	dotMid:    lipgloss.Color("#5f4cfe"),
	dotDim:    lipgloss.Color("#b1a7fd"),
}

var lightPalette = palette{
	text:     lipgloss.Color("#1a2c44"),
	onAccent: lipgloss.Color("#ffffff"),
	subdued:  lipgloss.Color("#50617a"),
	primary:  lipgloss.Color("#533afd"),
	accent:   lipgloss.Color("#533afd"),
	surface:  lipgloss.Color("#e5edf5"),
	overlay:  lipgloss.Color("#d5dbe1"),
	success:  lipgloss.Color("#217005"),
	danger:   lipgloss.Color("#df1b41"),

	failure:   lipgloss.Color("#f5a3b1"),
	onFailure: lipgloss.Color("#6e0f24"),

	dotBright: lipgloss.Color("#3c147c"),
	dotMid:    lipgloss.Color("#5f4cfe"),
	dotDim:    lipgloss.Color("#b1a7fd"),
}

// Styles defines the shared visual styles for the TUI.
type Styles struct {
	// IsDark reports whether these styles target a dark terminal background.
	IsDark bool

	// Text hierarchy
	Title       lipgloss.Style
	Description lipgloss.Style
	Muted       lipgloss.Style
	Error       lipgloss.Style
	SuccessText lipgloss.Style

	// Spinner styles the progress spinner frame.
	Spinner lipgloss.Style

	// Status bar
	Bar        lipgloss.Style
	Brand      lipgloss.Style
	Success    lipgloss.Style
	Failure    lipgloss.Style
	Help       lipgloss.Style
	StatusHelp lipgloss.Style

	// Landing page
	LandingTitle     lipgloss.Style
	LandingSubtitle  lipgloss.Style
	LandingDotBright color.Color
	LandingDotMid    color.Color
	LandingDotDim    color.Color

	// Logo animation dot colors
	DotBright color.Color
	DotMid    color.Color
	DotDim    color.Color
}

// HasDarkBackground reports whether the terminal attached to stdin/stdout has
// a dark background. It queries the terminal, so call it once before starting
// a Bubble Tea program rather than while one owns the terminal. It returns
// true when the background can't be detected.
func HasDarkBackground() bool {
	return lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
}

// DefaultStyles returns the styles for a dark terminal background.
func DefaultStyles() Styles {
	return NewStyles(true)
}

// NewStyles returns the styles for a dark (isDark) or light terminal background.
func NewStyles(isDark bool) Styles {
	p := lightPalette
	if isDark {
		p = darkPalette
	}
	return Styles{
		IsDark: isDark,

		Title:       lipgloss.NewStyle().Bold(true).Foreground(p.primary),
		Description: lipgloss.NewStyle().Foreground(p.subdued),
		Muted:       lipgloss.NewStyle().Foreground(p.subdued),
		Error:       lipgloss.NewStyle().Foreground(p.danger),
		SuccessText: lipgloss.NewStyle().Foreground(p.success),

		Spinner: lipgloss.NewStyle().Foreground(p.primary),

		Bar:        lipgloss.NewStyle().Background(p.surface).Foreground(p.text),
		Brand:      lipgloss.NewStyle().Bold(true).Background(p.accent).Foreground(p.onAccent).Padding(0, 1),
		Success:    lipgloss.NewStyle().Background(p.success).Foreground(p.onAccent),
		Failure:    lipgloss.NewStyle().Background(p.failure).Foreground(p.onFailure),
		Help:       lipgloss.NewStyle().Background(p.overlay).Foreground(p.text).Padding(0, 1),
		StatusHelp: lipgloss.NewStyle().Background(p.overlay).Foreground(p.text).Padding(0, 1),

		LandingTitle:     lipgloss.NewStyle().Bold(true).Foreground(p.primary),
		LandingSubtitle:  lipgloss.NewStyle().Foreground(p.subdued),
		LandingDotBright: p.dotBright,
		LandingDotMid:    p.dotMid,
		LandingDotDim:    p.dotDim,

		DotBright: p.dotBright,
		DotMid:    p.dotMid,
		DotDim:    p.dotDim,
	}
}
