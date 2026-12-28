package protocol

import (
	"encoding/binary"
	"net/http"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// chs encodes an LBA in the three-byte MBR form for heads/sectors, with a
// cylinder past 1023 written as 1023 the way partitioning tools do.
func chs(lba, heads, sectors uint32) [3]byte {
	c, h, s := lba/(heads*sectors), lba/sectors%heads, lba%sectors+1
	if c > 1023 {
		c, h, s = 1023, heads-1, sectors
	}
	return [3]byte{byte(h), byte(s) | byte(c>>8)<<6, byte(c)}
}

type partition struct{ start, end, heads, sectors uint32 }

// mbr builds a master boot record whose entries a tool wrote for each
// partition's geometry.
func mbr(partitions ...partition) []byte {
	data := make([]byte, 512)
	for i, p := range partitions {
		entry := data[446+16*i : 462+16*i]
		entry[4] = 0x06 // FAT16
		first, last := chs(p.start, p.heads, p.sectors), chs(p.end, p.heads, p.sectors)
		copy(entry[1:4], first[:])
		copy(entry[5:8], last[:])
		binary.LittleEndian.PutUint32(entry[8:], p.start)
		binary.LittleEndian.PutUint32(entry[12:], p.end-p.start+1)
	}
	data[510], data[511] = 0x55, 0xaa
	return data
}

func TestInferDiskGeometry(t *testing.T) {
	const mib = 1 << 20
	lbaOnly := mbr(partition{63, 64*mib/512 - 1, 16, 63})
	for _, at := range []int{447, 448, 449, 451, 452, 453} {
		lbaOnly[at] = 0
	}
	for _, tc := range []struct {
		name string
		mbr  []byte
		size int64
		want DiskGeometry
	}{
		{"dos-fdisk-cylinder-aligned", mbr(partition{63, 130*16*63 - 1, 16, 63}), 64 * mib, DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}},
		// 204800 sectors are 203 cylinders and 176 sectors: the end is
		// mid-cylinder, and its end CHS alone would read 3 heads, 50 sectors.
		{"end-at-last-lba", mbr(partition{63, 100*mib/512 - 1, 16, 63}), 100 * mib, DiskGeometry{Cylinders: 203, Heads: 16, SectorsPerTrack: 63}},
		// Its CHS fields also fit 18..28 heads; only 16 can be reported.
		{"mib-aligned-16-63", mbr(partition{2048, 32*mib/512 - 1, 16, 63}), 32 * mib, DiskGeometry{Cylinders: 65, Heads: 16, SectorsPerTrack: 63}},
		{"small-geometry", mbr(partition{17, 30*4*17 - 1, 4, 17}), 1 * mib, DiskGeometry{Cylinders: 30, Heads: 4, SectorsPerTrack: 17}},
		{"two-partitions", mbr(partition{63, 50*16*63 - 1, 16, 63}, partition{50 * 16 * 63, 130*16*63 - 1, 16, 63}), 64 * mib, DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}},
		// Past cylinder 1023 every CHS reads 1023; 2..7 heads fit, and the
		// end's own heads and sectors pick 4/32.
		{"cylinder-overflow", mbr(partition{32, 128*mib/512 - 1, 4, 32}), 128 * mib, DiskGeometry{Cylinders: 2048, Heads: 4, SectorsPerTrack: 32}},
		{"lba-only-entry", lbaOnly, 64 * mib, DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}},
		{"no-signature", make([]byte, 512), 32 * mib, DiskGeometry{Cylinders: 65, Heads: 16, SectorsPerTrack: 63}},
		{"empty-table", mbr(), 2 * mib, DiskGeometry{Cylinders: 4, Heads: 16, SectorsPerTrack: 63}},
		// The cylinder count is capped at 16383 and never exceeds the image.
		{"cylinder-cap", mbr(partition{1, 128*mib/512 - 1, 1, 1}), 128 * mib, DiskGeometry{Cylinders: 16383, Heads: 1, SectorsPerTrack: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InferDiskGeometry(tc.mbr, tc.size)
			if err != nil || got != tc.want || !got.Valid(tc.size) {
				t.Fatalf("got %+v %v, want %+v", got, err, tc.want)
			}
		})
	}
	mismatched := mbr(partition{63, 64*mib/512 - 1, 16, 63})
	mismatched[453] = 3 // end cylinder 3 cannot be the last LBA
	misaligned := mbr(partition{63, 64*mib/512 - 1, 16, 63}, partition{0, 999, 16, 63})
	misaligned[462+5], misaligned[462+6], misaligned[462+7] = 15, 63, 0 // the old end-head reading
	for _, tc := range []struct {
		name, want string
		mbr        []byte
		size       int64
	}{
		{"util-linux-255-63", "written for 255 heads and 63 sectors per track", mbr(partition{2048, 16*mib/512 - 1, 255, 63}), 16 * mib},
		{"util-linux-255-63-64mib", "written for 255 heads and 63 sectors per track", mbr(partition{2048, 64*mib/512 - 1, 255, 63}), 64 * mib},
		// Inside cylinder 0, 33..255 heads all fit and none is named.
		{"util-linux-cylinder-0", "written for more than 16 heads", mbr(partition{63, 2047, 255, 63}), 1 * mib},
		{"chs-disagrees-with-lba", "match no geometry", mismatched, 64 * mib},
		{"entries-disagree", "match no geometry", misaligned, 64 * mib},
		// Wholly inside cylinder 0 with 63 sectors, any head count above 1
		// fits, and the end's own 2 heads and 38 sectors do not.
		{"ambiguous", "more than one geometry", mbr(partition{63, 100, 16, 63}), 1 * mib},
		{"partial-sector", "1 to 128 MiB", nil, 1*mib + 1},
		{"oversize", "1 to 128 MiB", nil, 129 * mib},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InferDiskGeometry(tc.mbr, tc.size)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %+v %v, want an error naming %q", got, err, tc.want)
			}
		})
	}
}

func TestDiskGeometryHeaderAndLimits(t *testing.T) {
	g := DiskGeometry{Cylinders: 260, Heads: 16, SectorsPerTrack: 63}
	if parsed, ok := ParseDiskGeometry(g.String()); !ok || parsed != g || !g.Valid(128<<20) {
		t.Fatalf("round trip %v %v", parsed, ok)
	}
	for _, bad := range []string{"", "0/16/63", "520/16", "520/16/63/1", "0520/16/63", "520/16/x", "99999999/1/1"} {
		if parsed, ok := ParseDiskGeometry(bad); ok && parsed.Valid(128<<20) {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, bad := range []DiskGeometry{{Cylinders: 16384, Heads: 1, SectorsPerTrack: 1}, {Cylinders: 1, Heads: 17, SectorsPerTrack: 1}, {Cylinders: 1, Heads: 1, SectorsPerTrack: 64}, {Cylinders: 1000, Heads: 16, SectorsPerTrack: 63}} {
		if bad.Valid(64 << 20) {
			t.Errorf("%+v accepted", bad)
		}
	}
	// DE25 paged ATA translation suffix round-trips and 2 GiB limits.
	g2 := DiskGeometry{Cylinders: 4161, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLBA}
	if g2.String() != "4161/16/63/lba" {
		t.Fatalf("unexpected header %q", g2.String())
	}
	if parsed, ok := ParseDiskGeometry(g2.String()); !ok || parsed != g2 || !g2.ValidFor(AtaDiskPagedMaxBytes, AtaDiskPagedMaxBytes) || g2.Valid(64<<20) {
		t.Fatalf("2 GiB LBA round trip failed: %+v %v", parsed, ok)
	}
	gLarge := DiskGeometry{Cylinders: 2080, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLarge}
	if parsed, ok := ParseDiskGeometry(gLarge.String()); !ok || parsed != gLarge || gLarge.String() != "2080/16/63/large" {
		t.Fatalf("1 GiB LARGE round trip failed: %+v %v", parsed, ok)
	}
}

func TestInferDiskGeometryPaged2GiB(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		name string
		mbr  []byte
		size int64
		want DiskGeometry
	}{
		{"unpartitioned-504mib-none", mbr(), 504 * mib, DiskGeometry{Cylinders: 1024, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationNone}},
		{"unpartitioned-512mib-large", mbr(), 512 * mib, DiskGeometry{Cylinders: 1040, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLarge}},
		{"unpartitioned-1gib-large", mbr(), 1024 * mib, DiskGeometry{Cylinders: 2080, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLarge}},
		{"unpartitioned-1536mib-lba", mbr(), 1536 * mib, DiskGeometry{Cylinders: 3120, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLBA}},
		{"unpartitioned-2gib-lba", mbr(), 2048 * mib, DiskGeometry{Cylinders: 4161, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLBA}},
		{"mbr-512mib-32-63-large", mbr(partition{63, 520*32*63 - 1, 32, 63}), 512 * mib, DiskGeometry{Cylinders: 1040, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLarge}},
		{"mbr-1gib-64-63-large", mbr(partition{63, 520*64*63 - 1, 64, 63}), 1024 * mib, DiskGeometry{Cylinders: 2080, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLarge}},
		{"mbr-2gib-128-63-lba", mbr(partition{63, 520*128*63 - 1, 128, 63}), 2048 * mib, DiskGeometry{Cylinders: 4161, Heads: 16, SectorsPerTrack: 63, Translation: AtaDiskTranslationLBA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InferDiskGeometryFor(tc.mbr, tc.size, AtaDiskPagedMaxBytes)
			if err != nil || got != tc.want || !got.ValidFor(tc.size, AtaDiskPagedMaxBytes) {
				t.Fatalf("got %+v %v, want %+v", got, err, tc.want)
			}
		})
	}
	// AmigaVision's disk: no master boot record, 19,914 cylinders, and nothing
	// past its last one.
	const large = 19914 * 16 * 63 * 512
	got, err := InferDiskGeometryFor(mbr(), large, AtaDiskLargeMaxBytes)
	if err != nil || got.Cylinders != 19914 || got.Heads != 16 || got.SectorsPerTrack != 63 || got.ValidFor(large, AtaDiskPagedMaxBytes) {
		t.Fatalf("large disk geometry %+v %v", got, err)
	}
	if got, err := InferDiskGeometryFor(mbr(), AtaDiskLargeMaxBytes, AtaDiskLargeMaxBytes); err != nil || got.Cylinders != 65535 {
		t.Fatalf("largest disk geometry %+v %v", got, err)
	}
	if AdmitAtaDiskSizeFor(AtaDiskLargeMaxBytes+512, AtaDiskLargeMaxBytes) || !AdmitHardDiskImportSize(large) || AdmitHardDiskImportSize(AtaDiskLargeMaxBytes+512) || !AdmitStagedDiskImageSize(large) {
		t.Fatal("large disk size bounds")
	}
	if _, err := InferDiskGeometryFor(mbr(), AtaDiskPagedMaxBytes+512, AtaDiskPagedMaxBytes); err == nil {
		t.Fatal("accepted > 2 GiB disk")
	}
}

// Kickstart 3.1 reads an Amiga disk by cylinder, so a sector past the last
// whole cylinder cannot be read.
func TestAmigaDiskGeometryCoversTheImage(t *testing.T) {
	const mib = 1 << 20
	disk := func(sector int) []byte {
		start := make([]byte, DiskStartBytes)
		copy(start[sector*int(AtaDiskSectorBytes):], "RDSK")
		return start
	}
	for _, tc := range []struct {
		start    []byte
		size     int64
		maxBytes int64
		want     DiskGeometry
	}{
		{disk(0), 64 * mib, AtaDiskLargeMaxBytes, DiskGeometry{Cylinders: 256, Heads: 16, SectorsPerTrack: 32}},
		{disk(15), 64 * mib, AtaDiskPagedMaxBytes, DiskGeometry{Cylinders: 256, Heads: 16, SectorsPerTrack: 32}},
		{disk(0), 2048 * mib, AtaDiskPagedMaxBytes, DiskGeometry{Cylinders: 8192, Heads: 16, SectorsPerTrack: 32}},
		{disk(0), 100 * 1008 * 512, AtaDiskLargeMaxBytes, DiskGeometry{Cylinders: 100, Heads: 16, SectorsPerTrack: 63}},
		{disk(0), 19914 * 1008 * 512, AtaDiskLargeMaxBytes, DiskGeometry{Cylinders: 19914, Heads: 16, SectorsPerTrack: 63}},
		{disk(0), AtaDiskLargeMaxBytes, AtaDiskLargeMaxBytes, DiskGeometry{Cylinders: 65535, Heads: 16, SectorsPerTrack: 63}},
		// Not an Amiga disk: as before.
		{make([]byte, DiskStartBytes), 64 * mib, AtaDiskLargeMaxBytes, DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}},
	} {
		got, err := InferDiskGeometryFor(tc.start, tc.size, tc.maxBytes)
		if err != nil || got != tc.want || !got.ValidFor(tc.size, tc.maxBytes) {
			t.Errorf("%d bytes: got %+v %v, want %+v", tc.size, got, err, tc.want)
		}
	}
	// Any other whole number of MiB up to 8 GiB is covered to its last sector.
	for size := int64(mib); size <= 8192*mib; size += 7 * mib {
		g, err := InferDiskGeometryFor(disk(1), size, AtaDiskLargeMaxBytes)
		if covered := int64(g.Cylinders) * int64(g.Heads) * int64(g.SectorsPerTrack) * AtaDiskSectorBytes; err != nil || covered != size {
			t.Fatalf("%d bytes: %+v covers %d, %v", size, g, covered, err)
		}
	}
}

func TestMachineSettings(t *testing.T) {
	if d := DefaultMachineSettings(); !d.Valid() || d.String() != "0,0,0,0,544,7,1" {
		t.Fatalf("defaults %+v", d)
	}
	good := MachineSettings{Preset: 3, Frequency: 250, CodeProfile: 1, Turbo: 1, SBBase: 0x240, SBIRQ: 5, SBDMA: 1}
	if parsed, ok := ParseMachineSettings(good.String()); !ok || parsed != good || !good.Valid() {
		t.Fatalf("round trip %+v %v", parsed, ok)
	}
	withGameport := MachineSettings{Preset: 3, Frequency: 250, CodeProfile: 1, Turbo: 1, SBBase: 0x240, SBIRQ: 5, SBDMA: 1, Gameport: 2}
	if withGameport.String() != "3,250,1,1,576,5,1,2" {
		t.Fatalf("gameport header %q", withGameport.String())
	}
	if parsed, ok := ParseMachineSettings(withGameport.String()); !ok || parsed != withGameport || !withGameport.Valid() {
		t.Fatalf("gameport round trip %+v %v", parsed, ok)
	}
	bad := []MachineSettings{
		{Preset: 8, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{Frequency: 250, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{Preset: 1, Frequency: 9, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{Preset: 1, Frequency: 1001, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{CodeProfile: 2, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{Turbo: 2, SBBase: 0x220, SBIRQ: 7, SBDMA: 1},
		{SBBase: 0x230, SBIRQ: 7, SBDMA: 1},
		{SBBase: 0x220, SBIRQ: 9, SBDMA: 1},
		{SBBase: 0x220, SBIRQ: 4, SBDMA: 1},
		{SBBase: 0x220, SBIRQ: 7, SBDMA: 3},
		{SBBase: 0x220, SBIRQ: 7, SBDMA: 1, Gameport: 3},
	}
	for _, m := range bad {
		if m.Valid() {
			t.Errorf("%+v accepted", m)
		}
	}
	for _, irq := range []uint16{2, 3, 5, 7} {
		if m := (MachineSettings{SBBase: 0x220, SBIRQ: irq, SBDMA: 1}); !m.Valid() {
			t.Errorf("IRQ %d refused", irq)
		}
	}
	for _, header := range []string{"0,0,0,0,544,7", "0,0,0,0,544,7,1,0,0", "0,0,0,0,0544,7,1", "0,0,0,0,544,7,-1", "0,0,0,0,544,7,70000"} {
		if _, ok := ParseMachineSettings(header); ok {
			t.Errorf("%q parsed", header)
		}
	}
}

func TestLibraryMachineHeaders(t *testing.T) {
	h := http.Header{}
	if b, ok := LibraryMachineHeaders(h); b != nil || !ok {
		t.Fatal("absent binding")
	}
	disk := &StagedDisk{SHA256: "ab" + "cd0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab", Size: 64 << 20,
		Geometry: DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}}
	LibraryMachineBinding{GameID: "ultima-vi", Disk: disk}.SetHeaders(h)
	b, ok := LibraryMachineHeaders(h)
	if !ok || b == nil || b.GameID != "ultima-vi" || b.Disk == nil || b.Disk.SHA256 != disk.SHA256 || b.Disk.Geometry != disk.Geometry || b.Disk.Size != 0 {
		t.Fatalf("round trip %+v %v", b, ok)
	}
	h.Del(LibraryGameHeader)
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("disk without game accepted")
	}
	h = http.Header{}
	h.Set(LibraryGameHeader, "Bad Game")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("invalid game accepted")
	}
}

func TestComputer11Media(t *testing.T) {
	if !ComputerABI(ComputerABIID, 1, 0) || !ComputerABI(ComputerABIID, 1, 1) || ComputerABI(ComputerABIID, 1, 2) {
		t.Fatal("fes.computer minors")
	}
	descriptor := corepackage.Descriptor{ABI: corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 1}}
	for _, i := range []RuntimeContract{AtaDiskInterface(), PersistenceWordsInterface(), Pc386MachineInterface()} {
		descriptor.Interfaces = append(descriptor.Interfaces, corepackage.Interface{ID: i.ID, Major: int64(i.Major), Minor: int64(i.Minor), Required: true})
	}
	if !DeclaresAtaDisk(descriptor) || !DeclaresPc386Machine(descriptor) {
		t.Fatal("pc386 declarations")
	}
	media := DeclaredCoreMediaCapabilities(descriptor)
	if len(media) != 1 || media[0].Role != HardDiskRole || media[0].MaxBytes != 128<<20 || media[0].MinBytes != 1<<20 || *media[0].Unit != 0 {
		t.Fatalf("media %+v", media)
	}
	if DeclaresDiskMedia(descriptor) {
		t.Fatal("the hard disk is not a removable disk")
	}
	descriptor.ABI.Minor = 0
	if DeclaresAtaDisk(descriptor) {
		t.Fatal("1.0 cannot declare the disk")
	}
	saveable := false
	unit := MediaUnitStatus{Unit: 0, Interface: AtaDiskInterface(), MinBytes: 1 << 20, MaxBytes: 128 << 20, ChunkBytes: 65536,
		State: MediaUnitEmpty, Saveable: &saveable}
	if !unit.Valid() {
		t.Fatal("ata unit refused")
	}
	unit.ChunkBytes = 512
	if unit.Valid() {
		t.Fatal("512-byte ata chunks accepted")
	}
}
