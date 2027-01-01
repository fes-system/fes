//go:build linux

package tenfoot

import (
	"os"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/sys/unix"
)

// A mouse node that goes away, as a Bluetooth keyboard's does when it sleeps,
// gives the hints back to the pad.
func TestDroppedMouseGivesHintsBackToThePad(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd, err := unix.Dup(int(r.Fd())) // drop closes it
	if err != nil {
		t.Fatal(err)
	}
	app := newTestApp(nil, 1280, 720)
	pad := fd + 1000
	app.SetPadInfo(pad, PadInfo{Family: gfx.PromptPlayStation})
	app.AttachInput(InputGamepad, pad)
	mouse := &nativeInput{fd: fd, kind: InputMouse, player: noLocalPlayer}
	ins := &nativeInputs{devices: []*nativeInput{mouse}}
	app.AttachInput(InputMouse, fd)
	ins.drop(app, mouse)
	if snap := app.Snapshot(); snap.Affinity != InputGamepad || snap.AffinityID != pad || snap.Mice != 0 {
		t.Fatalf("after the mouse left: %s/%d, %d mice", snap.Affinity, snap.AffinityID, snap.Mice)
	}
}
