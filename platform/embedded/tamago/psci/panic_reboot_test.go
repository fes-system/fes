// SPDX-License-Identifier: GPL-3.0-or-later

package psci

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestParsePanicRebootFlag(t *testing.T) {
	tests := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: false},
		{raw: "1", want: true},
		{raw: "0", wantErr: true},
		{raw: "true", wantErr: true},
		{raw: " 1 ", wantErr: true},
	}
	for _, tc := range tests {
		got, err := ParsePanicRebootFlag(tc.raw)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidShutdown) {
				t.Fatalf("ParsePanicRebootFlag(%q) error = %v, want ErrInvalidShutdown", tc.raw, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParsePanicRebootFlag(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParsePanicRebootFlag(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestRecoverAndResetNilPanic(t *testing.T) {
	called := false
	emit := func(format string, args ...any) {
		t.Fatalf("unexpected log emission: %q", fmt.Sprintf(format, args...))
	}
	reset := func() error {
		called = true
		return nil
	}
	if err := RecoverAndReset(nil, []byte("stack"), emit, reset); err != nil {
		t.Fatalf("RecoverAndReset(nil) error = %v, want nil", err)
	}
	if called {
		t.Fatal("reset called when recovered panic was nil")
	}
}

func TestRecoverAndResetError(t *testing.T) {
	var lines []string
	emit := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	resetErr := errors.New("psci busy")
	resetCalls := 0
	reset := func() error {
		resetCalls++
		return resetErr
	}
	err := RecoverAndReset("boom", []byte("goroutine 1 [running]:\nmain.main()\n"), emit, reset)
	if !errors.Is(err, resetErr) {
		t.Fatalf("RecoverAndReset error = %v, want %v", err, resetErr)
	}
	if resetCalls != 1 {
		t.Fatalf("resetCalls = %d, want 1", resetCalls)
	}
	wantLines := []string{
		"panic: boom\n",
		"goroutine 1 [running]:\nmain.main()\n",
		"FES_NATIVE_PANIC_REBOOT target=reset\n",
		"FES_NATIVE_PANIC_REBOOT_FAILED err=psci busy\n",
	}
	if !reflect.DeepEqual(lines, wantLines) {
		t.Fatalf("lines = %#v, want %#v", lines, wantLines)
	}
}

func TestRecoverAndResetNilResetAndUnexpectedReturn(t *testing.T) {
	var lines []string
	emit := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	err := RecoverAndReset("nil-reset", []byte("trace without newline"), emit, nil)
	if !errors.Is(err, ErrInvalidShutdown) {
		t.Fatalf("RecoverAndReset nil reset error = %v, want ErrInvalidShutdown", err)
	}
	if len(lines) != 4 || lines[1] != "trace without newline\n" || !strings.HasPrefix(lines[3], "FES_NATIVE_PANIC_REBOOT_FAILED err=") {
		t.Fatalf("unexpected lines for nil reset: %#v", lines)
	}

	lines = nil
	err = RecoverAndReset("returned", nil, emit, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "returned unexpectedly") {
		t.Fatalf("RecoverAndReset returned-nil error = %v, want unexpected-return error", err)
	}
	wantLines := []string{
		"panic: returned\n",
		"FES_NATIVE_PANIC_REBOOT target=reset\n",
		"FES_NATIVE_PANIC_REBOOT_FAILED err=psci: system reset returned unexpectedly\n",
	}
	if !reflect.DeepEqual(lines, wantLines) {
		t.Fatalf("lines = %#v, want %#v", lines, wantLines)
	}
}
