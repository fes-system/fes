package input

import (
	"context"
	"errors"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

type portWrite struct {
	id         string
	generation uint64
	port       uint8
	buttons    uint16
	keypad     uint16
}

type portsLifecycleControl struct {
	*barrierPackageControl
	fault  bool
	idle   bool
	writes []misterruntime.ControllerRequest
}

func (c *portsLifecycleControl) SetController(_ context.Context, r misterruntime.ControllerRequest) (misterruntime.Protocol2Response, error) {
	c.writes = append(c.writes, r)
	if c.fault {
		return misterruntime.Protocol2Response{}, errors.New("runtime input failed")
	}
	return misterruntime.Protocol2Response{OK: true}, nil
}
func (c *portsLifecycleControl) Protocol2Status(context.Context) (misterruntime.Protocol2Response, error) {
	if c.idle {
		return misterruntime.Protocol2Response{OK: true, State: "idle"}, nil
	}
	return misterruntime.Protocol2Response{State: "failed"}, nil
}

func TestTargetControllerPortsStopHeldBothAndRecoveryAttach(t *testing.T) {
	control := &portsLifecycleControl{barrierPackageControl: &barrierPackageControl{}}
	runtime := misterruntime.NewRuntime(control, "", 0, 0)
	sink := &controllerPortsSink{fallback: &recordingSink{}}
	controller := newTargetControllerWithSink("127.0.0.1:0", sink)
	controller.ports = sink
	generation := uint64(1)
	controller.ConfigureControllerPorts(func(context.Context) (*ControllerBinding, error) {
		return &ControllerBinding{PackageID: "pkg", Generation: generation}, nil
	}, func(ctx context.Context, id string, gen uint64, port uint8, buttons, keypad uint16) error {
		return runtime.SetController(ctx, misterruntime.ControllerRequest{PackageID: id, Generation: gen, Port: port, Buttons: buttons, Keypad: keypad})
	})
	t.Cleanup(func() { control.fault = false; _ = controller.Close() })
	spec := Spec{Session: 1, Token: []byte("0123456789abcdef"), Core: "fes.coleco"}
	if err := controller.Attach(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	for port := uint8(0); port < 2; port++ {
		if err := sink.Apply(protocol.InputFrame{Player: port, Device: 1, Kind: 1, Action: 1, Code: 104}); err != nil {
			t.Fatal(err)
		}
	}
	if err := controller.Detach(context.Background(), spec.Session); err != nil {
		t.Fatal(err)
	}
	if len(control.writes) != 4 || control.writes[2].Buttons != 0 || control.writes[3].Buttons != 0 || control.writes[2].Port != 0 || control.writes[3].Port != 1 {
		t.Fatalf("stop held both %+v", control.writes)
	}
	spec.Session = 2
	if err := controller.Attach(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := sink.Apply(protocol.InputFrame{Device: 1, Kind: 1, Action: 1, Code: 104}); err != nil {
		t.Fatal(err)
	}
	control.fault = true
	if err := controller.Detach(context.Background(), spec.Session); err == nil {
		t.Fatal("neutralization failure lost")
	}
	spec.Session = 3
	if err := controller.Attach(context.Background(), spec); err == nil {
		t.Fatal("faulted generation rebound")
	}
	// Explicit runtime Stop has now proven idle; the old generation can retire.
	control.idle = true
	generation = 2
	if err := controller.Attach(context.Background(), spec); err != nil {
		t.Fatalf("attach after recovered Stop: %v", err)
	}
	control.fault = false
	control.idle = false
	if err := sink.Apply(protocol.InputFrame{Device: 1, Kind: 1, Action: 1, Code: 105}); err != nil {
		t.Fatal(err)
	}
	last := control.writes[len(control.writes)-1]
	if last.Generation != 2 || last.Buttons != 32 {
		t.Fatalf("replacement %+v", last)
	}
}

func TestControllerPortsIndependentMasksOverlapAndRelease(t *testing.T) {
	var writes []portWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		return nil
	}}
	if err := sink.bind(&ControllerBinding{PackageID: "package", Generation: 7, Keypad: true}); err != nil {
		t.Fatal(err)
	}
	apply := func(port uint8, kind remoteinput.Kind, code remoteinput.Code, action remoteinput.Action, value int32) {
		t.Helper()
		if err := sink.Apply(protocol.InputFrame{Player: port, Device: 1, Kind: uint8(kind), Code: uint16(code), Action: uint8(action), Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	apply(0, remoteinput.KindButton, remoteinput.ButtonA, remoteinput.ActionPress, 0)
	apply(1, remoteinput.KindButton, remoteinput.ButtonA, remoteinput.ActionPress, 0)
	apply(0, remoteinput.KindButton, remoteinput.ButtonA, remoteinput.ActionRelease, 0)
	apply(1, remoteinput.KindAxis, remoteinput.AxisLeftX, remoteinput.ActionAbsolute, 32767)
	apply(1, remoteinput.KindButton, remoteinput.ButtonDPadRight, remoteinput.ActionPress, 0)
	apply(1, remoteinput.KindAxis, remoteinput.AxisLeftX, remoteinput.ActionAbsolute, 0)
	apply(1, remoteinput.KindButton, remoteinput.KeypadHash, remoteinput.ActionPress, 0)
	wantButtons := []uint16{16, 16, 0, 24, 24, 24, 24}
	for i, want := range wantButtons {
		if writes[i].buttons != want || writes[i].id != "package" || writes[i].generation != 7 {
			t.Fatalf("write %d=%+v", i, writes[i])
		}
	}
	if writes[6].keypad != 2048 || writes[6].port != 1 {
		t.Fatalf("keypad %+v", writes[6])
	}
	if err := sink.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 8 || writes[7].port != 1 || writes[7].buttons != 0 || writes[7].keypad != 0 {
		t.Fatalf("release %+v", writes)
	}
	if err := sink.bind(&ControllerBinding{PackageID: "next", Generation: 8}); err != nil {
		t.Fatal(err)
	}
	apply(0, remoteinput.KindButton, remoteinput.ButtonB, remoteinput.ActionPress, 0)
	if writes[8] != (portWrite{"next", 8, 0, 32, 0}) {
		t.Fatalf("new generation %+v", writes[8])
	}
}

func TestControllerPortsDreamcastFaceButtons(t *testing.T) {
	var writes []portWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		return nil
	}}
	if err := sink.bind(&ControllerBinding{PackageID: "dreamcast", Generation: 3, XY: true}); err != nil {
		t.Fatal(err)
	}
	for _, code := range []remoteinput.Code{remoteinput.ButtonC, remoteinput.ButtonL, remoteinput.ButtonR} {
		if err := sink.Apply(protocol.InputFrame{Device: 1, Kind: 1, Action: 1, Code: uint16(code)}); err == nil || len(writes) != 0 {
			t.Fatalf("unexpected Dreamcast control %d: %v %+v", code, err, writes)
		}
	}
	for i, step := range []struct {
		code   remoteinput.Code
		action uint8
		want   uint16
	}{
		{remoteinput.ButtonA, 1, 0x010},
		{remoteinput.ButtonX, 1, 0x110},
		{remoteinput.ButtonY, 1, 0x310},
		{remoteinput.ButtonX, 0, 0x210},
		{remoteinput.ButtonY, 0, 0x010},
		{remoteinput.ButtonA, 0, 0},
	} {
		if err := sink.Apply(protocol.InputFrame{Device: 1, Kind: 1, Action: step.action, Code: uint16(step.code)}); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if len(writes) != i+1 || writes[i] != (portWrite{"dreamcast", 3, 0, step.want, 0}) {
			t.Fatalf("step %d: writes %+v", i, writes)
		}
	}
}

func TestControllerPortsTwelveButtonPads(t *testing.T) {
	var writes []portWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		return nil
	}}
	apply := func(port uint8, code remoteinput.Code, action remoteinput.Action) error {
		return sink.Apply(protocol.InputFrame{Player: port, Device: 1, Kind: 1, Action: uint8(action), Code: uint16(code)})
	}
	if err := sink.bind(&ControllerBinding{PackageID: "eight", Generation: 1}); err != nil {
		t.Fatal(err)
	}
	for _, code := range []remoteinput.Code{remoteinput.ButtonX, remoteinput.ButtonY, remoteinput.ButtonL, remoteinput.ButtonR} {
		if err := apply(0, code, remoteinput.ActionPress); err == nil || len(writes) != 0 {
			t.Fatalf("an eight-button pad took %d: %v %+v", code, err, writes)
		}
	}
	ds := &ControllerBinding{PackageID: "twelve", Generation: 2, XY: true, Shoulders: true}
	sink.setObservation(CoreObservation{Active: true, CoreID: protocol.NDSCore, Generation: ds.Generation, PackageID: ds.PackageID, Binding: ds})
	if err := sink.bind(ds); err != nil {
		t.Fatal(err)
	}
	// Both DS ports can hold all twelve bits. Keep port 0 held while
	// populating port 1, then clear the buttons independently.
	codes := [...]remoteinput.Code{
		remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadRight,
		remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonSelect, remoteinput.ButtonStart,
		remoteinput.ButtonX, remoteinput.ButtonY, remoteinput.ButtonL, remoteinput.ButtonR,
	}
	for _, action := range []remoteinput.Action{remoteinput.ActionPress, remoteinput.ActionRelease} {
		for port := uint8(0); port < 2; port++ {
			for bit, code := range codes {
				want := uint16(1<<(bit+1)) - 1
				if action == remoteinput.ActionRelease {
					want ^= 0xfff
				}
				before := len(writes)
				if err := apply(port, code, action); err != nil {
					t.Fatal(err)
				}
				if len(writes) != before+1 || writes[before] != (portWrite{"twelve", 2, port, want, 0}) {
					t.Fatalf("port %d action %d code %d: writes %+v, want buttons %#x", port, action, code, writes[before:], want)
				}
			}
		}
	}
	for _, code := range []remoteinput.Code{remoteinput.ButtonC, remoteinput.ButtonL2, remoteinput.ButtonR3} {
		if err := apply(0, code, remoteinput.ActionPress); err == nil {
			t.Fatalf("a twelve-button pad took %d", code)
		}
	}
}

func TestControllerPortsPadWithSticks(t *testing.T) {
	type stickWrite struct {
		port    uint8
		buttons uint16
		axes    [4]int16
	}
	var writes []portWrite
	var sticks []stickWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		return nil
	}, analog: func(_ context.Context, _ string, _ uint64, port uint8, buttons uint16, axes [4]int16) error {
		sticks = append(sticks, stickWrite{port, buttons, axes})
		return nil
	}}
	press := func(code remoteinput.Code) error {
		return sink.Apply(protocol.InputFrame{Device: 1, Kind: 1, Action: 1, Code: uint16(code)})
	}
	axis := func(code remoteinput.Code, value int32) error {
		return sink.Apply(protocol.InputFrame{Device: 1, Kind: 2, Action: 2, Code: uint16(code), Value: value})
	}
	// A core without the interface: the left stick is its D-pad, and it has
	// no second stick and no triggers.
	_ = sink.bind(&ControllerBinding{PackageID: "twelve", Generation: 1, Shoulders: true})
	if err := axis(remoteinput.AxisLeftX, 20000); err != nil {
		t.Fatal(err)
	}
	if len(sticks) != 0 || writes[len(writes)-1] != (portWrite{"twelve", 1, 0, 1 << 3, 0}) {
		t.Fatalf("writes %+v sticks %+v", writes, sticks)
	}
	if err := axis(remoteinput.AxisRightX, 20000); err == nil {
		t.Fatal("a pad without sticks took the right stick")
	}
	if err := press(remoteinput.ButtonL2); err == nil {
		t.Fatal("a pad without sticks took L2")
	}
	if err := sink.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	// With it every snapshot carries the sticks, and the left one presses nothing.
	if err := sink.bind(&ControllerBinding{PackageID: "sticks", Generation: 2, Shoulders: true, Analog: true}); err != nil {
		t.Fatal(err)
	}
	writes = nil
	for _, step := range []func() error{
		func() error { return axis(remoteinput.AxisLeftX, 20000) },
		func() error { return axis(remoteinput.AxisLeftY, -32768) },
		func() error { return axis(remoteinput.AxisRightY, 123) },
		func() error { return press(remoteinput.ButtonA) },
		func() error { return press(remoteinput.ButtonL2) },
		func() error { return press(remoteinput.ButtonR3) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if last := sticks[len(sticks)-1]; len(writes) != 0 || last != (stickWrite{0, 1<<4 | 1<<12 | 1<<15, [4]int16{20000, -32767, 0, 123}}) {
		t.Fatalf("writes %+v last sticks %+v", writes, last)
	}
	// Release lets go with a plain snapshot, which also rests the sticks.
	if err := sink.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	if len(writes) == 0 || writes[len(writes)-1] != (portWrite{"sticks", 2, 0, 0, 0}) {
		t.Fatalf("release writes %+v", writes)
	}
}

func TestControllerPortsPartialFailureRetainsOldBindingAndReleasesBoth(t *testing.T) {
	fail := false
	var writes []portWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		if fail && port == 0 {
			return errors.New("stale generation")
		}
		return nil
	}}
	_ = sink.bind(&ControllerBinding{PackageID: "old", Generation: 3})
	for port := uint8(0); port < 2; port++ {
		if err := sink.Apply(protocol.InputFrame{Player: port, Device: 1, Kind: 1, Action: 1, Code: 104}); err != nil {
			t.Fatal(err)
		}
	}
	fail = true
	if err := sink.ReleaseAll(); err == nil {
		t.Fatal("lost neutralization failure")
	}
	if len(writes) != 4 || writes[3].port != 1 {
		t.Fatalf("second release skipped: %+v", writes)
	}
	if err := sink.bind(&ControllerBinding{PackageID: "new", Generation: 4}); err == nil {
		t.Fatal("rebound failed old release")
	}
	for _, w := range writes {
		if w.id != "old" || w.generation != 3 {
			t.Fatal("release touched replacement")
		}
	}
	fail = false
	if err := sink.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 5 || writes[4].port != 0 {
		t.Fatalf("retry %+v", writes)
	}
}

func TestControllerPortsRejectBeforeMutationAndPreserveLegacy(t *testing.T) {
	legacy := &recordingSink{}
	writes := 0
	sink := &controllerPortsSink{fallback: legacy, poster: func(context.Context, string, uint64, uint8, uint16, uint16) error { writes++; return nil }}
	f := protocol.InputFrame{Player: 0, Device: 1, Kind: 1, Action: 1, Code: 104}
	if err := sink.Apply(f); err != nil {
		t.Fatal(err)
	}
	if writes != 0 || len(legacy.frames) != 1 {
		t.Fatal("legacy path changed")
	}
	_ = sink.bind(&ControllerBinding{PackageID: "pkg", Generation: 1})
	for _, bad := range []protocol.InputFrame{{Player: 2, Device: 1, Kind: 1, Action: 1, Code: 104}, {Device: 1, Kind: 1, Action: 1, Code: 120}, {Device: 1, Kind: 1, Action: 1, Code: 104, Value: 1}, {Device: 0, Kind: 0, Action: 1, Code: 104}} {
		if err := sink.Apply(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if writes != 0 {
		t.Fatal("rejected frame wrote state")
	}
}

func TestControllerSelectStartWireBits(t *testing.T) {
	for code, want := range map[remoteinput.Code]uint16{remoteinput.ButtonSelect: 64, remoteinput.ButtonStart: 128} {
		got, keypad := controllerSnapshot(remoteinput.Snapshot{Pressed: []remoteinput.Code{code}}, false)
		if keypad != 0 {
			t.Fatalf("code %d keypad=%d without keypad ports", code, keypad)
		}
		if got != want {
			t.Fatalf("code %d bitmap=%d want=%d", code, got, want)
		}
	}
}

func TestControllerKeypadPortsStartSelectAliasKeypad(t *testing.T) {
	cases := []struct {
		pressed     []remoteinput.Code
		wantButtons uint16
		wantKeypad  uint16
	}{
		{[]remoteinput.Code{remoteinput.ButtonStart}, 128, 1 << 1},
		{[]remoteinput.Code{remoteinput.ButtonSelect}, 64, 1 << 10},
		{[]remoteinput.Code{remoteinput.ButtonStart, remoteinput.Keypad0 + 1}, 128, 1 << 1},
		{[]remoteinput.Code{remoteinput.ButtonStart, remoteinput.KeypadHash}, 128, 1<<1 | 1<<11},
		{[]remoteinput.Code{remoteinput.ButtonA}, 16, 0},
	}
	for i, tc := range cases {
		buttons, keypad := controllerSnapshot(remoteinput.Snapshot{Pressed: tc.pressed}, true)
		if buttons != tc.wantButtons || keypad != tc.wantKeypad {
			t.Fatalf("case %d buttons=%d keypad=%d want %d/%d", i, buttons, keypad, tc.wantButtons, tc.wantKeypad)
		}
	}
}

func TestControllerKeypadPortsStartPressesAndReleasesKeypadOne(t *testing.T) {
	var writes []portWrite
	sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
		writes = append(writes, portWrite{id, generation, port, buttons, keypad})
		return nil
	}}
	if err := sink.bind(&ControllerBinding{PackageID: "coleco", Generation: 3, Keypad: true}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []remoteinput.Action{remoteinput.ActionPress, remoteinput.ActionRelease} {
		if err := sink.Apply(protocol.InputFrame{Player: 1, Device: 1, Kind: uint8(remoteinput.KindButton), Code: uint16(remoteinput.ButtonStart), Action: uint8(action)}); err != nil {
			t.Fatal(err)
		}
	}
	want := []portWrite{{"coleco", 3, 1, 128, 1 << 1}, {"coleco", 3, 1, 0, 0}}
	if len(writes) != len(want) || writes[0] != want[0] || writes[1] != want[1] {
		t.Fatalf("writes %+v", writes)
	}
	if sink.dirty[1] {
		t.Fatal("released Start left port dirty")
	}
}

func TestControllerPortsFocusReleaseClearsRetainedSource(t *testing.T) {
	for _, source := range []inputSource{sourceLocal, sourceRemote} {
		t.Run(map[inputSource]string{sourceLocal: "local", sourceRemote: "remote"}[source], func(t *testing.T) {
			var writes []portWrite
			sink := &controllerPortsSink{fallback: &recordingSink{}, poster: func(_ context.Context, id string, generation uint64, port uint8, buttons, keypad uint16) error {
				writes = append(writes, portWrite{id, generation, port, buttons, keypad})
				return nil
			}}
			if err := sink.bind(&ControllerBinding{PackageID: "coleco", Generation: 4, Keypad: true}); err != nil {
				t.Fatal(err)
			}
			frame := protocol.InputFrame{Player: 0, Device: uint8(remoteinput.DeviceGamepad),
				Kind: uint8(remoteinput.KindButton), Action: uint8(remoteinput.ActionPress),
				Code: uint16(remoteinput.ButtonA)}
			if err := sink.apply(source, frame); err != nil {
				t.Fatal(err)
			}
			before := len(writes)
			sink.setDisplayFocus(true)
			frame.Action = uint8(remoteinput.ActionRelease)
			if err := sink.apply(source, frame); err != nil {
				t.Fatal(err)
			}
			if len(writes) != before {
				t.Fatal("release under launcher focus reached the machine")
			}

			sink.setDisplayFocus(false)
			frame.Code = uint16(remoteinput.ButtonB)
			frame.Action = uint8(remoteinput.ActionPress)
			if err := sink.apply(source, frame); err != nil {
				t.Fatal(err)
			}
			last := writes[len(writes)-1]
			if last.port != 0 || last.buttons != 32 {
				t.Fatalf("stale A hold replayed after focus: %+v", last)
			}
		})
	}
}
