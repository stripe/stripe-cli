package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaultStylesAreDark(t *testing.T) {
	assert.Equal(t, NewStyles(true), DefaultStyles())
	assert.True(t, DefaultStyles().IsDark)
}

func TestNewStylesUsesPaletteForBackground(t *testing.T) {
	dark := NewStyles(true)
	light := NewStyles(false)

	assert.True(t, dark.IsDark)
	assert.False(t, light.IsDark)

	assert.Equal(t, darkPalette.primary, dark.Title.GetForeground())
	assert.Equal(t, lightPalette.primary, light.Title.GetForeground())

	assert.Equal(t, darkPalette.surface, dark.Bar.GetBackground())
	assert.Equal(t, lightPalette.surface, light.Bar.GetBackground())
	assert.Equal(t, lightPalette.text, light.Bar.GetForeground())

	assert.Equal(t, lightPalette.onAccent, light.Brand.GetForeground())
	assert.Equal(t, lightPalette.onAccent, light.Success.GetForeground())

	assert.NotEqual(t, dark.Muted.GetForeground(), light.Muted.GetForeground())
}
