package llama

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/stripe/stripe-cli/pkg/docs/ui"
)

const (
	tickInterval = 100 * time.Millisecond
	decayEvery   = 50 // ticks between decay updates (~5s)

	blinkPeriod   = 45 // ticks between blinks
	blinkDuration = 2
	chewDuration  = 16
	happyDuration = 12
	// welcomeDuration is how long the welcome for a newly named llama shows
	// (~8s).
	welcomeDuration = 80
	heartLife       = 14
	spitLife        = 10

	marginLeft  = 6
	marginRight = 12
	headroom    = 3 // rows above the llama for floating hearts

	// Stat bar widths, including the percentage, and the gap around the mood.
	minBarWidth = 14
	maxBarWidth = 28
	moodPadding = 4
	// statsPadding is the blank space between the llama and its stats.
	statsPadding = 2
)

// art is the llama, one braille row per line. Every row is 13 cells wide.
var art = []string{
	"⠀⠀⣀⣀⠀⠀⠀⠀⠀⣀⣀⠀⠀",
	"⠀⢰⡏⢹⡆⠀⠀⠀⢰⡏⢹⡆⠀",
	"⠀⢸⡇⣸⡷⠟⠛⠻⢾⣇⣸⡇⠀",
	"⢠⡾⠛⠉⠁⠀⠀⠀⠈⠉⠛⢷⡄",
	"⣿⠀⢀⣄⢀⣠⣤⣄⡀⣠⡀⠀⣿",
	"⢻⣄⠘⠋⡞⠉⢤⠉⢳⠙⠃⢠⡿",
	"⣼⠃⠀⠀⠳⠤⠬⠤⠞⠀⠀⠘⣷",
	"⢿⡄⠀⠀⠀⠀⠀⠀⠀⠀⠀⢀⡿",
	"⢸⡟⠀⠀⠀⠀⠀⠀⠀⠀⠀⢸⡇",
	"⢸⡅⠀⠀⠀⠀⠀⠀⠀⠀⠀⢀⡿",
}

const (
	artWidth  = 13
	eyeTopRow = 4
	eyeBotRow = 5
	mouthRow  = 6
	leftEye   = 2 // column of the left eye; each eye is two cells wide
	rightEye  = 9
	mouthCol  = 4 // mouth spans five cells
)

var (
	pink      = lipgloss.Color("#ff5996")
	spitColor = lipgloss.Color("#7fd3ed")
)

// Art returns the llama as plain text.
func Art() string { return strings.Join(art, "\n") }

// CloseMsg is sent when the user leaves the llama view.
type CloseMsg struct{}

// AlertMsg asks the host to flash Text in its status bar, e.g. after the
// llama is fed or petted. Error alerts are shown as failures.
type AlertMsg struct {
	Text  string
	Error bool
}

type tickMsg struct{ gen int }

type heart struct {
	x   int
	age int
}

// KeyMap defines the llama view keybindings.
type KeyMap struct {
	Prev    key.Binding
	Next    key.Binding
	Feed    key.Binding
	Pet     key.Binding
	Rename  key.Binding
	Release key.Binding
	Close   key.Binding

	// Used while naming the llama.
	Confirm key.Binding
	Cancel  key.Binding

	// Used while confirming a release.
	Choose key.Binding // move between the buttons
	Select key.Binding // press the focused button
	Yes    key.Binding // shortcut for Release
	No     key.Binding // shortcut for No, don't release
}

// DefaultKeyMap returns the default llama keybindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Prev:    key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/→", "choose")),
		Next:    key.NewBinding(key.WithKeys("right", "l")),
		Feed:    key.NewBinding(key.WithKeys("f", "enter"), key.WithHelp("f", "feed")),
		Pet:     key.NewBinding(key.WithKeys("p", "space"), key.WithHelp("p", "pet")),
		Rename:  key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "rename")),
		Release: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "release")),
		Close:   key.NewBinding(key.WithKeys("esc", "backspace"), key.WithHelp("esc", "browse docs")),

		Confirm: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save name"), key.WithDisabled()),
		Cancel:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"), key.WithDisabled()),

		Choose: key.NewBinding(key.WithKeys("left", "right", "h", "l", "tab", "shift+tab"), key.WithHelp("←/→", "choose"), key.WithDisabled()),
		Select: key.NewBinding(key.WithKeys("enter", "space"), key.WithHelp("enter", "select"), key.WithDisabled()),
		Yes:    key.NewBinding(key.WithKeys("y"), key.WithDisabled()),
		No:     key.NewBinding(key.WithKeys("n", "esc"), key.WithHelp("esc", "cancel"), key.WithDisabled()),
	}
}

// ShortHelp returns bindings for the short help view.
func (k KeyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Feed, k.Pet}
}

// FullHelp returns bindings grouped by column for the full help view.
func (k KeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Prev},
		{k.Feed, k.Pet},
		{k.Rename, k.Release},
		{k.Close},
		{k.Confirm, k.Cancel},
		{k.Choose, k.Select, k.No},
	}
}

// Model is the Bubble Tea view of the llama. It is embedded in the docs TUI.
type Model struct {
	game   *Game
	styles ui.Styles
	keys   KeyMap

	gen      int
	frame    int
	selected int
	// message is a pending alert, sent to the host as an AlertMsg at the end
	// of Update.
	message      string
	messageError bool

	fullnessBar  progress.Model
	happinessBar progress.Model
	// barsAt is the fullness and happiness the bars were last animated to.
	barsAt [2]float64

	naming      bool
	firstNaming bool
	releasing   bool // confirming a release
	// releaseFocus is the focused release button: releaseButton or
	// keepButton.
	releaseFocus int
	input        textinput.Model

	welcome      string
	welcomeUntil int

	chewUntil  int
	chewIcon   string
	happyUntil int
	hearts     []heart
	spitAge    int // 0 when not spitting
}

// New returns a llama view for the game.
func New(game *Game, styles ui.Styles) Model {
	return Model{
		game:         game,
		styles:       styles,
		keys:         DefaultKeyMap(),
		fullnessBar:  progress.New(progress.WithDefaultBlend()),
		happinessBar: progress.New(progress.WithDefaultBlend()),
		barsAt:       [2]float64{-1, -1},
	}
}

// Keys returns the view's keybindings for the current mode, for rendering
// help.
func (m Model) Keys() KeyMap {
	k := m.keys
	// Count down cooldowns in the help so it's clear why nothing happens.
	if wait := m.game.FeedCooldown(); wait > 0 {
		k.Feed.SetHelp("f", "feed ("+seconds(wait)+")")
	}
	if wait := m.game.PetCooldown(); wait > 0 {
		k.Pet.SetHelp("p", "pet ("+seconds(wait)+")")
	}
	browsing := !m.naming && !m.releasing
	for _, b := range []*key.Binding{&k.Prev, &k.Next, &k.Feed, &k.Pet, &k.Rename, &k.Release, &k.Close} {
		b.SetEnabled(browsing)
	}
	k.Confirm.SetEnabled(m.naming)
	k.Cancel.SetEnabled(m.naming)
	for _, b := range []*key.Binding{&k.Choose, &k.Select, &k.Yes, &k.No} {
		b.SetEnabled(m.releasing)
	}
	return k
}

// Capturing reports whether the view is taking text input, in which case the
// host should forward every key instead of handling its own shortcuts.
func (m Model) Capturing() bool { return m.naming || m.releasing }

// Game returns the underlying game.
func (m Model) Game() *Game { return m.game }

// Open adopts the llama (if needed) and starts the animation.
func (m *Model) Open() tea.Cmd {
	m.game.Adopt()
	m.gen++
	m.clampSelection()
	// Animate the bars up from empty each time the enclosure opens.
	m.fullnessBar.SetPercent(0)
	m.happinessBar.SetPercent(0)
	m.barsAt = [2]float64{-1, -1}
	cmds := []tea.Cmd{m.tick(), m.syncBars()}
	if !m.game.Named() {
		cmds = append(cmds, m.startNaming(true))
	}
	return tea.Batch(cmds...)
}

func (m *Model) startNaming(first bool) tea.Cmd {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = defaultName
	in.CharLimit = MaxNameLength
	in.SetWidth(MaxNameLength + 1)
	if m.game.Named() {
		in.SetValue(m.game.Name())
	}
	m.input = in
	m.naming = true
	m.firstNaming = first
	return m.input.Focus()
}

func (m *Model) finishNaming(name string) {
	m.naming = false
	m.input.Blur()
	m.game.SetName(name)
	n := m.game.Name()
	if m.firstNaming {
		m.welcome = fmt.Sprintf("Say hello to %s! Read and scroll the docs to find food for %s.", n, n)
		m.welcomeUntil = m.frame + welcomeDuration
	} else {
		m.message = fmt.Sprintf("Your llama is now called %s.", n)
	}
	m.happyUntil = m.frame + happyDuration
}

func (m Model) tick() tea.Cmd {
	gen := m.gen
	return tea.Tick(tickInterval, func(time.Time) tea.Msg { return tickMsg{gen: gen} })
}

// Update handles messages for the llama view.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	if m.message != "" {
		alert := AlertMsg{Text: m.message, Error: m.messageError}
		m.message, m.messageError = "", false
		cmd = tea.Batch(cmd, func() tea.Msg { return alert })
	}
	return m, tea.Batch(cmd, m.syncBars())
}

// syncBars animates the stat bars toward the game's current values.
func (m *Model) syncBars() tea.Cmd {
	f, h := m.game.Fullness(), m.game.Happiness()
	if m.barsAt == [2]float64{f, h} {
		return nil
	}
	m.barsAt = [2]float64{f, h}
	return tea.Batch(
		m.fullnessBar.SetPercent(f/maxStat),
		m.happinessBar.SetPercent(h/maxStat),
	)
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case progress.FrameMsg:
		var fcmd, hcmd tea.Cmd
		m.fullnessBar, fcmd = m.fullnessBar.Update(msg)
		m.happinessBar, hcmd = m.happinessBar.Update(msg)
		return m, tea.Batch(fcmd, hcmd)
	case tickMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.advance()
		return m, m.tick()
	case tea.KeyPressMsg:
		if m.naming {
			return m.handleNamingKey(msg)
		}
		if m.releasing {
			return m.handleReleaseKey(msg)
		}
		return m.handleKey(msg)
	}
	if m.naming {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) handleNamingKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	keys := m.Keys()
	switch {
	case key.Matches(msg, keys.Confirm):
		m.finishNaming(m.input.Value())
		return m, nil
	case key.Matches(msg, keys.Cancel):
		if m.firstNaming {
			m.finishNaming("") // keep the default name; don't ask again
		} else {
			m.naming = false
			m.input.Blur()
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) advance() {
	m.frame++
	if m.frame%decayEvery == 0 {
		m.game.Tick()
	}
	alive := m.hearts[:0]
	for _, h := range m.hearts {
		h.age++
		if h.age < heartLife {
			alive = append(alive, h)
		}
	}
	m.hearts = alive
	if m.spitAge > 0 {
		m.spitAge++
		if m.spitAge > spitLife {
			m.spitAge = 0
		}
	}
}

func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	items := m.game.Items()
	switch {
	case key.Matches(msg, m.keys.Close):
		m.gen++ // stop the animation
		return m, func() tea.Msg { return CloseMsg{} }
	case key.Matches(msg, m.keys.Prev):
		if len(items) > 0 {
			m.selected = (m.selected - 1 + len(items)) % len(items)
		}
	case key.Matches(msg, m.keys.Next):
		if len(items) > 0 {
			m.selected = (m.selected + 1) % len(items)
		}
	case key.Matches(msg, m.keys.Feed):
		m.feed(items)
	case key.Matches(msg, m.keys.Pet):
		m.pet()
	case key.Matches(msg, m.keys.Rename):
		return m, m.startNaming(false)
	case key.Matches(msg, m.keys.Release):
		m.releasing = true
		m.releaseFocus = keepButton // the safe choice
	}
	return m, nil
}

func (m Model) handleReleaseKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	keys := m.Keys()
	confirm := key.Matches(msg, keys.Yes) ||
		(key.Matches(msg, keys.Select) && m.releaseFocus == releaseButton)
	switch {
	case key.Matches(msg, keys.Choose):
		m.releaseFocus = 1 - m.releaseFocus
	case confirm:
		name := m.game.Name()
		m.releasing = false
		m.game.Release()
		m.hearts, m.spitAge, m.chewUntil, m.happyUntil = nil, 0, 0, 0
		m.selected = 0
		m.gen++ // stop the animation
		m.message = fmt.Sprintf("%s wanders off into the wild. Farewell, %s!", name, name)
		return m, func() tea.Msg { return CloseMsg{} }
	case key.Matches(msg, keys.No), key.Matches(msg, keys.Select):
		m.releasing = false
	}
	return m, nil
}

// Release confirmation buttons.
const (
	releaseButton = iota
	keepButton
)

func (m *Model) feed(items []Item) {
	name := m.game.Name()
	if len(items) == 0 {
		m.message = "Your pantry is empty. Read and scroll the docs to find food."
		m.messageError = true
		return
	}
	it := items[m.selected]
	if m.game.Fullness() >= maxStat {
		m.message = fmt.Sprintf("%s is too full to eat another bite.", name)
		return
	}
	if wait := m.game.FeedCooldown(); wait > 0 {
		m.message = fmt.Sprintf("%s is still chewing. Try again in %s.", name, seconds(wait))
		m.messageError = true
		return
	}
	if !m.game.Feed(it.ID) {
		return
	}
	m.chewUntil = m.frame + chewDuration
	m.chewIcon = it.Icon
	m.message = fmt.Sprintf("%s munches the %s. %s", name, strings.ToLower(it.Name), yum(it))
	m.clampSelection()
}

// seconds formats a cooldown as whole seconds, rounded up, e.g. "3s".
func seconds(d time.Duration) string {
	return fmt.Sprintf("%ds", int(math.Ceil(d.Seconds())))
}

func yum(it Item) string {
	switch {
	case it.Happiness >= 25:
		return "A rare treat!"
	case it.Fullness >= 20:
		return "Very filling."
	default:
		return "Yum."
	}
}

func (m *Model) pet() {
	name := m.game.Name()
	wait := m.game.PetCooldown()
	switch m.game.Pet() {
	case PetTooSoon:
		m.message = fmt.Sprintf("%s needs a moment. Try again in %s.", name, seconds(wait))
		m.messageError = true
		return
	case PetSpit:
		m.spitAge = 1
		m.hearts = nil
		m.happyUntil = 0
		m.message = fmt.Sprintf("%s spits at you. Maybe ease up on the petting.", name)
		m.messageError = true
		return
	}
	m.happyUntil = m.frame + happyDuration
	// Alternate hearts across the head so a petting spree looks lively.
	xs := []int{3, 9, 6, 1, 11}
	m.hearts = append(m.hearts, heart{x: marginLeft + xs[m.game.Pets()%len(xs)]})
	m.message = fmt.Sprintf("You pet %s. %s hums contentedly.", name, name)
}

func (m *Model) clampSelection() {
	n := len(m.game.Items())
	if m.selected >= n {
		m.selected = max(0, n-1)
	}
}

// View renders the llama view to fill width×height.
func (m Model) View(width, height int) string {
	if m.naming {
		return m.place(width, height, m.namingSections(width))
	}
	if m.releasing {
		return m.place(width, height, m.releaseSections(width))
	}
	// The welcome line keeps its space when empty so the llama doesn't jump
	// when it goes away.
	welcome := ""
	if m.frame < m.welcomeUntil {
		welcome = lipgloss.NewStyle().MaxWidth(width).Render(m.styles.Title.Render(m.welcome))
	}
	sections := []string{welcome, "", m.renderLlama()}
	for range statsPadding {
		sections = append(sections, "")
	}
	sections = append(sections,
		m.renderStatsRow(width),
		"",
		m.renderInventory(width),
		"",
		m.renderStats(),
	)
	return m.place(width, height, sections)
}

func (m Model) releaseSections(width int) []string {
	name := m.game.Name()
	wrap := lipgloss.NewStyle().MaxWidth(width)
	sections := []string{m.renderLlama()}
	for range statsPadding {
		sections = append(sections, "")
	}
	return append(sections,
		wrap.Render(m.styles.Title.Render(fmt.Sprintf("Release %s into the wild?", name))),
		"",
		wrap.Render(m.styles.Muted.Render(fmt.Sprintf("%s and everything in the pantry will be gone for good.", name))),
		wrap.Render(m.styles.Muted.Render("You'll stop finding food until you adopt a new llama.")),
		"",
		m.renderReleaseButtons(),
	)
}

func (m Model) renderReleaseButtons() string {
	button := func(label string, which int, focused lipgloss.Style) string {
		style := m.styles.Help
		if m.releaseFocus == which {
			style = focused.Bold(true)
		}
		return style.Padding(0, 2).Render(label)
	}
	return lipgloss.JoinHorizontal(lipgloss.Center,
		button("Release", releaseButton, m.styles.Failure),
		"  ",
		button("No, don't release", keepButton, m.styles.Brand),
	)
}

func (m Model) namingSections(width int) []string {
	prompt := "What would you like to name your llama?"
	if !m.firstNaming {
		prompt = "What would you like to rename " + m.game.Name() + " to?"
	}
	field := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.styles.Title.GetForeground()).
		Padding(0, 1).
		Render(m.input.View())
	return []string{
		m.styles.Title.Render("Name your llama"),
		m.renderLlama(),
		lipgloss.NewStyle().MaxWidth(width).Render(prompt),
		"",
		field,
	}
}

// place centers each section against the full width, so the llama stays put
// as the message and inventory lines change length, then centers the block
// vertically.
func (m Model) place(width, height int, sections []string) string {
	for i, sec := range sections {
		sections[i] = lipgloss.PlaceHorizontal(width, lipgloss.Center, sec)
	}
	block := lipgloss.JoinVertical(lipgloss.Left, sections...)
	return lipgloss.Place(width, height, lipgloss.Left, lipgloss.Center, block)
}

func (m Model) renderLlama() string {
	body := lipgloss.NewStyle().Foreground(m.styles.Title.GetForeground())
	rows := make([]string, 0, headroom+len(art))

	// Floating hearts rise from just above the ears.
	for y := 0; y < headroom; y++ {
		line := []rune(strings.Repeat(" ", marginLeft+artWidth+marginRight))
		for _, h := range m.hearts {
			if headroom-1-h.age/(heartLife/headroom+1) == y && h.x < len(line) {
				line[h.x] = '♥'
			}
		}
		rows = append(rows, colorRunes(string(line), '♥', pink))
	}

	frame := m.frameArt()
	for i, row := range frame {
		left := strings.Repeat(" ", marginLeft)
		right := strings.Repeat(" ", marginRight)
		if i == mouthRow {
			if m.chewing() {
				left = "  " + m.chewIcon + "  "
			}
			if m.spitAge > 0 {
				right = spitTrail(m.spitAge)
			}
		}
		rows = append(rows, left+body.Render(row)+right)
	}
	return strings.Join(rows, "\n")
}

func (m Model) chewing() bool { return m.frame < m.chewUntil }

// frameArt returns the llama for the current frame, swapping in eyes and
// mouth variants for blinking, happiness, and chewing.
func (m Model) frameArt() []string {
	rows := make([][]rune, len(art))
	for i, r := range art {
		rows[i] = []rune(r)
	}
	setCells := func(row, col int, s string) {
		copy(rows[row][col:], []rune(s))
	}

	switch {
	case m.frame < m.happyUntil:
		// ^ ^
		setCells(eyeTopRow, leftEye, "⡠⢄")
		setCells(eyeTopRow, rightEye, "⡠⢄")
		setCells(eyeBotRow, leftEye, "⠀⠀")
		setCells(eyeBotRow, rightEye, "⠀⠀")
	case m.spitAge > 0 || (m.frame+blinkDuration)%blinkPeriod < blinkDuration:
		setCells(eyeTopRow, leftEye, "⣀⣀")
		setCells(eyeTopRow, rightEye, "⣀⣀")
		setCells(eyeBotRow, leftEye, "⠀⠀")
		setCells(eyeBotRow, rightEye, "⠀⠀")
	}

	if m.chewing() && (m.frame/2)%2 == 0 {
		setCells(mouthRow, mouthCol, "⠳⣤⣬⣤⠞")
	}

	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = string(r)
	}
	return out
}

func spitTrail(age int) string {
	pos := min(age, marginRight-2)
	s := strings.Repeat(" ", pos) + "∴" + strings.Repeat(" ", marginRight-pos-1)
	return colorRunes(s, '∴', spitColor)
}

// colorRunes colors every occurrence of r in s.
func colorRunes(s string, r rune, c color.Color) string {
	styled := lipgloss.NewStyle().Foreground(c).Render(string(r))
	return strings.ReplaceAll(s, string(r), styled)
}

func (m Model) mood() string {
	f, h := m.game.Fullness(), m.game.Happiness()
	var i int
	switch {
	case f < 15:
		i = 0
	case h < 20:
		i = 1
	case f < 40:
		i = 2
	case f > 70 && h > 80:
		i = 3
	case h > 60:
		i = 4
	default:
		i = 5
	}
	return m.moods()[i]
}

// moods lists every mood line, in the order mood picks from.
func (m Model) moods() []string {
	name := m.game.Name()
	return []string{
		name + " is starving!",
		name + " looks lonely.",
		name + " is getting peckish.",
		name + " is radiant.",
		name + " is happy to see you.",
		name + " is content.",
	}
}

// renderStatsRow lays out the stat bars either side of the mood:
//
//	Fullness                     Happiness
//	██████░░░░  Mulan is content.  ██████░░░░
//
// The mood column is as wide as the longest possible mood, so the bars stay
// put as the mood changes. Narrow terminals stack everything instead.
func (m Model) renderStatsRow(width int) string {
	moodWidth := 0
	for _, s := range m.moods() {
		moodWidth = max(moodWidth, lipgloss.Width(s))
	}
	moodWidth += moodPadding
	mood := m.styles.Muted.Render(m.mood())

	barWidth := min(maxBarWidth, (width-moodWidth)/2)
	if barWidth < minBarWidth {
		barWidth = min(maxBarWidth, width)
		return lipgloss.JoinVertical(lipgloss.Center,
			mood,
			"",
			m.statColumn("Fullness", m.fullnessBar, barWidth),
			"",
			m.statColumn("Happiness", m.happinessBar, barWidth),
		)
	}

	middle := lipgloss.JoinVertical(lipgloss.Left,
		"",
		lipgloss.PlaceHorizontal(moodWidth, lipgloss.Center, mood),
	)
	return lipgloss.JoinHorizontal(lipgloss.Top,
		m.statColumn("Fullness", m.fullnessBar, barWidth),
		middle,
		m.statColumn("Happiness", m.happinessBar, barWidth),
	)
}

func (m Model) statColumn(label string, bar progress.Model, width int) string {
	bar.SetWidth(width)
	return lipgloss.JoinVertical(lipgloss.Left, m.styles.Muted.Render(label), bar.View())
}

func (m Model) renderInventory(width int) string {
	items := m.game.Items()
	if len(items) == 0 {
		return m.styles.Muted.Render("Pantry is empty. Read and scroll the docs to find food.")
	}
	parts := make([]string, len(items))
	for i, it := range items {
		label := fmt.Sprintf("%s %s ×%d", it.Icon, it.Name, m.game.Count(it.ID))
		if i == m.selected {
			parts[i] = m.styles.Brand.Render(label)
		} else {
			parts[i] = m.styles.Muted.Padding(0, 1).Render(label)
		}
	}
	return lipgloss.NewStyle().MaxWidth(width).Render(strings.Join(parts, " "))
}

func (m Model) renderStats() string {
	return m.styles.Muted.Render(fmt.Sprintf("Fed %d times • petted %d times • found %d snacks",
		m.game.Fed(), m.game.Pets(), m.game.Found()))
}
