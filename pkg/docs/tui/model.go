package tui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/stripe/stripe-cli/pkg/docs/palette"

	"github.com/stripe/stripe-cli/pkg/docs"
	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/docs/markdown"
	"github.com/stripe/stripe-cli/pkg/docs/ui"
	"github.com/stripe/stripe-cli/pkg/open"
)

const (
	statusBarHeight      = 1
	statusMessageTimeout = 2 * time.Second
	quitMouseResetDelay  = 50 * time.Millisecond
	maxWordWrap          = 140
)

type openWithQueryMsg string

type statusMsg string

// errorStatusMsg is a statusMsg shown as a failure.
type errorStatusMsg string

// clearStatusMsg clears the status message, unless a newer one (with a later
// seq) has replaced it.
type clearStatusMsg struct{ seq int }

type quitAfterMouseResetMsg struct{}

// openLlamaMsg switches the TUI to the llama view.
type openLlamaMsg struct{}

type pageReadyMsg struct {
	page Page
	doc  *markdown.Document
}

type pageLoadedMsg struct {
	page Page
	doc  *markdown.Document
}

type historyEntry struct {
	page    Page
	doc     *markdown.Document
	yOffset int
}

// Model is the top-level Bubble Tea model for the docs TUI.
type Model struct {
	// Components
	viewport viewport.Model
	help     help.Model
	keys     KeyMap
	styles   ui.Styles
	palette  Palette

	// Dependencies
	client           *docs.Client
	renderer         markdown.Renderer
	rendererOpts     []markdown.RendererOption
	adaptiveWordWrap bool

	// Content
	page           Page
	doc            *markdown.Document
	title          string
	headingOffsets map[string]int
	activeFragment string
	history        []historyEntry

	// Initial palette input (set via WithPaletteInput)
	initialQuery string

	// State
	width         int
	height        int
	ready         bool
	loading       bool
	statusMessage string
	statusIsError bool
	statusSeq     int
	quitting      bool

	// Llama
	llamaGame      *llama.Game
	llama          llama.Model
	llamaOpen      bool
	startWithLlama bool
	// helpBeforeLlama restores the docs help state when the llama closes.
	helpBeforeLlama bool

	// Landing animation
	shape      parallelogram
	mouse      tea.Mouse
	mouseReady bool
}

// Option configures a Model.
type Option func(*Model)

// WithClient sets the docs client used to fetch pages.
func WithClient(c *docs.Client) Option {
	return func(m *Model) { m.client = c }
}

// WithRenderer sets the markdown renderer.
func WithRenderer(r markdown.Renderer) Option {
	return func(m *Model) { m.renderer = r }
}

// WithRendererOptions sets the options used to build the markdown renderer.
// The TUI rebuilds the renderer on each window resize, capping word wrap at
// maxWordWrap or the terminal width, whichever is smaller.
func WithRendererOptions(opts ...markdown.RendererOption) Option {
	return func(m *Model) {
		m.rendererOpts = opts
		m.adaptiveWordWrap = true
	}
}

// WithPage sets the page to display. The TUI parses the markdown content
// internally and derives the title from the first h1 heading.
func WithPage(p Page) Option {
	return func(m *Model) { m.page = p }
}

// WithPaletteInput opens the command palette on startup with the given text
// pre-filled. Useful for launching the TUI from a search subcommand so the
// user lands directly in the search palette.
func WithPaletteInput(q string) Option {
	return func(m *Model) { m.initialQuery = q }
}

// WithLlama sets the llama game. Without it the TUI uses an in-memory game
// that is forgotten on exit.
func WithLlama(g *llama.Game) Option {
	return func(m *Model) { m.llamaGame = g }
}

// WithLlamaOpen starts the TUI in the llama view.
func WithLlamaOpen() Option {
	return func(m *Model) { m.startWithLlama = true }
}

// WithKeyMap sets a custom keymap.
func WithKeyMap(km KeyMap) Option {
	return func(m *Model) { m.keys = km }
}

// WithStyles sets custom styles.
func WithStyles(s ui.Styles) Option {
	return func(m *Model) { m.styles = s }
}

// WithWindowSize pre-seeds the terminal dimensions so the viewport can be
// initialized in New() without waiting for the first tea.WindowSizeMsg.
func WithWindowSize(width, height int) Option {
	return func(m *Model) {
		m.width = width
		m.height = height
	}
}

// New creates a Model configured with the given options.
func New(opts ...Option) Model {
	h := help.New()
	h.FullSeparator = " • "

	m := Model{
		keys:   DefaultKeyMap(),
		help:   h,
		styles: ui.DefaultStyles(),
	}
	m.WithOptions(opts...)
	m.help.Styles = help.DefaultStyles(m.styles.IsDark)

	if m.page.Content != nil {
		if doc, err := markdown.Parse(m.page.Content, markdown.WithRelativeURLs("https://docs.stripe.com")); err == nil {
			m.doc = doc
			m.title = doc.Title()
		}
	}

	if m.doc == nil {
		m.shape = newParallelogram(paraWidth, paraHeight)
	}

	if m.llamaGame == nil {
		m.llamaGame = llama.NewGame()
	}
	m.llama = llama.New(m.llamaGame, m.styles)

	m.palette = m.newPalette()
	m.setScrollEnabled(!m.isLanding())

	if m.width > 0 && m.height > 0 {
		m = m.initViewport(tea.WindowSizeMsg{Width: m.width, Height: m.height})
	}

	return m
}

func (m Model) newPalette() Palette {
	return newPalette(m.page, m.doc, m.client, palette.WithDarkBackground(m.styles.IsDark))
}

func (m *Model) setScrollEnabled(enabled bool) {
	m.keys.Up.SetEnabled(enabled)
	m.keys.Down.SetEnabled(enabled)
	m.keys.PageUp.SetEnabled(enabled)
	m.keys.PageDown.SetEnabled(enabled)
}

// WithOptions applies the given options to the Model.
func (m *Model) WithOptions(opts ...Option) {
	for _, opt := range opts {
		opt(m)
	}
}

// Init returns the initial command to run when the TUI starts.
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.startWithLlama {
		cmds = append(cmds, func() tea.Msg { return openLlamaMsg{} })
	}
	if cmd := m.init(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if !m.isLanding() {
		cmds = append(cmds, m.forageCmd(llama.PageChance))
	}
	return tea.Batch(cmds...)
}

func (m Model) init() tea.Cmd {
	if m.isLanding() {
		if m.initialQuery != "" {
			return tea.Batch(m.shape.tick, func() tea.Msg {
				return openWithQueryMsg(m.initialQuery)
			})
		}
		return m.shape.tick
	}
	return nil
}

func (m Model) isLanding() bool {
	return m.doc == nil
}

func (m Model) beginQuit() (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, nil
	}
	m.quitting = true
	return m, tea.Tick(quitMouseResetDelay, func(_ time.Time) tea.Msg {
		return quitAfterMouseResetMsg{}
	})
}

// initViewport performs first-frame setup: builds the renderer at the correct
// word-wrap width, creates the viewport, and renders the initial content.
func (m Model) initViewport(msg tea.WindowSizeMsg) Model {
	if m.adaptiveWordWrap {
		renderWidth := min(msg.Width, maxWordWrap)
		opts := append(append([]markdown.RendererOption(nil), m.rendererOpts...), markdown.WithWordWrap(renderWidth))
		if r, err := markdown.NewRenderer(opts...); err == nil {
			m.renderer = r
		}
	}
	m.viewport = viewport.New(
		viewport.WithWidth(msg.Width),
		viewport.WithHeight(m.viewportHeight()),
	)
	m.viewport.MouseWheelEnabled = true
	m.viewport.MouseWheelDelta = 1
	m.viewport.KeyMap = viewport.KeyMap{}
	m.help.SetWidth(msg.Width)
	if m.doc != nil && m.renderer != nil {
		if rendered, err := markdown.RenderWithHeadingOffsets(m.renderer, m.doc); err == nil {
			m.setRenderedContent(rendered, fragmentFromURL(m.page.URL), 0)
		}
	}
	m.ready = true
	return m
}

// Update handles incoming messages and updates the model state.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	if m.quitting {
		if _, ok := msg.(quitAfterMouseResetMsg); ok {
			return m, tea.Quit
		}
		return m, nil
	}

	switch msg := msg.(type) {
	case pageLoadedMsg:
		return m.updateWithPage(Page{Content: msg.page.Content, URL: msg.page.URL}, msg.doc, m.ready, true, nil)
	case pageReadyMsg:
		return m.updateWithPage(msg.page, msg.doc, true, true, nil)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if !m.ready {
			m = m.initViewport(msg)
		} else {
			m.viewport.SetWidth(msg.Width)
			m.viewport.SetHeight(m.viewportHeight())
			m.help.SetWidth(msg.Width)
			if m.adaptiveWordWrap && m.doc != nil {
				return m, m.rerenderCmd()
			}
		}
		return m, nil

	case rerenderMsg:
		if msg.forWidth == m.width && msg.doc == m.doc {
			offset := m.viewport.YOffset()
			m.setRenderedContent(msg.rendered, m.activeFragment, offset)
		}
		return m, nil

	case openWithQueryMsg:
		focusCmd := m.palette.Open()
		m.palette.syncKeyMap()
		query := string(msg)
		return m, tea.Batch(focusCmd, func() tea.Msg {
			return tea.PasteMsg{Content: query}
		})

	case closePaletteMsg:
		m.palette.Dismiss()
		return m, nil

	case openLlamaMsg, llama.CloseMsg:
		return m.toggleLlama(msg)

	case palette.SelectedMsg:
		return m.handleSelected(msg)

	case statusMsg, errorStatusMsg, llama.AlertMsg:
		return m.handleStatus(msg)

	case clearStatusMsg:
		if msg.seq == m.statusSeq {
			m.statusMessage = ""
			m.statusIsError = false
		}
		return m, nil

	case animationFrameMsg:
		if m.isLanding() {
			if cmd, ok := m.shape.update(msg, m.mouse, m.width, m.height); ok {
				return m, cmd
			}
		}
		return m, nil

	case tea.MouseMsg:
		if m.isLanding() {
			prev := m.mouse
			m.mouse = msg.Mouse()
			if m.mouseReady {
				m.shape.addMotion(float64(m.mouse.X-prev.X), float64(m.mouse.Y-prev.Y))
			} else {
				m.mouseReady = true
				m.shape.addMotion(5, 5) // initial impulse so the effect is visible on first interaction
			}
			return m, nil
		}

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	if m.llamaOpen {
		m.llama, cmd = m.llama.Update(msg)
		return m, cmd
	}

	if m.palette.Visible() {
		m.palette.Model, cmd = m.palette.Update(msg)
		m.palette.syncKeyMap()
		return m, cmd
	}

	if !m.isLanding() {
		before := m.viewport.YOffset()
		m.viewport, cmd = m.viewport.Update(msg)
		if m.viewport.YOffset() != before {
			cmd = tea.Batch(cmd, m.forageCmd(llama.ScrollChance))
		}
	}
	return m, cmd
}

// handleStatus shows a statusMsg, errorStatusMsg, or llama alert.
func (m Model) handleStatus(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case errorStatusMsg:
		return m.showStatus(string(msg), true)
	case llama.AlertMsg:
		return m.showStatus(msg.Text, msg.Error)
	case statusMsg:
		return m.showStatus(string(msg), false)
	}
	return m, nil
}

// showStatus flashes a message in the status bar for statusMessageTimeout.
func (m Model) showStatus(text string, isError bool) (Model, tea.Cmd) {
	m.loading = false
	m.statusMessage = text
	m.statusIsError = isError
	m.statusSeq++
	seq := m.statusSeq
	return m, tea.Tick(statusMessageTimeout, func(_ time.Time) tea.Msg {
		return clearStatusMsg{seq: seq}
	})
}

// toggleLlama opens (openLlamaMsg) or closes (llama.CloseMsg) the llama
// view. Opening expands the help so new visitors see the controls; closing
// restores the docs help to how it was.
func (m Model) toggleLlama(msg tea.Msg) (Model, tea.Cmd) {
	if _, closing := msg.(llama.CloseMsg); closing {
		m.llamaOpen = false
		m.help.ShowAll = m.helpBeforeLlama
		m.viewport.SetHeight(m.viewportHeight())
		return m, nil
	}
	m.palette.Dismiss()
	if !m.llamaOpen {
		m.helpBeforeLlama = m.help.ShowAll
	}
	m.llamaOpen = true
	m.help.ShowAll = true
	return m, m.llama.Open()
}

// updateWithPage updates the model with a newly fetched page, replacing the
// current content, title, and link palette. A restored offset takes precedence
// over the destination URL fragment.
func (m Model) updateWithPage(page Page, doc *markdown.Document, render, push bool, restoredOffset *int) (Model, tea.Cmd) {
	if push && !m.isLanding() {
		m.history = append(m.history, historyEntry{
			page:    m.page,
			doc:     m.doc,
			yOffset: m.viewport.YOffset(),
		})
		m.keys.Back.SetEnabled(true)
	}
	m.loading = false
	m.page = page
	m.doc = doc
	m.title = doc.Title()
	m.palette = m.newPalette()
	m.setScrollEnabled(true)
	m.activeFragment = ""
	m.headingOffsets = nil
	if render && m.renderer != nil {
		if rendered, err := markdown.RenderWithHeadingOffsets(m.renderer, doc); err == nil {
			offset := 0
			fragment := fragmentFromURL(page.URL)
			if restoredOffset != nil {
				offset = *restoredOffset
				fragment = ""
			}
			m.setRenderedContent(rendered, fragment, offset)
		}
	}
	if push {
		return m, m.forageCmd(llama.PageChance)
	}
	return m, nil
}

// forageCmd rolls for llama food with the given chance and announces any
// find in the status bar.
func (m Model) forageCmd(chance float64) tea.Cmd {
	if m.llamaGame == nil {
		return nil
	}
	it, ok := m.llamaGame.Forage(chance)
	if !ok {
		return nil
	}
	msg := fmt.Sprintf("%s You found %s!", it.Icon, it.Found)
	return func() tea.Msg { return statusMsg(msg) }
}

func (m *Model) setRenderedContent(rendered markdown.RenderedDocument, fragment string, fallbackOffset int) {
	m.viewport.SetContent(rendered.Content)
	m.viewport.SetYOffset(0)
	m.headingOffsets = rendered.HeadingOffsets
	m.activeFragment = ""
	if offset, ok := rendered.HeadingOffsets[fragment]; ok && fragment != "" {
		m.viewport.SetYOffset(offset)
		m.activeFragment = fragment
		return
	}
	m.viewport.SetYOffset(fallbackOffset)
}

func fragmentFromURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Fragment
}

// handleSelected processes a palette item selection.
func (m Model) handleSelected(msg palette.SelectedMsg) (Model, tea.Cmd) {
	if hit, ok := msg.Item.(searchHit); ok {
		m.palette.Dismiss()
		m.loading = true
		client := m.client
		return m, func() tea.Msg {
			u, err := url.Parse(hit.url)
			if err != nil {
				return errorStatusMsg("Invalid URL")
			}
			fetched, err := client.FetchPage(context.Background(), u)
			if err != nil {
				return errorStatusMsg("Failed to load page")
			}
			if fetched.URL != nil {
				fetched.URL.Fragment = u.Fragment
			}
			doc, err := markdown.Parse(fetched.Content, markdown.WithRelativeURLs("https://docs.stripe.com"))
			if err != nil {
				return errorStatusMsg("Failed to parse page")
			}
			return pageReadyMsg{page: Page{Content: fetched.Content, URL: fetched.URL}, doc: doc}
		}
	}
	if hit, ok := msg.Item.(reference); ok {
		m.palette.Dismiss()
		if hit.external {
			u := hit.url
			return m, func() tea.Msg {
				_ = open.OpenURL(context.Background(), u, docsAllowedHosts)
				return statusMsg("Opened!")
			}
		}
		m.loading = true
		return m, m.fetchPageCmd(hit.url)
	}
	return m, nil
}

// handleKey processes a key press, delegating to the palette when it is visible.
func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	var cmd tea.Cmd

	if m.llamaOpen && !m.palette.Visible() {
		switch {
		case m.llama.Capturing():
			if msg.String() == "ctrl+c" {
				qm, qcmd := m.beginQuit()
				return qm.(Model), qcmd
			}
		case key.Matches(msg, m.keys.Quit):
			qm, qcmd := m.beginQuit()
			return qm.(Model), qcmd
		case key.Matches(msg, m.keys.Help):
			m.help.ShowAll = !m.help.ShowAll
			return m, nil
		}
		m.llama, cmd = m.llama.Update(msg)
		return m, cmd
	}

	if m.palette.Visible() {
		switch {
		case key.Matches(msg, m.keys.Quit) && msg.String() != "q":
			qm, qcmd := m.beginQuit()
			return qm.(Model), qcmd
		case msg.String() == "esc":
			m.palette.Dismiss()
			return m, nil
		default:
			m.palette.Model, cmd = m.palette.Update(msg)
			m.palette.syncKeyMap()
			return m, cmd
		}
	}

	switch {
	case key.Matches(msg, m.keys.Enter):
		if m.isLanding() && !m.loading {
			m.loading = true
			return m, m.fetchPageCmd(&url.URL{Path: "/"})
		}
	case key.Matches(msg, m.keys.Palette):
		focusCmd := m.palette.Open()
		m.palette.Model, cmd = m.palette.Update(msg)
		m.palette.syncKeyMap()
		return m, tea.Batch(focusCmd, cmd)
	case key.Matches(msg, m.keys.Search):
		focusCmd := m.palette.Open()
		m.palette.syncKeyMap()
		return m, focusCmd
	case key.Matches(msg, m.keys.Reference):
		focusCmd := m.palette.Open()
		m.palette.Model, cmd = m.palette.Update(msg)
		m.palette.syncKeyMap()
		return m, tea.Batch(focusCmd, cmd)
	case key.Matches(msg, m.keys.Help):
		m.help.ShowAll = !m.help.ShowAll
		m.viewport.SetHeight(m.viewportHeight())
	case key.Matches(msg, m.keys.Quit):
		qm, qcmd := m.beginQuit()
		return qm.(Model), qcmd
	case key.Matches(msg, m.keys.Up):
		return m.scroll(func(v *viewport.Model) { v.ScrollUp(1) })
	case key.Matches(msg, m.keys.Down):
		return m.scroll(func(v *viewport.Model) { v.ScrollDown(1) })
	case key.Matches(msg, m.keys.PageUp):
		return m.scroll((*viewport.Model).PageUp)
	case key.Matches(msg, m.keys.PageDown):
		return m.scroll((*viewport.Model).PageDown)
	case key.Matches(msg, m.keys.OpenInBrowser):
		if m.isLanding() {
			_ = open.OpenURL(context.Background(), &url.URL{Scheme: "https", Host: docsHost, Path: "/"}, docsAllowedHosts)
		} else {
			_ = m.page.Open(context.Background())
		}
	case key.Matches(msg, m.keys.Back):
		return m.handleBack()
	}
	return m, nil
}

// scroll applies a viewport movement and, if the page moved, rolls for llama
// food.
func (m Model) scroll(move func(*viewport.Model)) (Model, tea.Cmd) {
	before := m.viewport.YOffset()
	move(&m.viewport)
	if m.viewport.YOffset() == before {
		return m, nil
	}
	return m, m.forageCmd(llama.ScrollChance)
}

func (m Model) handleBack() (Model, tea.Cmd) {
	if len(m.history) == 0 {
		return m, nil
	}
	last := m.history[len(m.history)-1]
	m.history = m.history[:len(m.history)-1]
	m.keys.Back.SetEnabled(len(m.history) > 0)
	return m.updateWithPage(last.page, last.doc, true, false, &last.yOffset)
}

// View renders the current model state to the terminal.
func (m Model) View() tea.View {
	if !m.ready {
		return tea.NewView("loading...")
	}

	var content string
	switch {
	case m.llamaOpen:
		content = m.llama.View(m.width, max(1, m.height-statusBarHeight-m.helpHeight())) + "\n" + m.status()
		if hv := m.helpView(); hv != "" {
			content += "\n" + hv
		}
	case m.isLanding():
		content = m.landing()
	default:
		content = m.viewport.View() + "\n" + m.status()
		if hv := m.helpView(); hv != "" {
			content += "\n" + hv
		}
	}

	if m.palette.Visible() {
		content = m.palette.View(content, m.width, m.height)
	}

	view := tea.NewView(content)
	view.AltScreen = true
	if m.loading || (m.palette.Visible() && m.palette.Loading()) {
		view.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	switch {
	case m.quitting:
		view.MouseMode = tea.MouseModeNone
	case m.llamaOpen:
		view.MouseMode = tea.MouseModeCellMotion
	case m.isLanding():
		view.MouseMode = tea.MouseModeAllMotion
	default:
		view.MouseMode = tea.MouseModeCellMotion
	}
	switch {
	case m.llamaOpen:
		view.WindowTitle = m.enclosureTitle()
	case m.title != "":
		view.WindowTitle = m.title
	case m.doc != nil:
		view.WindowTitle = m.doc.Title()
	default:
		view.WindowTitle = "stripe docs"
	}
	return view
}

// enclosureTitle labels the llama view, e.g. "Mulan's enclosure".
func (m Model) enclosureTitle() string {
	return m.llamaGame.Name() + "'s enclosure"
}

// activeKeys returns the keymap shown in the help view.
func (m Model) activeKeys() help.KeyMap {
	if m.llamaOpen {
		k := llamaHelpKeys{llama: m.llama.Keys(), help: m.keys.Help, quit: m.keys.Quit}
		// While typing a name, ? and q are text, not shortcuts.
		k.help.SetEnabled(!m.llama.Capturing())
		k.quit.SetEnabled(!m.llama.Capturing())
		return k
	}
	return m.keys
}

// helpView renders the expanded help, or "" when it is collapsed.
func (m Model) helpView() string {
	if !m.help.ShowAll {
		return ""
	}
	return lipgloss.NewStyle().PaddingTop(1).PaddingBottom(1).Render(m.help.View(m.activeKeys()))
}

// helpHeight is the number of lines the expanded help occupies.
func (m Model) helpHeight() int {
	hv := m.helpView()
	if hv == "" {
		return 0
	}
	return strings.Count(hv, "\n") + 1
}

// llamaHelpKeys adds the docs help and quit bindings to the llama's keys.
type llamaHelpKeys struct {
	llama      llama.KeyMap
	help, quit key.Binding
}

func (k llamaHelpKeys) ShortHelp() []key.Binding { return []key.Binding{k.help} }

func (k llamaHelpKeys) FullHelp() [][]key.Binding {
	return append(k.llama.FullHelp(), []key.Binding{k.help, k.quit})
}

func (m Model) viewportHeight() int {
	h := m.height - statusBarHeight
	h -= m.helpHeight()
	return max(1, h)
}

func (m Model) status() string {
	bar := m.styles.Bar
	switch {
	case m.statusMessage != "" && m.statusIsError:
		bar = m.styles.Failure
	case m.statusMessage != "":
		bar = m.styles.Success
	}

	title := m.styles.Brand.Render("Stripe")

	var rightLabel string
	switch {
	case m.llamaOpen:
		rightLabel = "esc back"
	case m.isLanding():
		if m.loading {
			rightLabel = "Loading..."
		} else {
			rightLabel = "/ search • ↵ browse"
		}
	default:
		rightLabel = fmt.Sprintf("%3.f%%", m.viewport.ScrollPercent()*100)
	}
	rightPill := bar.Padding(0, 1).Render(rightLabel)
	helpPill := m.styles.StatusHelp.Render("? help")
	right := rightPill + helpPill

	name := ""
	switch {
	case m.statusMessage != "":
		// Truncate long alerts so the status bar stays on one line.
		room := m.width - lipgloss.Width(title) - lipgloss.Width(right) - 2
		name = bar.Padding(0, 1).Render(ansi.Truncate(m.statusMessage, max(0, room), "…"))
	case m.llamaOpen:
		name = bar.Padding(0, 1).Render(m.enclosureTitle())
	case m.title != "":
		name = bar.Padding(0, 1).Render(m.title)
	}

	left := title + name

	gap := max(0, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	fill := lipgloss.PlaceHorizontal(gap, lipgloss.Left, "",
		lipgloss.WithWhitespaceStyle(bar))

	return left + fill + right
}

// rerenderMsg carries the result of an out-of-band word-wrap re-render.
type rerenderMsg struct {
	doc      *markdown.Document
	rendered markdown.RenderedDocument
	forWidth int
}

// rerenderCmd rebuilds the renderer with an adaptive word-wrap width and
// re-renders the document in a goroutine, returning a rerenderMsg.
func (m Model) rerenderCmd() tea.Cmd {
	width := m.width
	renderWidth := min(width, maxWordWrap)
	opts := append(append([]markdown.RendererOption(nil), m.rendererOpts...), markdown.WithWordWrap(renderWidth))
	doc := m.doc
	return func() tea.Msg {
		r, err := markdown.NewRenderer(opts...)
		if err != nil {
			return nil
		}
		rendered, err := markdown.RenderWithHeadingOffsets(r, doc)
		if err != nil {
			return nil
		}
		return rerenderMsg{doc: doc, rendered: rendered, forWidth: width}
	}
}

func (m Model) fetchPageCmd(dest *url.URL) tea.Cmd {
	client := m.client
	base := m.page.URL
	return func() tea.Msg {
		u := dest
		if !u.IsAbs() {
			if base == nil {
				base = &url.URL{Scheme: "https", Host: docsHost}
			}
			u = base.ResolveReference(u)
		}
		fetched, err := client.FetchPage(context.Background(), u)
		if err != nil {
			return errorStatusMsg("Failed to load page")
		}
		if fetched.URL != nil {
			fetched.URL.Fragment = u.Fragment
		}
		doc, err := markdown.Parse(fetched.Content, markdown.WithRelativeURLs("https://docs.stripe.com"))
		if err != nil {
			return errorStatusMsg("Failed to parse page")
		}
		return pageReadyMsg{
			page: Page{Content: fetched.Content, URL: fetched.URL},
			doc:  doc,
		}
	}
}

// Landing animation

func (m Model) landing() string {
	title := m.styles.LandingTitle.Render("stripe docs")
	subtitle := m.styles.LandingSubtitle.Render("Search, browse, and read Stripe documentation from the terminal")

	bodyHeight := m.height - statusBarHeight
	bodyHeight -= m.helpHeight()
	bodyHeight = max(1, bodyHeight)

	block := lipgloss.JoinVertical(lipgloss.Center, title, subtitle)
	if bodyHeight >= paraHeight+1+lipgloss.Height(block) {
		logo := m.shape.view(m.styles.LandingDotBright, m.styles.LandingDotMid, m.styles.LandingDotDim)
		block = lipgloss.JoinVertical(lipgloss.Center, logo, "", title, subtitle)
	}

	out := lipgloss.Place(m.width, bodyHeight, lipgloss.Center, lipgloss.Center, block)
	out += "\n" + m.status()
	if hv := m.helpView(); hv != "" {
		out += "\n" + hv
	}
	return out
}
