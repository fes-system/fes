// SPDX-License-Identifier: GPL-3.0-or-later
package sdcontrol

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
)

// Independent fixture identity: CMD2 advertises these 120 bits; CMD9 advertises
// 8192 sectors by default, or the backing FAT image's actual sector count.
func expectedWriteCard(sectors uint64) sdhci.Identity {
	return sdhci.Identity{
		CID:     [15]byte{0x12, 0x34, 0x56, 0x99, 0xaa, 0xbb, 0xcc, 0x55, 0x66, 0x77, 0x88, 0x11, 0x22, 0x33, 0x44},
		Sectors: sectors,
	}
}

func TestInvalidWritableCardRejectedBeforeFirmwareOrMMIO(t *testing.T) {
	for _, name := range []string{"missing-cid", "missing-capacity", "all-ff", "small", "unaligned", "too-large"} {
		t.Run(name, func(t *testing.T) {
			want := expectedWriteCard(8192)
			switch name {
			case "missing-cid":
				want.CID = [15]byte{}
			case "missing-capacity":
				want.Sectors = 0
			case "all-ff":
				for i := range want.CID {
					want.CID[i] = 0xff
				}
			case "small":
				want.Sectors = 512
			case "unaligned":
				want.Sectors++
			case "too-large":
				want.Sectors = 1<<32 + 1024
			}
			cpu := callFunc(func([7]uint64) ([4]uint64, error) {
				t.Fatal("invalid writable identity contacted firmware")
				return [4]uint64{}, nil
			})
			c := newCard()
			s, err := Open(cpu, c, Config{InputClockHz: 200000000, WriteCard: want})
			if err == nil || s != nil || c.accesses != 0 {
				t.Fatal("invalid writable identity accepted or touched hardware", s, err, c.accesses)
			}
		})
	}
}

func TestWrongWritableCardRetainsLeaseWithoutWritesOrRecovery(t *testing.T) {
	for _, name := range []string{"cid", "capacity"} {
		t.Run(name, func(t *testing.T) {
			firmware, c := newRPC(t, "")
			want := expectedWriteCard(8192)
			if name == "cid" {
				want.CID[0] ^= 1
			} else {
				want.Sectors *= 2
			}
			s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: want})
			if s == nil || !errors.Is(err, ErrRetired) || !strings.Contains(err.Error(), "identity mismatch") {
				t.Fatal("wrong writable card accepted", s, err)
			}
			receipt, valid := s.LastReceipt()
			if valid || !receipt.Active || !c.active || firmware.stats[3] != 0 || len(c.written) != 0 || c.writing {
				t.Fatal("mismatch wrote card or released uncertain ownership", receipt, firmware.stats)
			}
			if s.Identity() != expectedWriteCard(8192) {
				t.Fatal("lost actual card identity")
			}
			accesses, calls := c.accesses, len(firmware.requests)
			for _, call := range []func() error{
				func() error { return s.WriteSectors(3, make([]byte, 512)) },
				func() error { return s.ReadSectors(3, make([]byte, 512)) },
				s.Flush, s.Quiesce, s.Resume,
				func() error { return s.ResumeAfterReturn(receipt.Owner, receipt.Generation+1) },
			} {
				if err := call(); !errors.Is(err, ErrRetired) || c.accesses != accesses || len(firmware.requests) != calls {
					t.Fatal("mismatched writable session reused", err)
				}
			}
		})
	}
}

func TestWritableCardReplacementOnResumeCannotWrite(t *testing.T) {
	firmware, c := newRPC(t, "")
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192)})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	c.cid++
	if err = s.Resume(); !errors.Is(err, ErrRetired) {
		t.Fatal("replacement admitted", err)
	}
	accesses, calls := c.accesses, len(firmware.requests)
	if err = s.WriteSectors(3, make([]byte, 512)); !errors.Is(err, ErrRetired) || c.accesses != accesses || len(firmware.requests) != calls || len(c.written) != 0 || c.writing {
		t.Fatal("replacement card was written", err)
	}
}

func TestExpectedWritableCardStillHonorsWriteProtect(t *testing.T) {
	firmware, c := newRPC(t, "")
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192)})
	if err != nil {
		t.Fatal(err)
	}
	c.writeProtected = true
	if err = s.WriteSectors(3, make([]byte, 512)); !errors.Is(err, block.ErrReadOnly) || len(c.written) != 0 || c.writing {
		t.Fatal(err)
	}
	if _, valid := s.LastReceipt(); !valid {
		t.Fatal("protection refusal retired session")
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
}

func TestExpectedWritableCardWithoutSocketProtectionRetainsFirmwareLifecycle(t *testing.T) {
	firmware, c := newRPC(t, "")
	c.regs[0x224] &^= 1 << 19
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192), NoSocketWriteProtect: true})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0xb7}, 512)
	if err = s.WriteSectors(3, data); err != nil {
		t.Fatal(err)
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	if err = s.WriteSectors(4, data); !errors.Is(err, sdhci.ErrQuiesced) {
		t.Fatal("wiring property bypassed quiescence", err)
	}
	if err = s.Resume(); err != nil {
		t.Fatal(err)
	}
	if err = s.WriteSectors(4, data); err != nil || len(c.written) != 2 {
		t.Fatal("wiring property lost across lease resume", err, c.written)
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedPIOWriteContainResume(t *testing.T) {
	firmware, c := newRPC(t, "")
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192)})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0x35, 0x9a, 0x7f, 0x01}, 256)
	if err := s.WriteSectors(3, data); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(data))
	if err := s.ReadSectors(3, got); err != nil || !bytes.Equal(got, data) {
		t.Fatal("readback", err)
	}
	if err := s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	receipt, valid := s.LastReceipt()
	if !valid || receipt.Active || c.active {
		t.Fatal("firmware did not contain SD", receipt)
	}
	accesses, calls := c.accesses, len(firmware.requests)
	if err := s.WriteSectors(3, data); !errors.Is(err, sdhci.ErrQuiesced) || c.accesses != accesses || len(firmware.requests) != calls {
		t.Fatal("contained write touched hardware", err)
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteSectors(5, data[:512]); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := s.Quiesce(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedPIOWriteFailureRetainsLeaseWithoutStopOrReplay(t *testing.T) {
	firmware, c := newRPC(t, "")
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192)})
	if err != nil {
		t.Fatal(err)
	}
	c.failWrite = true
	if err := s.WriteSectors(3, bytes.Repeat([]byte{0xab}, 1024)); !errors.Is(err, ErrRetired) {
		t.Fatal(err)
	}
	if _, valid := s.LastReceipt(); valid || !c.active || firmware.stats[3] != 0 || len(c.written) != 1 {
		t.Fatal("uncertain write released lease or continued batch", firmware.stats)
	}
	accesses, calls := c.accesses, len(firmware.requests)
	for _, call := range []func() error{
		func() error { return s.WriteSectors(3, make([]byte, 512)) },
		func() error { return s.ReadSectors(3, make([]byte, 512)) }, s.Flush, s.Quiesce, s.Resume,
	} {
		if err := call(); !errors.Is(err, ErrRetired) || c.accesses != accesses || len(firmware.requests) != calls {
			t.Fatal("retired session reused", err)
		}
	}
}

func TestReadOnlySessionCannotWrite(t *testing.T) {
	firmware, c := newRPC(t, "")
	s, err := Open(firmware, c, Config{InputClockHz: 200000000})
	if err != nil {
		t.Fatal(err)
	}
	accesses, calls := c.accesses, len(firmware.requests)
	if err := s.WriteSectors(3, make([]byte, 512)); !errors.Is(err, block.ErrReadOnly) || c.accesses != accesses || len(firmware.requests) != calls {
		t.Fatal(err)
	}
	if _, valid := s.LastReceipt(); !valid {
		t.Fatal("read-only refusal retired a healthy lease")
	}
	if err := s.Quiesce(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedFATPreferencesSurviveContainResumeAndIndependentReadback(t *testing.T) {
	for _, tool := range []string{"mformat", "mmd", "mcopy", "mtype"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatal("mtools required for FAT write integration:", err)
		}
	}
	dir := t.TempDir()
	image := filepath.Join(dir, "sd.img")
	pref := filepath.Join(dir, "PREFS.JSN")
	f, err := os.Create(image)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(64 << 20); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(pref, bytes.Repeat([]byte(" "), 4096), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"mformat", "-i", image, "-F", "::"}, {"mmd", "-i", image, "::FES"}, {"mcopy", "-i", image, pref, "::FES/PREFS.JSN"}} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	firmware, c := newRPC(t, "")
	c.image, err = os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(firmware, c, Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(uint64(len(c.image) / 512))})
	if err != nil {
		t.Fatal(err)
	}
	v, err := fat.Mount(s)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"safe_area":7,"layout":"grid"}`)
	if err = v.WriteFile("FES/PREFS.JSN", data); err != nil {
		t.Fatal(err)
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	if err = v.WriteFile("FES/PREFS.JSN", data); !errors.Is(err, sdhci.ErrQuiesced) {
		t.Fatal("contained FAT write accepted", err)
	}
	if err = s.Resume(); err != nil {
		t.Fatal(err)
	}
	v, err = fat.Mount(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := v.ReadFile("FES/PREFS.JSN")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("remounted preferences", err, string(got))
	}
	if err = s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(image, c.image, 0600); err != nil {
		t.Fatal(err)
	}
	got, err = exec.Command("mtype", "-i", image, "::FES/PREFS.JSN").Output()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("independent FAT reader", err, string(got))
	}
}

type overrideCIDCard struct {
	*card
	cidWord uint32
}

func (o *overrideCIDCard) Write32(r, v uint32) {
	o.card.Write32(r, v)
	if r == command && v>>24 == 2 {
		o.regs[response] = o.cidWord
		o.regs[response+4] = o.cidWord
		o.regs[response+8] = o.cidWord
		o.regs[response+12] = o.cidWord
	}
}

func TestApplianceWritesConfigRejectedBeforeFirmwareOrMMIO(t *testing.T) {
	cpu := callFunc(func([7]uint64) ([4]uint64, error) {
		t.Fatal("invalid appliance write config contacted firmware")
		return [4]uint64{}, nil
	})
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "missing-no-socket-wp",
			cfg:  Config{InputClockHz: 200000000, AllowApplianceWrites: true},
			want: "requires NoSocketWriteProtect",
		},
		{
			name: "mutually-exclusive-write-card",
			cfg:  Config{InputClockHz: 200000000, WriteCard: expectedWriteCard(8192), AllowApplianceWrites: true, NoSocketWriteProtect: true},
			want: "mutually exclusive",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCard()
			s, err := Open(cpu, c, tc.cfg)
			if err == nil || s != nil || c.accesses != 0 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got s=%v err=%v accesses=%d, want %q", s, err, c.accesses, tc.want)
			}
		})
	}
}

func TestApplianceWritesInvalidDiscoveredIdentityRetiresLease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cidWord uint32
	}{
		{name: "all-zero", cidWord: 0x00000000},
		{name: "all-ff", cidWord: 0xffffffff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			firmware, c := newRPC(t, "")
			bad := &overrideCIDCard{card: c, cidWord: tc.cidWord}
			s, err := Open(firmware, bad, Config{
				InputClockHz:         200000000,
				AllowApplianceWrites: true,
				NoSocketWriteProtect: true,
			})
			if s == nil || !errors.Is(err, ErrRetired) ||
				(!strings.Contains(err.Error(), "invalid discovered writable card") &&
					!strings.Contains(err.Error(), "invalid card CID")) {
				t.Fatalf("got s=%v err=%v", s, err)
			}
			receipt, valid := s.LastReceipt()
			if valid || !receipt.Active || !c.active || firmware.stats[3] != 0 || len(c.written) != 0 || c.writing {
				t.Fatalf("invalid discovered card left unexpected state: receipt=%+v valid=%v active=%v stats=%v", receipt, valid, c.active, firmware.stats)
			}
		})
	}
}

func TestValidCardIdentity(t *testing.T) {
	base := expectedWriteCard(8192)
	if !validCardIdentity(base) {
		t.Fatalf("expected valid card identity %+v", base)
	}
	allFF := [15]byte{}
	for i := range allFF {
		allFF[i] = 0xff
	}
	for _, tc := range []struct {
		name string
		id   sdhci.Identity
	}{
		{name: "zero-cid", id: sdhci.Identity{Sectors: 8192}},
		{name: "all-ff-cid", id: sdhci.Identity{CID: allFF, Sectors: 8192}},
		{name: "too-small", id: sdhci.Identity{CID: base.CID, Sectors: 512}},
		{name: "unaligned", id: sdhci.Identity{CID: base.CID, Sectors: 8193}},
		{name: "too-large", id: sdhci.Identity{CID: base.CID, Sectors: 1<<32 + 1024}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if validCardIdentity(tc.id) {
				t.Fatalf("expected invalid identity for %s: %+v", tc.name, tc.id)
			}
		})
	}
}

func TestApplianceWritesPersistAndRejectReplacementCard(t *testing.T) {
	firmware, c := newRPC(t, "")
	c.regs[0x224] &^= 1 << 19
	s, err := Open(firmware, c, Config{
		InputClockHz:         200000000,
		AllowApplianceWrites: true,
		NoSocketWriteProtect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.Identity() != expectedWriteCard(8192) {
		t.Fatalf("identity=%+v", s.Identity())
	}
	data := bytes.Repeat([]byte{0x5a}, 512)
	if err := s.WriteSectors(4, data); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 512)
	if err := s.ReadSectors(4, got); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("readback err=%v equal=%v", err, bytes.Equal(got, data))
	}
	if err := s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	c.cid++
	if err := s.Resume(); !errors.Is(err, ErrRetired) {
		t.Fatalf("replacement card admitted on resume: %v", err)
	}
}
