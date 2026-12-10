package palette

import (
	"reflect"
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textinput"
)

func TestWithDarkBackground(t *testing.T) {
	for _, isDark := range []bool{true, false} {
		m := New(WithDarkBackground(isDark))
		if !reflect.DeepEqual(m.help.Styles, help.DefaultStyles(isDark)) {
			t.Errorf("isDark=%v: help styles not applied", isDark)
		}
		if !reflect.DeepEqual(m.input.Styles(), textinput.DefaultStyles(isDark)) {
			t.Errorf("isDark=%v: textinput styles not applied", isDark)
		}
	}
}
