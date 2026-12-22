//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import "sync/atomic"

var consoleMuted atomic.Bool

// SetConsoleMuted toggles whether noisy periodic UART telemetry should be
// suppressed while an interactive local shell owns the serial console.
func SetConsoleMuted(muted bool) { consoleMuted.Store(muted) }

// ConsoleMuted reports whether periodic UART telemetry is currently suppressed.
func ConsoleMuted() bool { return consoleMuted.Load() }
