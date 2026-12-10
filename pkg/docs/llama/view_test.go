package llama

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/docs/ui"
)

func namedGame(opts ...GameOption) *Game {
	g := NewGame(opts...)
	g.SetName("Dolly")
	return g
}

func TestModel_FeedAndPet(t *testing.T) {
	g := namedGame()
	m := New(g, ui.DefaultStyles())
	require.NotNil(t, m.Open())
	assert.True(t, g.Adopted())

	m, cmd := m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	assert.Equal(t, starterCount-1, g.Count("hay"))
	assert.Contains(t, alertText(cmd), "munches the hay")
	assert.NotContains(t, m.View(80, 40), "munches", "alerts go to the host, not the view")

	m, cmd = m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	assert.Equal(t, 1, g.Pets())
	assert.Equal(t, "You pet Dolly. Dolly hums contentedly.", alertText(cmd))
	assert.Len(t, m.hearts, 1)

	view := m.View(80, 40)
	assert.NotContains(t, view, ui.DefaultStyles().Title.Render("Dolly"), "no name heading; it lives in the host's status bar")
	assert.Contains(t, view, "Fullness")
}

func TestModel_CloseStopsTicks(t *testing.T) {
	m := New(namedGame(), ui.DefaultStyles())
	m.Open()
	gen := m.gen
	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.NotNil(t, cmd)
	assert.IsType(t, CloseMsg{}, cmd())
	_, next := m.Update(tickMsg{gen: gen})
	assert.Nil(t, next, "stale ticks are dropped")
}

func TestModel_FeedEmptyPantry(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	g := namedGame(WithClock(c.now))
	m := New(g, ui.DefaultStyles())
	m.Open()
	for range starterCount {
		m, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		c.advance(ActionCooldown)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	alert := findAlert(cmd)
	assert.Contains(t, alert.Text, "pantry is empty")
	assert.True(t, alert.Error)
}

func TestModel_CooldownsShowInHelpAndAlert(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	m := New(namedGame(WithClock(c.now)), ui.DefaultStyles())
	m.Open()
	m, _ = m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	c.advance(1500 * time.Millisecond)

	keys := m.Keys()
	assert.Equal(t, "pet (4s)", keys.Pet.Help().Desc)
	assert.Equal(t, "feed (4s)", keys.Feed.Help().Desc)

	m, cmd := m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	alert := findAlert(cmd)
	assert.Equal(t, "Dolly needs a moment. Try again in 4s.", alert.Text)
	assert.True(t, alert.Error)

	_, cmd = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	alert = findAlert(cmd)
	assert.Contains(t, alert.Text, "still chewing")
	assert.True(t, alert.Error)

	c.advance(ActionCooldown)
	assert.Equal(t, "pet", m.Keys().Pet.Help().Desc)
}

func TestModel_SpitIsAnError(t *testing.T) {
	m := New(namedGame(), ui.DefaultStyles())
	m.Open()
	var cmd tea.Cmd
	for range petSpitStreak + 1 {
		m, cmd = m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	}
	alert := findAlert(cmd)
	assert.Contains(t, alert.Text, "spits at you")
	assert.True(t, alert.Error)
	assert.Positive(t, m.spitAge)
}

func typeText(m Model, s string) Model {
	for _, r := range s {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func TestModel_AsksForNameOnFirstOpen(t *testing.T) {
	g := NewGame()
	m := New(g, ui.DefaultStyles())
	m.Open()
	require.True(t, m.Capturing())
	assert.Contains(t, m.View(80, 40), "name your llama")

	// Shortcut keys are typed into the name, not acted on.
	m = typeText(m, "Pepe fp")
	assert.Equal(t, starterCount, g.Count("hay"))
	assert.Zero(t, g.Pets())

	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.False(t, m.Capturing())
	assert.Equal(t, "Pepe fp", g.Name())
	assert.Empty(t, alertText(cmd), "the welcome shows in the view, not as an alert")

	// The welcome shows above the llama for a while, then goes away without
	// moving the llama.
	view := ansi.Strip(m.View(100, 40))
	welcomeAt := strings.Index(view, "Say hello to Pepe fp!")
	require.NotEqual(t, -1, welcomeAt)
	assert.Less(t, welcomeAt, strings.Index(view, art[0]))
	before := strings.Index(view, art[0])
	for range welcomeDuration {
		m, _ = m.Update(tickMsg{gen: m.gen})
	}
	view = ansi.Strip(m.View(100, 40))
	assert.NotContains(t, view, "Say hello")
	assert.Equal(t, before, strings.Index(view, art[0]), "llama stays put")

	// Reopening doesn't ask again.
	m.Open()
	assert.False(t, m.Capturing())
}

func TestModel_CancelFirstNamingKeepsDefault(t *testing.T) {
	g := NewGame()
	m := New(g, ui.DefaultStyles())
	m.Open()
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	assert.False(t, m.Capturing())
	assert.True(t, g.Named())
	assert.Equal(t, "Llama", g.Name())
}

func TestModel_Rename(t *testing.T) {
	g := namedGame()
	m := New(g, ui.DefaultStyles())
	m.Open()
	m, _ = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.True(t, m.Capturing())
	assert.Equal(t, "Dolly", m.input.Value(), "prefilled with the current name")

	m.input.SetValue("")
	m = typeText(m, "Kuzco")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.Equal(t, "Kuzco", g.Name())

	// Canceling a rename keeps the old name.
	m, _ = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = typeText(m, "zzz")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	assert.False(t, m.Capturing())
	assert.Equal(t, "Kuzco", g.Name())
}

// alertText returns the text of the AlertMsg produced by cmd, if any.
func alertText(cmd tea.Cmd) string { return findAlert(cmd).Text }

// findAlert returns the AlertMsg produced by cmd, if any.
func findAlert(cmd tea.Cmd) AlertMsg {
	if cmd == nil {
		return AlertMsg{}
	}
	switch msg := cmd().(type) {
	case AlertMsg:
		return msg
	case tea.BatchMsg:
		for _, c := range msg {
			if a := findAlert(c); a.Text != "" {
				return a
			}
		}
	}
	return AlertMsg{}
}

func TestView_StatsRowLayout(t *testing.T) {
	m := New(namedGame(), ui.DefaultStyles())
	m.Open()
	wide := ansi.Strip(m.View(100, 40))
	assert.Regexp(t, `Fullness +Happiness`, wide, "labels share a row")
	assert.Regexp(t, `%.*Dolly is .*\..*%`, wide, "mood sits between the bars")

	narrow := ansi.Strip(m.View(40, 40))
	assert.NotRegexp(t, `Fullness +Happiness`, narrow, "narrow terminals stack the bars")
}

func TestModel_Release(t *testing.T) {
	g := namedGame()
	m := New(g, ui.DefaultStyles())
	m.Open()

	m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	require.True(t, m.Capturing())
	assert.Contains(t, m.View(100, 40), "Release Dolly into the wild?")
	assert.True(t, m.Keys().Select.Enabled())
	assert.Contains(t, m.View(100, 40), "No, don't release")
	assert.Equal(t, keepButton, m.releaseFocus, "focus starts on the safe choice")
	assert.False(t, m.Keys().Feed.Enabled())

	m, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	assert.False(t, m.Capturing())
	assert.False(t, g.Adopted())
	assert.Equal(t, "Dolly wanders off into the wild. Farewell, Dolly!", alertText(cmd))
	assert.True(t, hasMsg(cmd, CloseMsg{}))

	// Reopening adopts a new llama and asks for its name.
	m.Open()
	assert.True(t, g.Adopted())
	assert.True(t, m.Capturing())
	assert.Contains(t, m.View(100, 40), "name your llama")
}

func TestModel_ReleaseCanceled(t *testing.T) {
	g := namedGame()
	m := New(g, ui.DefaultStyles())
	m.Open()
	for _, k := range []tea.KeyPressMsg{{Code: 'n', Text: "n"}, {Code: tea.KeyEscape}} {
		m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
		m, _ = m.Update(k)
		assert.False(t, m.Capturing())
		assert.True(t, g.Adopted())
		assert.Equal(t, "Dolly", g.Name())
	}
}

// hasMsg reports whether cmd (or any command it batches) produces want.
func hasMsg(cmd tea.Cmd, want tea.Msg) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			if hasMsg(c, want) {
				return true
			}
		}
		return false
	default:
		return msg == want
	}
}

func TestModel_ReleaseButtons(t *testing.T) {
	g := namedGame()
	m := New(g, ui.DefaultStyles())
	m.Open()

	// Enter on the default button keeps the llama.
	m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.False(t, m.Capturing())
	assert.True(t, g.Adopted())

	// Arrow to Release, then Enter.
	m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	assert.Equal(t, releaseButton, m.releaseFocus)
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	assert.Equal(t, keepButton, m.releaseFocus)
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.False(t, g.Adopted())
	assert.True(t, hasMsg(cmd, CloseMsg{}))
}
