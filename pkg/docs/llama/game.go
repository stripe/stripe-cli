// Package llama implements a small virtual pet that lives inside the docs
// TUI. The llama gets hungry and lonely over time; feed it with food found by
// browsing docs pages, and pet it to keep it happy.
package llama

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxStat = 100.0

	// Decay rates, in points per hour.
	fullnessDecayPerHour  = 4.0
	happinessDecayPerHour = 3.0

	petHappiness = 4.0
	// ActionCooldown is how long the llama needs between pets, and between
	// meals.
	ActionCooldown = 5 * time.Second
	// petSpitStreak is how many pets attempted during the cooldown make the
	// llama spit.
	petSpitStreak = 3
	spitPenalty   = 10.0

	// Chances of finding food when entering a page or scrolling.
	PageChance   = 0.15
	ScrollChance = 0.01
	// forageCooldown is the minimum time between finds, so holding down a
	// scroll key doesn't empty the docs of produce.
	forageCooldown = 15 * time.Second

	// MaxNameLength is the longest name a llama can have, in characters.
	MaxNameLength = 20
	defaultName   = "Llama"

	starterItem  = "hay"
	starterCount = 3
)

// Item is a kind of food the llama can eat.
type Item struct {
	ID   string
	Name string
	// Found is how the item reads in "You found …!".
	Found     string
	Icon      string
	Fullness  float64
	Happiness float64
	// Weight is the relative chance of finding this item on a new page.
	Weight int
}

// Catalog lists every item, in inventory display order.
var Catalog = []Item{
	{ID: "hay", Name: "Hay", Found: "a bale of hay", Icon: "🌾", Fullness: 15, Happiness: 2, Weight: 35},
	{ID: "carrot", Name: "Carrot", Found: "a carrot", Icon: "🥕", Fullness: 10, Happiness: 8, Weight: 22},
	{ID: "apple", Name: "Apple", Found: "an apple", Icon: "🍎", Fullness: 12, Happiness: 10, Weight: 16},
	{ID: "watermelon", Name: "Watermelon", Found: "watermelon slices", Icon: "🍉", Fullness: 8, Happiness: 14, Weight: 12},
	{ID: "corn", Name: "Corn", Found: "an ear of corn", Icon: "🌽", Fullness: 25, Happiness: 4, Weight: 9},
	{ID: "cookie", Name: "Llama cookie", Found: "a llama cookie", Icon: "🍪", Fullness: 5, Happiness: 25, Weight: 4},
	{ID: "blurple", Name: "Blurple berry", Found: "a rare blurple berry", Icon: "🫐", Fullness: 20, Happiness: 40, Weight: 2},
}

// ItemByID returns the catalog item with the given ID.
func ItemByID(id string) (Item, bool) {
	for _, it := range Catalog {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// State is the persisted state of the llama.
type State struct {
	Adopted   bool           `json:"adopted"`
	Name      string         `json:"name,omitempty"`
	Fullness  float64        `json:"fullness"`
	Happiness float64        `json:"happiness"`
	Inventory map[string]int `json:"inventory"`
	Found     int            `json:"found"`
	UpdatedAt time.Time      `json:"updated_at"`
	Fed       int            `json:"fed"`
	Pets      int            `json:"pets"`
}

// Telemetry event names reported through a Reporter.
const (
	EventAdopted   = "Docs Llama Adopted"
	EventFed       = "Docs Llama Fed"        // value: item ID
	EventPetted    = "Docs Llama Petted"     // value: happy, too_soon, or spit
	EventFoodFound = "Docs Llama Food Found" // value: item ID
	EventReleased  = "Docs Llama Released"
)

// Reporter receives a telemetry event name and value. It must not block.
type Reporter func(event, value string)

// Store loads and saves llama state.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// FileStore persists state as JSON at Path.
type FileStore struct {
	Path string
}

// NewFileStore returns a Store backed by the JSON file at path.
func NewFileStore(path string) *FileStore {
	return &FileStore{Path: path}
}

// Load reads state from disk. A missing file yields a zero State.
func (s *FileStore) Load() (State, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("reading llama: %w", err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, fmt.Errorf("parsing llama: %w", err)
	}
	return st, nil
}

// Save writes state to disk atomically.
func (s *FileStore) Save(st State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encoding llama: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return fmt.Errorf("creating llama dir: %w", err)
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("writing llama: %w", err)
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		return fmt.Errorf("writing llama: %w", err)
	}
	return nil
}

// Game holds the llama's live state. It is shared by pointer between the docs
// TUI (which collects food while browsing) and the llama view.
type Game struct {
	state  State
	store  Store
	now    func() time.Time
	rand   func() float64
	report Reporter

	lastFind time.Time

	lastPet    time.Time
	lastFeed   time.Time
	impatience int // pets attempted during the current cooldown
}

// GameOption configures a Game.
type GameOption func(*Game)

// WithStore persists the game with the given store.
func WithStore(s Store) GameOption {
	return func(g *Game) { g.store = s }
}

// WithRand overrides the random source, which returns values in [0, 1).
func WithRand(r func() float64) GameOption {
	return func(g *Game) { g.rand = r }
}

// WithReporter reports gameplay events, e.g. to CLI telemetry.
func WithReporter(r Reporter) GameOption {
	return func(g *Game) { g.report = r }
}

// WithClock overrides the clock, for tests.
func WithClock(now func() time.Time) GameOption {
	return func(g *Game) { g.now = now }
}

// NewGame loads the game from its store (if any) and applies time decay
// since the last save. Load errors start a fresh game.
func NewGame(opts ...GameOption) *Game {
	g := &Game{now: time.Now, rand: rand.Float64}
	for _, opt := range opts {
		opt(g)
	}
	if g.store != nil {
		if st, err := g.store.Load(); err == nil {
			g.state = st
		}
	}
	if g.state.Inventory == nil {
		g.state.Inventory = map[string]int{}
	}
	g.decay()
	return g
}

// Adopted reports whether the user has met the llama. Food is only collected
// once the llama has been adopted, so it stays a secret until discovered.
func (g *Game) Adopted() bool { return g.state.Adopted }

// Adopt marks the llama as met, granting a starter supply of food the first
// time.
func (g *Game) Adopt() {
	g.decay()
	if g.state.Adopted {
		return
	}
	g.state.Adopted = true
	g.state.Fullness = 60
	g.state.Happiness = 60
	g.state.Inventory[starterItem] += starterCount
	g.save()
	g.emit(EventAdopted, "")
}

// Release lets the llama go into the wild. Everything is forgotten: no more
// food is found while browsing, and the next Adopt starts a brand new llama.
func (g *Game) Release() {
	g.state = State{Inventory: map[string]int{}, UpdatedAt: g.now()}
	g.lastPet, g.lastFeed, g.lastFind = time.Time{}, time.Time{}, time.Time{}
	g.impatience = 0
	g.save()
	g.emit(EventReleased, "")
}

// Name returns the llama's name.
func (g *Game) Name() string {
	if g.state.Name == "" {
		return defaultName
	}
	return g.state.Name
}

// Named reports whether the llama has been given a name.
func (g *Game) Named() bool { return g.state.Name != "" }

// SetName names the llama. Surrounding whitespace is trimmed, the name is
// cut to MaxNameLength characters, and a blank name falls back to "Llama".
func (g *Game) SetName(name string) {
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > MaxNameLength {
		name = strings.TrimSpace(string(r[:MaxNameLength]))
	}
	if name == "" {
		name = defaultName
	}
	g.state.Name = name
	g.save()
}

// Fullness returns how fed the llama is, 0–100.
func (g *Game) Fullness() float64 { return g.state.Fullness }

// Happiness returns how happy the llama is, 0–100.
func (g *Game) Happiness() float64 { return g.state.Happiness }

// Count returns how many of the item are in the inventory.
func (g *Game) Count(id string) int { return g.state.Inventory[id] }

// Fed returns how many times the llama has been fed.
func (g *Game) Fed() int { return g.state.Fed }

// Pets returns how many times the llama has been petted.
func (g *Game) Pets() int { return g.state.Pets }

// Found returns how many food items have been found while browsing.
func (g *Game) Found() int { return g.state.Found }

// Tick applies time decay. Call it periodically while the llama is on screen.
func (g *Game) Tick() { g.decay() }

// Forage rolls for food with the given chance, e.g. PageChance on entering a
// page or ScrollChance on scrolling. Nothing is found before the llama has
// been adopted or within the cooldown after the last find.
func (g *Game) Forage(chance float64) (Item, bool) {
	if !g.state.Adopted {
		return Item{}, false
	}
	now := g.now()
	if !g.lastFind.IsZero() && now.Sub(g.lastFind) < forageCooldown {
		return Item{}, false
	}
	if g.rand() >= chance {
		return Item{}, false
	}
	g.lastFind = now
	it := g.pick()
	g.state.Inventory[it.ID]++
	g.state.Found++
	g.save()
	g.emit(EventFoodFound, it.ID)
	return it, true
}

// PetCooldown is how long until the llama can be petted again.
func (g *Game) PetCooldown() time.Duration { return g.cooldown(g.lastPet) }

// FeedCooldown is how long until the llama can eat again.
func (g *Game) FeedCooldown() time.Duration { return g.cooldown(g.lastFeed) }

func (g *Game) cooldown(last time.Time) time.Duration {
	if last.IsZero() {
		return 0
	}
	return max(0, ActionCooldown-g.now().Sub(last))
}

// Feed gives the llama one of the item. It returns false when none are left
// or the llama ate within the last ActionCooldown.
func (g *Game) Feed(id string) bool {
	it, ok := ItemByID(id)
	if !ok || g.state.Inventory[id] <= 0 || g.FeedCooldown() > 0 {
		return false
	}
	g.lastFeed = g.now()
	g.decay()
	g.state.Inventory[id]--
	if g.state.Inventory[id] == 0 {
		delete(g.state.Inventory, id)
	}
	g.state.Fullness = clamp(g.state.Fullness + it.Fullness)
	g.state.Happiness = clamp(g.state.Happiness + it.Happiness)
	g.state.Fed++
	g.save()
	g.emit(EventFed, it.ID)
	return true
}

// PetResult describes how the llama reacted to being petted.
type PetResult int

const (
	// PetHappy means the llama enjoyed it.
	PetHappy PetResult = iota
	// PetTooSoon means the llama was petted during the cooldown and ignored
	// it.
	PetTooSoon
	// PetSpit means the llama was petted too often during the cooldown and
	// spat.
	PetSpit
)

// Pet pets the llama. It only enjoys a pet every ActionCooldown; keep trying
// sooner and it spits.
func (g *Game) Pet() PetResult {
	g.decay()
	if g.PetCooldown() > 0 {
		g.impatience++
		if g.impatience < petSpitStreak {
			g.emit(EventPetted, "too_soon")
			return PetTooSoon
		}
		g.impatience = 0
		g.state.Happiness = clamp(g.state.Happiness - spitPenalty)
		g.save()
		g.emit(EventPetted, "spit")
		return PetSpit
	}
	g.impatience = 0
	g.lastPet = g.now()
	g.state.Pets++
	g.state.Happiness = clamp(g.state.Happiness + petHappiness)
	g.save()
	g.emit(EventPetted, "happy")
	return PetHappy
}

func (g *Game) decay() {
	now := g.now()
	if !g.state.UpdatedAt.IsZero() && g.state.Adopted {
		hours := now.Sub(g.state.UpdatedAt).Hours()
		if hours > 0 {
			g.state.Fullness = clamp(g.state.Fullness - hours*fullnessDecayPerHour)
			// A hungry llama gets sad twice as fast.
			rate := happinessDecayPerHour
			if g.state.Fullness < 20 {
				rate *= 2
			}
			g.state.Happiness = clamp(g.state.Happiness - hours*rate)
		}
	}
	g.state.UpdatedAt = now
}

func (g *Game) emit(event, value string) {
	if g.report != nil {
		g.report(event, value)
	}
}

func (g *Game) save() {
	if g.store != nil {
		_ = g.store.Save(g.state)
	}
}

// Items returns the catalog items currently in the inventory.
func (g *Game) Items() []Item {
	var out []Item
	for _, it := range Catalog {
		if g.state.Inventory[it.ID] > 0 {
			out = append(out, it)
		}
	}
	return out
}

// pick chooses a random item, weighted by rarity.
func (g *Game) pick() Item {
	total := 0
	for _, it := range Catalog {
		total += it.Weight
	}
	n := int(g.rand() * float64(total))
	for _, it := range Catalog {
		if n < it.Weight {
			return it
		}
		n -= it.Weight
	}
	return Catalog[0]
}

func clamp(v float64) float64 {
	return math.Max(0, math.Min(maxStat, v))
}
