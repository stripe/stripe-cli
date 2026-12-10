package tui

import (
	"net/url"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/docs/markdown"
)

func typeInto(m Model, s string) Model {
	for _, r := range s {
		res, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = res.(Model)
	}
	return m
}

func TestPalette_LlamaIsHiddenUntilNamed(t *testing.T) {
	m := New(WithPage(Page{Content: []byte("# Payments")}), WithWindowSize(80, 24))
	m = typeInto(m, ">")
	for _, item := range m.palette.Items() {
		assert.NotEqual(t, llamaCommand.Name, item.FilterValue())
	}

	m = typeInto(m, "llama")
	items := m.palette.Items()
	require.NotEmpty(t, items)
	assert.Equal(t, llamaCommand.Name, items[0].FilterValue())
}

func TestLlama_OpenAndClose(t *testing.T) {
	m := New(WithPage(Page{Content: []byte("# Payments")}), WithWindowSize(80, 40))
	m.llamaGame.SetName("Dolly")
	res, _ := m.Update(openLlamaMsg{})
	m = res.(Model)
	require.True(t, m.llamaOpen)
	assert.True(t, m.llamaGame.Adopted())
	assert.Contains(t, m.View().Content, "Fullness")

	res, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = res.(Model)
	require.NotNil(t, cmd)
	res, _ = m.Update(cmd())
	assert.False(t, res.(Model).llamaOpen)
}

func TestLlamaOpen_StartsInLlamaView(t *testing.T) {
	m := New(WithLlamaOpen(), WithWindowSize(80, 40))
	cmd := m.Init()
	require.NotNil(t, cmd)
	msgs := cmd().(tea.BatchMsg)
	assert.IsType(t, openLlamaMsg{}, msgs[0]())
}

func TestForage_OnScrollAfterAdoption(t *testing.T) {
	game := llama.NewGame(llama.WithRand(func() float64 { return 0 }))
	u := &url.URL{Scheme: "https", Host: "docs.stripe.com", Path: "/payments"}
	content := "# Payments\n\n" + strings.Repeat("Paragraph.\n\n", 50)
	m := New(WithPage(Page{Content: []byte(content), URL: u}), WithWindowSize(80, 24), WithLlama(game),
		WithRendererOptions(markdown.WithStyle("notty")))

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	assert.Nil(t, cmd, "no food before the llama is found")

	game.Adopt()
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	require.NotNil(t, cmd)
	assert.Equal(t, statusMsg("🌾 You found a bale of hay!"), cmd())
}

func TestForage_NotWhenScrollDoesNotMove(t *testing.T) {
	game := llama.NewGame(llama.WithRand(func() float64 { return 0 }))
	game.Adopt()
	m := New(WithPage(Page{Content: []byte("# Short")}), WithWindowSize(80, 24), WithLlama(game))
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	assert.Nil(t, cmd)
}

func TestLlama_HelpExpandedOnOpenAndRestoredOnClose(t *testing.T) {
	m := New(WithPage(Page{Content: []byte("# Payments")}), WithWindowSize(100, 40))
	m.llamaGame.SetName("Dolly")
	require.False(t, m.help.ShowAll)

	res, _ := m.Update(openLlamaMsg{})
	m = res.(Model)
	assert.True(t, m.help.ShowAll)
	view := m.View().Content
	assert.Contains(t, view, "feed")
	assert.Contains(t, view, "browse docs")

	res, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = res.(Model)
	assert.False(t, m.help.ShowAll, "? toggles help in the llama view")

	res, _ = m.Update(llama.CloseMsg{})
	assert.False(t, res.(Model).help.ShowAll)
}

func TestLlama_NamingCapturesShortcutKeys(t *testing.T) {
	m := New(WithPage(Page{Content: []byte("# Payments")}), WithWindowSize(100, 40))
	res, _ := m.Update(openLlamaMsg{})
	m = res.(Model)
	require.True(t, m.llama.Capturing())

	res, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = res.(Model)
	assert.False(t, m.quitting, "q is typed into the name")
	res, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = res.(Model)
	assert.True(t, m.help.ShowAll, "? is typed into the name")
	assert.Contains(t, m.View().Content, "save name")

	res, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(Model)
	assert.Equal(t, "q?", m.llamaGame.Name())

	res, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	assert.True(t, res.(Model).quitting, "ctrl+c still quits")
}

func TestLlama_AlertsShowInStatusBar(t *testing.T) {
	m := New(WithWindowSize(100, 40))
	m.llamaGame.SetName("Dolly")
	res, _ := m.Update(openLlamaMsg{})
	res, _ = res.(Model).Update(llama.AlertMsg{Text: "Dolly hums contentedly."})
	m = res.(Model)
	assert.Equal(t, "Dolly hums contentedly.", m.statusMessage)
	assert.Contains(t, m.status(), "Dolly hums contentedly.")
}

func TestStatus_TruncatesLongAlerts(t *testing.T) {
	m := New(WithWindowSize(40, 20))
	res, _ := m.Update(statusMsg(strings.Repeat("very long alert ", 10)))
	bar := res.(Model).status()
	assert.Equal(t, 40, lipgloss.Width(bar))
	assert.Contains(t, bar, "…")
}

func TestLlama_StatusBarShowsEnclosure(t *testing.T) {
	m := New(WithWindowSize(100, 40))
	m.llamaGame.SetName("Mulan")
	res, _ := m.Update(openLlamaMsg{})
	m = res.(Model)
	assert.Contains(t, m.status(), "Mulan's enclosure")
	assert.Equal(t, "Mulan's enclosure", m.View().WindowTitle)
}

func TestStatus_ErrorAlertsUseFailureStyle(t *testing.T) {
	m := New(WithWindowSize(100, 20))
	res, _ := m.Update(llama.AlertMsg{Text: "Your pantry is empty.", Error: true})
	m = res.(Model)
	assert.True(t, m.statusIsError)

	res, _ = m.Update(statusMsg("Copied!"))
	assert.False(t, res.(Model).statusIsError)
}

func TestStatus_StaleClearKeepsNewerMessage(t *testing.T) {
	m := New(WithWindowSize(100, 20))
	res, _ := m.Update(statusMsg("first"))
	res, _ = res.(Model).Update(statusMsg("second"))
	m = res.(Model)
	res, _ = m.Update(clearStatusMsg{seq: m.statusSeq - 1})
	assert.Equal(t, "second", res.(Model).statusMessage)
	res, _ = res.(Model).Update(clearStatusMsg{seq: m.statusSeq})
	assert.Empty(t, res.(Model).statusMessage)
}

func TestLlama_ReleaseReturnsToDocsAndStopsForaging(t *testing.T) {
	game := llama.NewGame(llama.WithRand(func() float64 { return 0 }))
	m := New(WithPage(Page{Content: []byte("# Payments")}), WithWindowSize(100, 40), WithLlama(game))
	game.SetName("Mulan")
	res, _ := m.Update(openLlamaMsg{})
	m = res.(Model)

	res, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = res.(Model)
	res, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = res.(Model)
	assert.False(t, m.quitting, "q doesn't quit while confirming")

	res, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = deliver(res.(Model), cmd)
	assert.False(t, m.llamaOpen)
	assert.Contains(t, m.statusMessage, "wanders off into the wild")
	_, ok := game.Forage(1)
	assert.False(t, ok)
}

// deliver runs cmd and feeds its messages (flattening batches) back into m,
// one level deep: commands those messages return are not run.
func deliver(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			m = deliver(m, c)
		}
	default:
		res, _ := m.Update(msg)
		m = res.(Model)
	}
	return m
}
