package tmux

import "testing"

func TestPanePositionAccessorsConvertPresentFlagsAndPreserveAbsence(t *testing.T) {
	t.Parallel()

	pane := Pane{formats: formatValues{values: map[string]string{
		"pane_at_top":    "1",
		"pane_at_bottom": "0",
		"pane_at_left":   "1",
		"pane_at_right":  "0",
	}}}
	formats := pane.Formats()
	for _, test := range []struct {
		name string
		get  func() (bool, bool)
		want bool
	}{
		{name: "top", get: formats.PaneAtTop, want: true},
		{name: "bottom", get: formats.PaneAtBottom, want: false},
		{name: "left", get: formats.PaneAtLeft, want: true},
		{name: "right", get: formats.PaneAtRight, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			value, ok := test.get()
			if !ok || value != test.want {
				t.Fatalf("position = (%t, %t), want (%t, true)", value, ok, test.want)
			}
		})
	}

	missing := Pane{}.Formats()
	for name, get := range map[string]func() (bool, bool){
		"top": missing.PaneAtTop, "bottom": missing.PaneAtBottom,
		"left": missing.PaneAtLeft, "right": missing.PaneAtRight,
	} {
		if value, ok := get(); ok || value {
			t.Fatalf("missing %s = (%t, %t), want (false, false)", name, value, ok)
		}
	}
}
