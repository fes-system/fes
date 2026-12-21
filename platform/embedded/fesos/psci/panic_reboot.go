// SPDX-License-Identifier: GPL-3.0-or-later

package psci

import (
	"bytes"
	"errors"
	"fmt"
)

// ParsePanicRebootFlag validates the build-time opt-in panic-reboot flag.
// Only "" (disabled, default) and "1" (enabled) are accepted.
func ParsePanicRebootFlag(raw string) (bool, error) {
	switch raw {
	case "":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%w: invalid panic reboot flag %q", ErrInvalidShutdown, raw)
	}
}

// RecoverAndReset logs the panic value, optional stack trace, and a
// structured reset marker before invoking reset (typically PSCI SystemReset) so
// dual-boot firmware falls back to Linux instead of hanging after a panic.
// The logged lines always preserve the "panic:" prefix so log monitors and
// hardware tests still detect the fatal failure.
func RecoverAndReset(recovered any, stack []byte, emit func(string, ...any), reset func() error) error {
	if recovered == nil {
		return nil
	}
	if emit != nil {
		emit("panic: %v\n", recovered)
		if len(stack) > 0 {
			if bytes.HasSuffix(stack, []byte("\n")) {
				emit("%s", stack)
			} else {
				emit("%s\n", stack)
			}
		}
		emit("FES_NATIVE_PANIC_REBOOT target=reset\n")
	}
	if reset == nil {
		err := fmt.Errorf("%w: nil reset function", ErrInvalidShutdown)
		if emit != nil {
			emit("FES_NATIVE_PANIC_REBOOT_FAILED err=%v\n", err)
		}
		return err
	}
	err := reset()
	if err == nil {
		err = errors.New("psci: system reset returned unexpectedly")
	}
	if emit != nil {
		emit("FES_NATIVE_PANIC_REBOOT_FAILED err=%v\n", err)
	}
	return err
}
