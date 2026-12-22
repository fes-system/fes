package menudisplay

import (
	"errors"
	"fmt"
)

// ErrUnsupported means the runtime understood the request, and what is loaded
// now does not offer it.
var ErrUnsupported = errors.New("unsupported by the loaded core")

// rejection is the runtime's own refusal.
type rejection struct{ code, message string }

func (r rejection) Error() string {
	return fmt.Sprintf("menu request rejected: %s %s", r.code, r.message)
}

func (r rejection) Is(target error) bool {
	return target == ErrUnsupported && r.code == "unsupported_interface"
}
