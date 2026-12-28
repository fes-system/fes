//go:build linux

package tenfoot

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// padIdentity is a pad's PadInfo.ID. The same pad reports one serial over USB
// and Bluetooth, while its GUID names the bus as well.
func padIdentity(vendor, product uint16, serial, guid string) string {
	serial = strings.ToLower(strings.TrimSpace(serial))
	if strings.Trim(serial, "0:-") == "" {
		return guid
	}
	return fmt.Sprintf("%04x:%04x:%s", vendor, product, serial)
}

// padPortRequests is the PlayerPortController of a Linux kit. App calls it
// under its own lock, so it only queues the change for the input loop.
type padPortRequests struct {
	mu      sync.Mutex
	pending []padPortRequest
}

type padPortRequest struct{ fd, player int }

func (*padPortRequests) PlayerPorts() int { return localControllerPorts }

func (r *padPortRequests) SetPlayerPort(padID int, player int) error {
	if player < 1 || player > localControllerPorts {
		return fmt.Errorf("this FES has no Player %d", player)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = append(r.pending, padPortRequest{fd: padID, player: player})
	return nil
}

func (r *padPortRequests) take() []padPortRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	pending := r.pending
	r.pending = nil
	return pending
}

// applyPlayerPorts gives pads the ports Settings › Controllers asked for. A
// pad already on the port takes the other one's old port.
func (ins *nativeInputs) applyPlayerPorts(app *App) {
	requests := ins.ports.take()
	for _, request := range requests {
		var pad, holder *nativeInput
		port := int8(request.player - 1)
		for _, in := range ins.devices {
			if in.kind != InputGamepad {
				continue
			}
			if in.fd == request.fd {
				pad = in
			} else if in.player == port {
				holder = in
			}
		}
		if pad == nil || pad.player == port {
			continue
		}
		old := pad.player
		restorePad := ins.liftPad(app, pad)
		restoreHolder := func() {}
		if holder != nil {
			restoreHolder = ins.liftPad(app, holder)
			holder.player = old
		}
		pad.player = port
		restorePad()
		restoreHolder()
		fmt.Fprintf(os.Stderr, "%s: gamepad %s: chosen as player %d\n", ins.label, pad.path, request.player)
	}
	if len(requests) != 0 {
		ins.publishPads(app)
	}
}

// liftPad takes a connected pad off its port and returns what puts the
// directions it holds down on its next one.
func (ins *nativeInputs) liftPad(app *App, in *nativeInput) func() {
	directions := in.yieldedDirections(app)
	ins.releasePort(app, in)
	in.player = noLocalPlayer
	return func() { in.restoreYieldedDirections(app, directions) }
}

// usePlayerChoices places the pads found at startup again, by the player
// chosen for each. Nothing has read them yet.
func (ins *nativeInputs) usePlayerChoices(padPlayer func(id string) int) {
	ins.padPlayer = padPlayer
	var pads []*nativeInput
	for _, in := range ins.devices {
		if in.kind == InputGamepad || in.kind == InputNone {
			in.player = noLocalPlayer
			pads = append(pads, in)
		}
	}
	for _, in := range pads {
		ins.placePad(nil, in)
	}
}

// chosenPort is the controller port chosen for a pad, or noLocalPlayer.
func (ins *nativeInputs) chosenPort(in *nativeInput) int8 {
	if ins.padPlayer == nil || in.id == "" {
		return noLocalPlayer
	}
	player := ins.padPlayer(in.id)
	if player < 1 || player > localControllerPorts {
		return noLocalPlayer
	}
	return int8(player - 1)
}

// placePad gives a pad without a port the one it should have: the lowest
// free port, unless padInTheWay names a pad that must give up its own. That
// pad is then placed again.
func (ins *nativeInputs) placePad(app *App, in *nativeInput) {
	free := ins.freePlayer()
	holder := ins.padInTheWay(in, free)
	if holder == nil {
		in.player = free
		return
	}
	port := holder.player
	restore := ins.liftPad(app, holder)
	in.player = port
	ins.placePad(app, holder)
	restore()
	if holder.player == noLocalPlayer {
		fmt.Fprintf(os.Stderr, "%s: gamepad %s: gave its controller port to %s; menu only\n", ins.label, holder.path, in.path)
	} else {
		fmt.Fprintf(os.Stderr, "%s: gamepad %s: gave its controller port to %s; controller port %d\n", ins.label, holder.path, in.path, holder.player+1)
	}
}

// padInTheWay is the pad that gives up its controller port to arriving, which
// would otherwise take the port free, or nil:
//
//   - A pad chosen for a port takes it from a pad not chosen for it. Port 1
//     fills first, though: a pad chosen for port 2 takes port 1 while that is
//     free, so a lone pad is always player 1.
//   - That lone pad then gives port 1 to any pad not chosen for port 2 when it
//     can move to its own.
//   - A fixture pad (yieldsPort) gives way to one that is not, when it holds a
//     lower port than arriving would take or arriving would take none. The
//     lowest such port goes first.
func (ins *nativeInputs) padInTheWay(arriving *nativeInput, free int8) *nativeInput {
	if arriving.kind != InputGamepad {
		return nil
	}
	chosen := ins.chosenPort(arriving)
	content := free != noLocalPlayer && chosen == free
	var yielder *nativeInput
	for _, in := range ins.devices {
		if in == arriving || in.player == noLocalPlayer || in.player == free {
			continue
		}
		held := ins.chosenPort(in)
		below := free == noLocalPlayer || in.player < free
		if below && in.player == chosen && held != chosen {
			return in
		}
		if free != noLocalPlayer && below && held == free && !content {
			return in
		}
		if below && in.yields && held != in.player && !arriving.yields && !content &&
			(yielder == nil || in.player < yielder.player) {
			yielder = in
		}
	}
	return yielder
}
