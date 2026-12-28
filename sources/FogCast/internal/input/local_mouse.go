package input

import (
	"bufio"
	"bytes"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// localFrameBytes is one input frame on the socket with its length prefix.
const localFrameBytes = 4 + 48

// mergeWaitingMouse adds to a mouse report the ones that arrived behind it
// while an earlier report was on its way to the core. A report can take the
// runtime longer than a mouse takes to send the next one; one by one they
// would queue, and the pointer would trail the hand further with each. Only
// frames already read from the socket and next in line are taken, and a
// change of buttons ends the merge, so clicks keep their place and nothing
// waits.
func mergeWaitingMouse(r *bufio.Reader, tracker *protocol.SequenceTracker, frame protocol.InputFrame) protocol.InputFrame {
	dx, dy, buttons, ok := remoteinput.MouseVector(frameEvent(frame))
	if !ok {
		return frame
	}
	x, y := int32(dx), int32(dy)
	for r.Buffered() >= localFrameBytes {
		wire, err := r.Peek(localFrameBytes)
		if err != nil {
			break
		}
		next, err := protocol.DecodeInputFrame(bytes.NewReader(wire), bridge.MaxFrameBytes)
		if err != nil || next.Header.Type != protocol.InputTypeInput {
			break
		}
		dx, dy, held, ok := remoteinput.MouseVector(frameEvent(next))
		if !ok || held != buttons || x+int32(dx) != int32(int16(x+int32(dx))) || y+int32(dy) != int32(int16(y+int32(dy))) {
			break
		}
		_, _ = r.Discard(localFrameBytes)
		if accepted, _ := tracker.ObserveTransient(next.Seq); accepted {
			x, y = x+int32(dx), y+int32(dy)
			frame.Seq = next.Seq
		}
	}
	frame.Value = remoteinput.MouseEvent(int16(x), int16(y), buttons).Value
	return frame
}
