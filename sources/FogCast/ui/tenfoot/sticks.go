package tenfoot

import (
	"math"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

// stickRest is how far from its centre a stick must be before a machine that
// takes sticks sees it move. A worn stick rests a little off centre.
const stickRest = 4096

// stickFull is a stick pushed all the way.
const stickFull = 32767

// stickAxes are a pad's stick axes in the order a machine takes them.
var stickAxes = [4]remoteinput.Code{remoteinput.AxisLeftX, remoteinput.AxisLeftY, remoteinput.AxisRightX, remoteinput.AxisRightY}

// stickTravel takes one stick's rest zone out of its position and gives the
// remaining travel the whole range again, so the stick still reaches both
// zero and full scale. The zone is a circle: a stick pushed straight keeps
// its small sideways movements.
func stickTravel(x, y int32) (int32, int32) {
	length := math.Hypot(float64(x), float64(y))
	if length <= stickRest {
		return 0, 0
	}
	scale := (length - stickRest) / (stickFull - stickRest) / length * stickFull
	axis := func(v int32) int32 {
		scaled := math.Round(float64(v) * scale)
		return int32(math.Max(-stickFull, math.Min(stickFull, scaled)))
	}
	return axis(x), axis(y)
}
