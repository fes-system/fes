// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

// Immutable after publication. Tenfoot can sample while holding its own
// snapshot lock, even when the input poller is calling back into Tenfoot.
type programmingKeyState struct {
	packageID           string
	generation          uint64
	held, pressed, last [9]uint16
}

// ResetProgrammingKeys forgets the display state on a device disconnect or
// input boundary. The hub and guest retain sole ownership of input delivery.
func (p *ProgramMultiInputPlatform) ResetProgrammingKeys() {
	p.programmingKeys.Store(nil)
}

// Record only the keyboard contribution after a successful guest write.
// Controller mappings may share HID bits but must never light up a key.
func (p *ProgramMultiInputPlatform) recordProgrammingKeys(packageID string, generation uint64, held [9]uint16) {
	for {
		prev := p.programmingKeys.Load()
		next := programmingKeyState{packageID: packageID, generation: generation}
		if prev != nil && prev.packageID == packageID && prev.generation == generation {
			next = *prev
		}
		if next.held == held {
			return
		}
		var down [9]uint16
		for i := range down {
			down[i] = held[i] &^ next.held[i]
		}
		if down != ([9]uint16{}) {
			// A rolling key press inherits the current modifiers, but
			// not any letters still held from the preceding keystroke.
			down[8] = held[8]
			// Don't let an earlier Shift change which Spectrum key a
			// subsequent punctuation tap lights between frames.
			if next.pressed[8] != down[8] {
				next.pressed = [9]uint16{}
			}
			next.pressed = combineRows(next.pressed, down)
			next.last = down
		}
		next.held = held
		if p.programmingKeys.CompareAndSwap(prev, &next) {
			return
		}
	}
}

// ProgrammingKeys samples the local keyboard without entering input, backend
// or service locks. A matching sample consumes the accumulated presses with
// the latest modifiers, so even a tap between frames is visible once.
func (p *ProgramMultiInputPlatform) ProgrammingKeys(packageID string, generation uint64) (held, pressed, last [9]uint16) {
	for {
		state := p.programmingKeys.Load()
		if state == nil || state.packageID != packageID || state.generation != generation {
			return
		}
		if state.pressed != ([9]uint16{}) {
			drained := *state
			drained.pressed = [9]uint16{}
			if !p.programmingKeys.CompareAndSwap(state, &drained) {
				continue
			}
		}
		return state.held, state.pressed, state.last
	}
}
