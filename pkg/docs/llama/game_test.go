package llama

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func fixedRand(v float64) func() float64 { return func() float64 { return v } }
func newTestGame(c *clock, opts ...GameOption) *Game {
	return NewGame(append([]GameOption{WithClock(c.now), WithRand(fixedRand(0))}, opts...)...)
}

func TestForage_RequiresAdoption(t *testing.T) {
	g := newTestGame(&clock{t: time.Unix(0, 0)})
	_, ok := g.Forage(PageChance)
	assert.False(t, ok)

	g.Adopt()
	it, ok := g.Forage(PageChance)
	require.True(t, ok)
	assert.Equal(t, "hay", it.ID)
	assert.Equal(t, starterCount+1, g.Count("hay"))
	assert.Equal(t, 1, g.Found())
}

func TestForage_RespectsChance(t *testing.T) {
	g := NewGame(WithRand(fixedRand(0.5)))
	g.Adopt()
	_, ok := g.Forage(ScrollChance)
	assert.False(t, ok)
	_, ok = g.Forage(1)
	assert.True(t, ok)
}

func TestForage_Cooldown(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c)
	g.Adopt()
	_, ok := g.Forage(1)
	require.True(t, ok)
	_, ok = g.Forage(1)
	assert.False(t, ok, "within cooldown")
	c.advance(forageCooldown)
	_, ok = g.Forage(1)
	assert.True(t, ok)
}

func TestPick_Weighted(t *testing.T) {
	g := NewGame(WithRand(fixedRand(0.9999)))
	assert.Equal(t, "blurple", g.pick().ID)
}

func TestFeed(t *testing.T) {
	g := newTestGame(&clock{t: time.Unix(0, 0)})
	assert.False(t, g.Feed("hay"), "nothing to feed before adoption")
	g.Adopt()
	before := g.Fullness()
	require.True(t, g.Feed("hay"))
	assert.InDelta(t, before+15, g.Fullness(), 0.001)
	assert.Equal(t, starterCount-1, g.Count("hay"))
	assert.False(t, g.Feed("unknown"))
}

func TestPet_Cooldown(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c)
	g.Adopt()
	assert.Equal(t, PetHappy, g.Pet())
	assert.Equal(t, ActionCooldown, g.PetCooldown())

	c.advance(time.Second)
	assert.Equal(t, PetTooSoon, g.Pet())
	assert.Equal(t, 1, g.Pets(), "a pet during the cooldown doesn't count")

	c.advance(ActionCooldown)
	assert.Zero(t, g.PetCooldown())
	assert.Equal(t, PetHappy, g.Pet())
}

func TestPet_SpitsWhenImpatient(t *testing.T) {
	g := newTestGame(&clock{t: time.Unix(0, 0)})
	g.Adopt()
	g.Pet()
	happy := g.Happiness()
	for i := 1; i < petSpitStreak; i++ {
		assert.Equal(t, PetTooSoon, g.Pet())
	}
	assert.Equal(t, PetSpit, g.Pet())
	assert.InDelta(t, happy-spitPenalty, g.Happiness(), 0.001)
}

func TestFeed_Cooldown(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c)
	g.Adopt()
	require.True(t, g.Feed("hay"))
	assert.False(t, g.Feed("hay"), "still chewing")
	assert.Equal(t, starterCount-1, g.Count("hay"))
	c.advance(ActionCooldown)
	assert.True(t, g.Feed("hay"))
}

func TestDecay(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c)
	g.Adopt()
	c.advance(5 * time.Hour)
	g.Tick()
	assert.InDelta(t, 60-5*fullnessDecayPerHour, g.Fullness(), 0.001)
	assert.InDelta(t, 60-5*happinessDecayPerHour, g.Happiness(), 0.001)
}

func TestFileStore_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docs", "llama.json")
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c, WithStore(NewFileStore(path)))
	g.Adopt()
	_, _ = g.Forage(1)

	loaded := newTestGame(c, WithStore(NewFileStore(path)))
	assert.True(t, loaded.Adopted())
	assert.Equal(t, starterCount+1, loaded.Count("hay"))
	assert.Equal(t, 1, loaded.Found())
}

func TestFileStore_Missing(t *testing.T) {
	st, err := NewFileStore(filepath.Join(t.TempDir(), "nope.json")).Load()
	require.NoError(t, err)
	assert.False(t, st.Adopted)
}

func TestArtRowsAreUniformWidth(t *testing.T) {
	for i, row := range art {
		assert.Len(t, []rune(row), artWidth, "row %d", i)
	}
}

func TestSetName(t *testing.T) {
	g := NewGame()
	assert.False(t, g.Named())
	assert.Equal(t, "Llama", g.Name())

	g.SetName("  Fuzzy   Pants  ")
	assert.Equal(t, "Fuzzy Pants", g.Name())

	g.SetName("   ")
	assert.Equal(t, "Llama", g.Name())
	assert.True(t, g.Named())

	g.SetName("Abcdefghijklmnopqrstuvwxyz")
	assert.Len(t, []rune(g.Name()), MaxNameLength)
}

func TestRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "llama.json")
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c, WithStore(NewFileStore(path)))
	g.Adopt()
	g.SetName("Mulan")
	g.Pet()
	_, _ = g.Forage(1)

	g.Release()
	assert.False(t, g.Adopted())
	assert.False(t, g.Named())
	assert.Empty(t, g.Items())
	assert.Zero(t, g.PetCooldown())
	_, ok := g.Forage(1)
	assert.False(t, ok, "no food once released")

	// Released state is saved.
	loaded := newTestGame(c, WithStore(NewFileStore(path)))
	assert.False(t, loaded.Adopted())

	// A new llama starts fresh.
	loaded.Adopt()
	assert.Equal(t, starterCount, loaded.Count("hay"))
	assert.Zero(t, loaded.Pets())
}

func TestReporter(t *testing.T) {
	type event struct{ name, value string }
	var got []event
	c := &clock{t: time.Unix(0, 0)}
	g := newTestGame(c, WithReporter(func(name, value string) {
		got = append(got, event{name, value})
	}))

	g.Adopt()
	g.Adopt() // already adopted: not reported again
	g.SetName("Mulan")
	g.Feed("hay")
	g.Pet()
	g.Pet() // too soon
	_, _ = g.Forage(1)
	g.Release()

	assert.Equal(t, []event{
		{EventAdopted, ""},
		{EventFed, "hay"},
		{EventPetted, "happy"},
		{EventPetted, "too_soon"},
		{EventFoodFound, "hay"},
		{EventReleased, ""},
	}, got)
}
