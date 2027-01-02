// SPDX-License-Identifier: GPL-3.0-or-later

package computer

import (
	"bytes"
	"context"
	"errors"
	"testing"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

type countingIO struct {
	*faultIO
	reads int
}

func (c *countingIO) Read32(offset uint32) (uint32, error) {
	c.reads++
	return c.faultIO.Read32(offset)
}

func TestSendBytesFastRunAndErrors(t *testing.T) {
	f := fixture(wanted())
	cio := &countingIO{faultIO: f}
	c, err := Open(context.Background(), cio, limits(), wanted())
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 512)
	for i := range payload {
		payload[i] = byte(i)
	}
	got := make([]byte, 512)
	f.writeHook = func(word uint32) error {
		f.accept(word)
		idx := (word >> 16) & 0xff
		got[2*idx] = byte(word)
		got[2*idx+1] = byte(word >> 8)
		return nil
	}

	beforeReads := cio.reads
	beforeWrites := len(f.writes)
	o, err := c.begin(context.Background(), "fast-send")
	if err != nil {
		t.Fatal(err)
	}
	err = o.sendBytes(g.FesComputerOpcodeMediaData, 0, payload)
	o.finish(err)
	if err != nil {
		t.Fatalf("sendBytes: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("payload mismatch")
	}
	// Word 0 full exchange (16 reads) + 255 fast GPI polls + 1 settled stable() (8 reads) = 279 reads
	// vs ~4096 reads with per-word o.mutate().
	readsUsed := cio.reads - beforeReads
	writesUsed := len(f.writes) - beforeWrites
	if writesUsed != 256 || readsUsed > 300 {
		t.Fatalf("unexpected bus traffic: writes=%d reads=%d", writesUsed, readsUsed)
	}

	// Mid-run error bit breaks early and returns rejection error while retiring.
	t.Run("mid-run-error", func(t *testing.T) {
		f := fixture(wanted())
		c, err := Open(context.Background(), f, limits(), wanted())
		if err != nil {
			t.Fatal(err)
		}
		f.writeHook = func(word uint32) error {
			f.accept(word)
			if (word>>16)&0xff == 3 {
				f.gpi |= g.FesComputerErrorMask | g.FesComputerErrorInvalidArgument
			}
			return nil
		}
		o, err := c.begin(context.Background(), "fast-send-err")
		if err != nil {
			t.Fatal(err)
		}
		err = o.sendBytes(g.FesComputerOpcodeMediaData, 0, payload)
		o.finish(err)
		if !errors.Is(err, ErrProtocol) || !c.retired {
			t.Fatalf("expected ErrProtocol and retired, got err=%v retired=%v", err, c.retired)
		}
	})

	// Nonzero response breaks early and fails with ErrProtocol.
	t.Run("nonzero-response", func(t *testing.T) {
		f := fixture(wanted())
		c, err := Open(context.Background(), f, limits(), wanted())
		if err != nil {
			t.Fatal(err)
		}
		f.writeHook = func(word uint32) error {
			f.accept(word)
			if (word>>16)&0xff == 2 {
				f.gpi |= 7
			}
			return nil
		}
		o, err := c.begin(context.Background(), "fast-send-resp")
		if err != nil {
			t.Fatal(err)
		}
		err = o.sendBytes(g.FesComputerOpcodeMediaData, 0, payload)
		o.finish(err)
		if !errors.Is(err, ErrProtocol) || !c.retired {
			t.Fatalf("expected ErrProtocol and retired, got err=%v retired=%v", err, c.retired)
		}
	})

	// Bad signature during run fails with ErrProtocol.
	t.Run("bad-signature", func(t *testing.T) {
		f := fixture(wanted())
		c, err := Open(context.Background(), f, limits(), wanted())
		if err != nil {
			t.Fatal(err)
		}
		f.writeHook = func(word uint32) error {
			f.accept(word)
			if (word>>16)&0xff == 4 {
				f.gpi = 0xdeadbeef
			}
			return nil
		}
		o, err := c.begin(context.Background(), "fast-send-sig")
		if err != nil {
			t.Fatal(err)
		}
		err = o.sendBytes(g.FesComputerOpcodeMediaData, 0, payload)
		o.finish(err)
		if !errors.Is(err, ErrProtocol) || !c.retired {
			t.Fatalf("expected ErrProtocol and retired, got err=%v retired=%v", err, c.retired)
		}
	})

	// Fault latched at chunk end is caught by final stable() check.
	t.Run("end-fault", func(t *testing.T) {
		f := fixture(wanted())
		c, err := Open(context.Background(), f, limits(), wanted())
		if err != nil {
			t.Fatal(err)
		}
		f.writeHook = func(word uint32) error {
			f.accept(word)
			if (word>>16)&0xff == 10 {
				f.fault = 1
			}
			return nil
		}
		o, err := c.begin(context.Background(), "fast-send-fault")
		if err != nil {
			t.Fatal(err)
		}
		err = o.sendBytes(g.FesComputerOpcodeMediaData, 0, payload)
		o.finish(err)
		if !errors.Is(err, ErrProtocol) || !c.retired {
			t.Fatalf("expected ErrProtocol and retired, got err=%v retired=%v", err, c.retired)
		}
	})

	// Odd trailing byte sends zero-padded high byte and wraps startIndex mod 256.
	t.Run("odd-length-and-wrap", func(t *testing.T) {
		f := fixture(wanted())
		c, err := Open(context.Background(), f, limits(), wanted())
		if err != nil {
			t.Fatal(err)
		}
		var indices []uint32
		var lastWord uint16
		f.writeHook = func(word uint32) error {
			f.accept(word)
			indices = append(indices, (word>>16)&0xff)
			lastWord = uint16(word)
			return nil
		}
		o, err := c.begin(context.Background(), "fast-send-odd")
		if err != nil {
			t.Fatal(err)
		}
		err = o.sendBytes(g.FesFirmwareUploadOpcodeData, 255, []byte{0x12, 0x34, 0x56})
		o.finish(err)
		if err != nil || len(indices) != 2 || indices[0] != 255 || indices[1] != 0 || lastWord != 0x0056 {
			t.Fatalf("err=%v indices=%v lastWord=%#x", err, indices, lastWord)
		}
	})
}
