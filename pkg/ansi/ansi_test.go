package ansi

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCommand(t *testing.T) {
	// t.Setenv registers restoration of the original values; unset them so
	// CLICOLOR_FORCE="" isn't treated as forcing colors on.
	for _, k := range []string{"CLICOLOR_FORCE", "CLICOLOR"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}

	t.Run("backticks without colors", func(t *testing.T) {
		assert.Equal(t, "`stripe login`", Command("stripe login", &bytes.Buffer{}))
	})

	t.Run("bold with colors", func(t *testing.T) {
		prev := ForceColors
		ForceColors = true
		t.Cleanup(func() { ForceColors = prev })

		assert.Equal(t, "\x1b[1mstripe login\x1b[0m", Command("stripe login", &bytes.Buffer{}))
	})

	t.Run("disabled colors win", func(t *testing.T) {
		prevForce, prevDisable := ForceColors, DisableColors
		ForceColors, DisableColors = true, true
		t.Cleanup(func() { ForceColors, DisableColors = prevForce, prevDisable })

		assert.Equal(t, "`stripe login`", Command("stripe login", &bytes.Buffer{}))
	})
}
