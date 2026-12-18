// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/computer"
)

type romBatchFunc func(uint64, func(computer.IO) error) error

func (f romBatchFunc) WithSpectrumROMBatch(base uint64, send func(computer.IO) error) error {
	return f(base, send)
}

func TestComputerFirmwareBatchRejectsOwnershipChanges(t *testing.T) {
	for _, stage := range []string{"before", "after"} {
		t.Run(stage, func(t *testing.T) {
			v, cpu, control, mapping := computerFixture(t, "")
			s, err := v.OpenComputer(t.Context(), control, mapping, computerCompletionFixture(v, cpu), computerLimits())
			if err != nil {
				t.Fatal(err)
			}
			issued := 0
			s.port.romBatch = romBatchFunc(func(base uint64, send func(computer.IO) error) error {
				if !s.port.mu.TryLock() {
					issued++
					return send(nil)
				}
				s.port.mu.Unlock()
				t.Fatal("ROM batch ran outside the owned session lock")
				return nil
			})
			if stage == "before" {
				cpu.state.Generation++
			}
			send := func(computer.IO) error {
				cpu.state.Generation++
				return nil
			}
			before := cpu.calls
			if err := s.port.WithFirmwareDataBatch(send); err == nil || !s.port.retired {
				t.Fatal("changed ownership was accepted", err)
			}
			if stage == "before" && (issued != 0 || cpu.calls-before != 1) ||
				stage == "after" && (issued != 1 || cpu.calls-before != 2) {
				t.Fatal("ownership did not bracket the batch", issued, cpu.calls-before)
			}
			before = cpu.calls
			if err := s.port.WithFirmwareDataBatch(send); err == nil || cpu.calls != before {
				t.Fatal("retired batch performed IO again", err)
			}
		})
	}
}

type sessionDisplayBatchFunc func(uint64, func(computer.IO) error) error

func (f sessionDisplayBatchFunc) WithSessionDisplayBatch(base uint64, send func(computer.IO) error) error {
	return f(base, send)
}

func TestNativeComputerSessionDisplayBatch(t *testing.T) {
	v, cpu, control, mapping := computerFixture(t, "")
	s, err := v.OpenComputer(t.Context(), control, mapping, computerCompletionFixture(v, cpu), computerLimits())
	if err != nil {
		t.Fatal(err)
	}
	batches := 0
	var innerIO computer.IO = struct{ computer.IO }{}
	s.port.sessionDisplayBatch = sessionDisplayBatchFunc(func(base uint64, send func(computer.IO) error) error {
		if base != s.port.base {
			t.Fatalf("unexpected base 0x%x, want 0x%x", base, s.port.base)
		}
		if !s.port.mu.TryLock() {
			batches++
			return send(innerIO)
		}
		s.port.mu.Unlock()
		t.Fatal("session display batch ran outside the owned session lock")
		return nil
	})
	before := cpu.calls
	if err := s.port.WithSessionDisplayBatch(func(io computer.IO) error {
		if io != innerIO {
			t.Fatal("expected platform IO inside session display batch")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithSessionDisplayBatch: %v", err)
	}
	if batches != 1 || cpu.calls-before != 2 || s.port.retired {
		t.Fatalf("unexpected bracketed batch counts: batches=%d calls=%d retired=%v", batches, cpu.calls-before, s.port.retired)
	}
}
