// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"math"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

func TestStandardFirmwareBudget(t *testing.T) {
	for _, tc := range []struct {
		size int
		step time.Duration
		want time.Duration
	}{
		{1024, time.Second, time.Second},
		{16 << 10, time.Second, time.Second},
		{36 << 10, time.Second, 3 * time.Second},
		{160 << 10, time.Second, 10 * time.Second},
		{0, time.Second, 0},
		{1025, time.Second, 0},
		{2 << 20, time.Second, 0},
		{36 << 10, 0, 0},
		{36 << 10, math.MaxInt64 / 3 + 1, 0},
	} {
		var wantErr error
		if tc.want == 0 {
			wantErr = ErrArgument
		}
		got, err := StandardFirmwareBudget(tc.size, tc.step)
		if got != tc.want || err != wantErr {
			t.Errorf("size=%d step=%s: got (%s, %v), want (%s, %v)", tc.size, tc.step, got, err, tc.want, wantErr)
		}
	}
}

// FesOS runs every goroutine on one core without preemption, so an upload
// whose acknowledgements are all prompt must still let the watchdog's
// goroutine run.
func TestFirmwareUploadYieldsWithPromptAcknowledgements(t *testing.T) {
	image := make([]byte, 1<<20)
	f := fixture(wanted())
	state, received := g.FesFirmwareUploadStateEmpty, uint32(0)
	f.writeHook = func(word uint32) error {
		f.accept(word)
		switch word >> 24 & 0x7f {
		case g.FesFirmwareUploadOpcodeData:
			received += 2
		case g.FesFirmwareUploadOpcodeCommit:
			state = g.FesFirmwareUploadStateReady
		case g.FesFirmwareUploadOpcodeInfo:
			size := uint32(len(image))
			f.gpi |= [...]uint32{size & 0xffff, size >> 16, state, received & 0xffff, received >> 16}[word>>16&0xff]
		}
		return nil
	}
	lim := limits()
	words, longest := 0, 0
	lim.Yield = func() { longest = max(longest, len(f.writes)-words); words = len(f.writes) }
	c, err := Open(context.Background(), f, lim, wanted())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Hold(context.Background()); err != nil {
		t.Fatal(err)
	}
	words = len(f.writes)
	if err := c.LoadInitialStandardFirmware(context.Background(), image); err != nil {
		t.Fatal(err)
	}
	if received != uint32(len(image)) {
		t.Fatalf("received %d bytes", received)
	}
	if longest = max(longest, len(f.writes)-words); longest > 2*C64DataBatchWords {
		t.Fatalf("%d mailbox commands without a yield", longest)
	}
}
