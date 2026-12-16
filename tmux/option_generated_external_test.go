package tmux_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/libtmux/libtmux-go/tmux"
)

type serverOptionSignatures interface {
	Backspace() tmux.OptionValue[string]
	BufferLimit() tmux.OptionValue[int64]
	CommandAlias() tmux.OptionValue[tmux.SparseArray[string]]
	ExitEmpty() tmux.OptionValue[bool]
}

type sessionOptionSignatures interface {
	DestroyUnattached() tmux.OptionValue[tmux.DestroyUnattached]
	Mouse() tmux.OptionValue[bool]
	StatusFormat() tmux.OptionValue[tmux.SparseArray[string]]
	UpdateEnvironment() tmux.OptionValue[tmux.SparseArray[string]]
}

type windowOptionSignatures interface {
	AggressiveResize() tmux.OptionValue[bool]
	AllowPassthrough() tmux.OptionValue[tmux.AllowPassthrough]
	MonitorSilence() tmux.OptionValue[int64]
	PaneColours() tmux.OptionValue[tmux.SparseArray[string]]
	WindowStatusStyle() tmux.OptionValue[string]
	XTermKeys() tmux.OptionValue[bool]
}

type paneOptionSignatures interface {
	AllowPassthrough() tmux.OptionValue[tmux.AllowPassthrough]
	CursorColour() tmux.OptionValue[string]
	PaneColours() tmux.OptionValue[tmux.SparseArray[string]]
	SynchronizePanes() tmux.OptionValue[bool]
}

type scalarOptionSetterSignatures interface {
	SetMouse(context.Context, bool) error
	SetStatus(context.Context, tmux.Status) error
}

type windowScalarOptionSetterSignatures interface {
	SetPaneBorderStatus(context.Context, tmux.PaneBorderStatus) error
	SetMonitorSilence(context.Context, int64) error
	SetPaneBorderFormat(context.Context, string) error
}

type paneScalarOptionSetterSignatures interface {
	SetAllowPassthrough(context.Context, tmux.AllowPassthrough) error
}

type serverScalarOptionSetterSignatures interface {
	SetBufferLimit(context.Context, int64) error
	SetClipboard(context.Context, tmux.SetClipboard) error
}

type globalSessionScalarOptionSetterSignatures interface {
	SetTitles(context.Context, bool) error
	SetTitlesString(context.Context, string) error
}

type globalWindowScalarOptionSetterSignatures interface {
	SetPaneBorderStatus(context.Context, tmux.PaneBorderStatus) error
}

type serverArrayOptionSetterSignatures interface {
	SetCodepointWidths(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
	SetCommandAlias(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
	SetTerminalFeatures(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
	SetTerminalOverrides(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
	SetUserKeys(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
}

type sessionArrayOptionSetterSignatures interface {
	SetStatusFormat(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
	SetUpdateEnvironment(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
}

type windowArrayOptionSetterSignatures interface {
	SetPaneColours(context.Context, tmux.SparseArray[string]) (tmux.SetArrayResult, error)
}

type serverHookSignatures interface {
	AfterBindKey() tmux.OptionValue[tmux.SparseArray[string]]
	WindowLinked() tmux.OptionValue[tmux.SparseArray[string]]
}

type sessionHookSignatures interface {
	AfterBindKey() tmux.OptionValue[tmux.SparseArray[string]]
	WindowLinked() tmux.OptionValue[tmux.SparseArray[string]]
}

type windowHookSignatures interface {
	PaneDied() tmux.OptionValue[tmux.SparseArray[string]]
	WindowResized() tmux.OptionValue[tmux.SparseArray[string]]
}

type paneHookSignatures interface {
	PaneDied() tmux.OptionValue[tmux.SparseArray[string]]
}

type choiceValue interface {
	String() string
	Valid() bool
}

var (
	_ serverOptionSignatures                    = tmux.ServerOptionValues{}
	_ sessionOptionSignatures                   = tmux.SessionOptionValues{}
	_ windowOptionSignatures                    = tmux.WindowOptionValues{}
	_ paneOptionSignatures                      = tmux.PaneOptionValues{}
	_ serverHookSignatures                      = tmux.ServerHookValues{}
	_ sessionHookSignatures                     = tmux.SessionHookValues{}
	_ windowHookSignatures                      = tmux.WindowHookValues{}
	_ paneHookSignatures                        = tmux.PaneHookValues{}
	_ scalarOptionSetterSignatures              = tmux.SessionOptionEditor{}
	_ windowScalarOptionSetterSignatures        = tmux.WindowOptionEditor{}
	_ paneScalarOptionSetterSignatures          = tmux.PaneOptionEditor{}
	_ serverScalarOptionSetterSignatures        = tmux.ServerOptionEditor{}
	_ globalSessionScalarOptionSetterSignatures = tmux.SessionOptionEditor{}
	_ globalWindowScalarOptionSetterSignatures  = tmux.WindowOptionEditor{}
	_ serverArrayOptionSetterSignatures         = tmux.ServerOptionEditor{}
	_ sessionArrayOptionSetterSignatures        = tmux.SessionOptionEditor{}
	_ windowArrayOptionSetterSignatures         = tmux.WindowOptionEditor{}
	_ windowArrayOptionSetterSignatures         = tmux.PaneOptionEditor{}
	_ choiceValue                               = tmux.ActivityAction("")
	_ choiceValue                               = tmux.AllowPassthrough("")
	_ choiceValue                               = tmux.BellAction("")
	_ choiceValue                               = tmux.ClockModeStyle("")
	_ choiceValue                               = tmux.CopyModeLineNumbers("")
	_ choiceValue                               = tmux.CursorStyle("")
	_ choiceValue                               = tmux.DestroyUnattached("")
	_ choiceValue                               = tmux.DetachOnDestroy("")
	_ choiceValue                               = tmux.ExtendedKeys("")
	_ choiceValue                               = tmux.ExtendedKeysFormat("")
	_ choiceValue                               = tmux.GetClipboard("")
	_ choiceValue                               = tmux.MenuBorderLines("")
	_ choiceValue                               = tmux.MessageLine("")
	_ choiceValue                               = tmux.ModeKeys("")
	_ choiceValue                               = tmux.PaneBorderIndicators("")
	_ choiceValue                               = tmux.PaneBorderLines("")
	_ choiceValue                               = tmux.PaneBorderStatus("")
	_ choiceValue                               = tmux.PaneScrollbars("")
	_ choiceValue                               = tmux.PaneScrollbarsPosition("")
	_ choiceValue                               = tmux.PopupBorderLines("")
	_ choiceValue                               = tmux.PromptCommandCursorStyle("")
	_ choiceValue                               = tmux.PromptCursorStyle("")
	_ choiceValue                               = tmux.RemainOnExit("")
	_ choiceValue                               = tmux.SetClipboard("")
	_ choiceValue                               = tmux.SilenceAction("")
	_ choiceValue                               = tmux.Status("")
	_ choiceValue                               = tmux.StatusJustify("")
	_ choiceValue                               = tmux.StatusKeys("")
	_ choiceValue                               = tmux.StatusPosition("")
	_ choiceValue                               = tmux.VisualActivity("")
	_ choiceValue                               = tmux.VisualBell("")
	_ choiceValue                               = tmux.VisualSilence("")
	_ choiceValue                               = tmux.WindowSize("")
)

var allChoiceConstants = []any{
	tmux.ActivityActionNone, tmux.ActivityActionAny, tmux.ActivityActionCurrent, tmux.ActivityActionOther,
	tmux.AllowPassthroughOff, tmux.AllowPassthroughOn, tmux.AllowPassthroughAll,
	tmux.BellActionNone, tmux.BellActionAny, tmux.BellActionCurrent, tmux.BellActionOther,
	tmux.ClockModeStyle12, tmux.ClockModeStyle24, tmux.ClockModeStyle12WithSeconds, tmux.ClockModeStyle24WithSeconds,
	tmux.CopyModeLineNumbersOff, tmux.CopyModeLineNumbersDefault, tmux.CopyModeLineNumbersAbsolute,
	tmux.CopyModeLineNumbersRelative, tmux.CopyModeLineNumbersHybrid,
	tmux.CursorStyleDefault, tmux.CursorStyleBlinkingBlock, tmux.CursorStyleBlock,
	tmux.CursorStyleBlinkingUnderline, tmux.CursorStyleUnderline, tmux.CursorStyleBlinkingBar, tmux.CursorStyleBar,
	tmux.DestroyUnattachedOff, tmux.DestroyUnattachedOn, tmux.DestroyUnattachedKeepLast, tmux.DestroyUnattachedKeepGroup,
	tmux.DetachOnDestroyOff, tmux.DetachOnDestroyOn, tmux.DetachOnDestroyNoDetached,
	tmux.DetachOnDestroyPrevious, tmux.DetachOnDestroyNext,
	tmux.ExtendedKeysOff, tmux.ExtendedKeysOn, tmux.ExtendedKeysAlways,
	tmux.ExtendedKeysFormatCSIU, tmux.ExtendedKeysFormatXTerm,
	tmux.GetClipboardOff, tmux.GetClipboardBuffer, tmux.GetClipboardRequest, tmux.GetClipboardBoth,
	tmux.MenuBorderLinesSingle, tmux.MenuBorderLinesDouble, tmux.MenuBorderLinesHeavy,
	tmux.MenuBorderLinesSimple, tmux.MenuBorderLinesRounded, tmux.MenuBorderLinesPadded, tmux.MenuBorderLinesNone,
	tmux.MessageLine0, tmux.MessageLine1, tmux.MessageLine2, tmux.MessageLine3, tmux.MessageLine4,
	tmux.ModeKeysEmacs, tmux.ModeKeysVi,
	tmux.PaneBorderIndicatorsOff, tmux.PaneBorderIndicatorsColour,
	tmux.PaneBorderIndicatorsArrows, tmux.PaneBorderIndicatorsBoth,
	tmux.PaneBorderLinesSingle, tmux.PaneBorderLinesDouble, tmux.PaneBorderLinesHeavy,
	tmux.PaneBorderLinesSimple, tmux.PaneBorderLinesNumber, tmux.PaneBorderLinesSpaces, tmux.PaneBorderLinesNone,
	tmux.PaneBorderStatusOff, tmux.PaneBorderStatusTop, tmux.PaneBorderStatusBottom,
	tmux.PaneBorderStatusTopFloating, tmux.PaneBorderStatusBottomFloating,
	tmux.PaneScrollbarsOff, tmux.PaneScrollbarsModal, tmux.PaneScrollbarsOn, tmux.PaneScrollbarsAutoHide,
	tmux.PaneScrollbarsPositionRight, tmux.PaneScrollbarsPositionLeft,
	tmux.PopupBorderLinesSingle, tmux.PopupBorderLinesDouble, tmux.PopupBorderLinesHeavy,
	tmux.PopupBorderLinesSimple, tmux.PopupBorderLinesRounded, tmux.PopupBorderLinesPadded, tmux.PopupBorderLinesNone,
	tmux.PromptCommandCursorStyleDefault, tmux.PromptCommandCursorStyleBlinkingBlock,
	tmux.PromptCommandCursorStyleBlock, tmux.PromptCommandCursorStyleBlinkingUnderline,
	tmux.PromptCommandCursorStyleUnderline, tmux.PromptCommandCursorStyleBlinkingBar,
	tmux.PromptCommandCursorStyleBar,
	tmux.PromptCursorStyleDefault, tmux.PromptCursorStyleBlinkingBlock, tmux.PromptCursorStyleBlock,
	tmux.PromptCursorStyleBlinkingUnderline, tmux.PromptCursorStyleUnderline,
	tmux.PromptCursorStyleBlinkingBar, tmux.PromptCursorStyleBar,
	tmux.RemainOnExitOff, tmux.RemainOnExitOn, tmux.RemainOnExitFailed, tmux.RemainOnExitKey, tmux.RemainOnExitFailedKey,
	tmux.SetClipboardOff, tmux.SetClipboardExternal, tmux.SetClipboardOn,
	tmux.SilenceActionNone, tmux.SilenceActionAny, tmux.SilenceActionCurrent, tmux.SilenceActionOther,
	tmux.StatusOff, tmux.StatusOn, tmux.Status2, tmux.Status3, tmux.Status4, tmux.Status5,
	tmux.StatusJustifyLeft, tmux.StatusJustifyCentre, tmux.StatusJustifyRight, tmux.StatusJustifyAbsoluteCentre,
	tmux.StatusKeysEmacs, tmux.StatusKeysVi, tmux.StatusPositionTop, tmux.StatusPositionBottom,
	tmux.ThemeDetect, tmux.ThemeTerminal, tmux.ThemeLight, tmux.ThemeDark,
	tmux.VisualActivityOff, tmux.VisualActivityOn, tmux.VisualActivityBoth,
	tmux.VisualBellOff, tmux.VisualBellOn, tmux.VisualBellBoth,
	tmux.VisualSilenceOff, tmux.VisualSilenceOn, tmux.VisualSilenceBoth,
	tmux.WindowSizeLargest, tmux.WindowSizeSmallest, tmux.WindowSizeManual, tmux.WindowSizeLatest,
}

func TestAllChoiceConstantsCompileExternally(t *testing.T) {
	t.Parallel()
	if got := len(allChoiceConstants); got != 145 {
		t.Fatalf("choice constants = %d, want 145", got)
	}
	for _, constant := range allChoiceConstants {
		value, ok := constant.(choiceValue)
		if !ok || !value.Valid() || value.String() == "" {
			t.Fatalf("choice constant = %#v, want nonempty valid choice", constant)
		}
	}
	zeroValues := []choiceValue{
		tmux.ActivityAction(""), tmux.AllowPassthrough(""), tmux.BellAction(""),
		tmux.ClockModeStyle(""), tmux.CopyModeLineNumbers(""), tmux.CursorStyle(""),
		tmux.DestroyUnattached(""), tmux.DetachOnDestroy(""), tmux.ExtendedKeys(""),
		tmux.ExtendedKeysFormat(""), tmux.GetClipboard(""), tmux.MenuBorderLines(""),
		tmux.MessageLine(""), tmux.ModeKeys(""), tmux.PaneBorderIndicators(""),
		tmux.PaneBorderLines(""), tmux.PaneBorderStatus(""), tmux.PaneScrollbars(""),
		tmux.PaneScrollbarsPosition(""), tmux.PopupBorderLines(""),
		tmux.PromptCommandCursorStyle(""), tmux.PromptCursorStyle(""),
		tmux.RemainOnExit(""), tmux.SetClipboard(""), tmux.SilenceAction(""),
		tmux.Status(""), tmux.StatusJustify(""), tmux.StatusKeys(""),
		tmux.StatusPosition(""), tmux.Theme(""), tmux.VisualActivity(""), tmux.VisualBell(""),
		tmux.VisualSilence(""), tmux.WindowSize(""),
	}
	for _, value := range zeroValues {
		if value.Valid() || value.String() != "" {
			t.Fatalf("zero choice = %#v, want empty invalid value", value)
		}
	}
}

func TestTypedOptionSettersExcludeWrongScopesAndAliases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		receiver any
		methods  []string
	}{
		{receiver: tmux.ServerOptionEditor{}, methods: []string{
			"SetMouse", "SetPaneBorderStatus", "SetStatusFormat", "SetSetClipboard",
		}},
		{receiver: tmux.SessionOptionEditor{}, methods: []string{
			"SetBufferLimit", "SetCommandAlias", "SetPaneColours",
			"SetSetTitles", "SetSetTitlesString",
		}},
		{receiver: tmux.WindowOptionEditor{}, methods: []string{"SetMouse", "SetCommandAlias", "SetClockModeColor"}},
		{receiver: tmux.PaneOptionEditor{}, methods: []string{"SetMouse", "SetStatusFormat", "SetCursorColor"}},
	}
	for _, test := range tests {
		receiver := reflect.TypeOf(test.receiver)
		for _, method := range test.methods {
			if _, found := receiver.MethodByName(method); found {
				t.Errorf("%s unexpectedly exposes %s", receiver.Name(), method)
			}
		}
	}

	for _, model := range []any{
		tmux.Server{},
		tmux.Session{},
		tmux.Window{},
		tmux.Pane{},
		tmux.GlobalSessionScope{},
		tmux.GlobalWindowScope{},
	} {
		receiver := reflect.TypeOf(model)
		for method := range receiver.Methods() {
			name := method.Name
			switch name {
			case "SetOption", "SetEnvironment", "SetBuffer", "SetHook", "SetHooks", "SetWidth", "SetHeight", "SetTitle":
				continue
			}
			if len(name) > 3 && name[:3] == "Set" {
				t.Errorf("%s unexpectedly retains generated setter %s", receiver.Name(), name)
			}
		}
	}
}

func TestSetArrayResultExposesOnlyConfirmedProgress(t *testing.T) {
	t.Parallel()

	typeOf := reflect.TypeFor[tmux.SetArrayResult]()
	if typeOf.NumField() != 2 || typeOf.Field(0).Name != "Replaced" ||
		typeOf.Field(0).Type.Kind() != reflect.Bool ||
		typeOf.Field(1).Name != "AppliedIndices" ||
		typeOf.Field(1).Type != reflect.TypeFor[[]int]() {
		t.Fatalf("SetArrayResult fields = %#v, want bool Replaced and []int AppliedIndices", reflect.VisibleFields(typeOf))
	}
}

func TestOptionValueErrorExposesOnlySafeOptionName(t *testing.T) {
	t.Parallel()

	typeOf := reflect.TypeFor[tmux.OptionValueError]()
	if typeOf.NumField() != 1 || typeOf.Field(0).Name != "Name" ||
		typeOf.Field(0).Type.Kind() != reflect.String {
		t.Fatalf("OptionValueError fields = %#v, want only string Name", reflect.VisibleFields(typeOf))
	}
}

func TestGeneratedOptionAndHookMethodCounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value any
		want  int
	}{
		{name: "server options", value: tmux.ServerOptionValues{}, want: 50},
		{name: "session options", value: tmux.SessionOptionValues{}, want: 55},
		{name: "window options", value: tmux.WindowOptionValues{}, want: 84},
		{name: "pane options", value: tmux.PaneOptionValues{}, want: 22},
		{name: "server option editor", value: tmux.ServerOptionEditor{}, want: 47},
		{name: "session option editor", value: tmux.SessionOptionEditor{}, want: 55},
		{name: "window option editor", value: tmux.WindowOptionEditor{}, want: 84},
		{name: "pane option editor", value: tmux.PaneOptionEditor{}, want: 22},
		{name: "server hooks", value: tmux.ServerHookValues{}, want: 63},
		{name: "session hooks", value: tmux.SessionHookValues{}, want: 63},
		{name: "window hooks", value: tmux.WindowHookValues{}, want: 27},
		{name: "pane hooks", value: tmux.PaneHookValues{}, want: 19},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := reflect.TypeOf(test.value).NumMethod(); got != test.want {
				t.Fatalf("method count = %d, want %d", got, test.want)
			}
		})
	}
}
