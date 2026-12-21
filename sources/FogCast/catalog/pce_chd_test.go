package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/chd"
	"github.com/fes-system/fes/sources/software/protocol"
)

func copyFixtureCHD(t *testing.T, dstDir, dstName, fixtureName string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "internal", "chd", "testdata", fixtureName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, dstName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCDCHDNativeMatchesExpectedEnvelope(t *testing.T) {
	expectedBodySHABytes, err := os.ReadFile(filepath.Join("..", "internal", "chd", "testdata", "pce_expected.sha256"))
	if err != nil {
		t.Fatal(err)
	}
	wantRawSHA := strings.TrimSpace(string(expectedBodySHABytes))

	for _, test := range []struct {
		name      string
		biosBytes int
		signature string
		open      func(context.Context, string, string, string) (*PceCDImage, error)
	}{
		{"PC Engine CD", pceSystemCardBytes, "FESPCD2\x00", OpenPceCD},
		{"Sega CD", 128 << 10, "FESMCD1\x00", OpenMegaCD},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			bios := filepath.Join(root, "system.bin")
			if err := os.WriteFile(bios, bytes.Repeat([]byte{7}, test.biosBytes), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, codec := range []string{"none", "cdlz", "cdzl", "cdfl", "lzma", "zlib", "flac", "huff", "combo"} {
				t.Run(codec, func(t *testing.T) {
					name := "disc_" + codec + ".CHD"
					copyFixtureCHD(t, root, name, "pce_"+codec+".chd")
					img, err := test.open(t.Context(), root, name, bios)
					if err != nil {
						t.Fatalf("open %s: %v", name, err)
					}
					defer img.Close()
					body, err := io.ReadAll(img)
					if err != nil {
						t.Fatal(err)
					}
					if int64(len(body)) != img.Size {
						t.Fatalf("len = %d, want %d", len(body), img.Size)
					}
					if got := sha256.Sum256(body); hex.EncodeToString(got[:]) != img.Digest {
						t.Fatalf("digest mismatch")
					}
					if string(body[:8]) != test.signature {
						t.Fatalf("signature = %q, want %q", body[:8], test.signature)
					}
					wantFields := []uint32{
						4, 35,
						0, 0, 1,
						4, 6, 0,
						10, 12, 0,
						15, 15, 0,
					}
					for i, want := range wantFields {
						if got := binary.LittleEndian.Uint32(body[8+4*i:]); got != want {
							t.Fatalf("TOC field %d = %d, want %d", i, got, want)
						}
					}
					raw := body[16+4*12+test.biosBytes:]
					if got := sha256.Sum256(raw); hex.EncodeToString(got[:]) != wantRawSHA {
						t.Fatalf("raw stream sha256 = %x, want %s", got, wantRawSHA)
					}
				})
			}
		})
	}
}

func TestPceCHDRejectsInvalidAndUnsupportedImages(t *testing.T) {
	root := t.TempDir()
	bios := filepath.Join(root, "system.pce")
	if err := os.WriteFile(bios, bytes.Repeat([]byte{7}, pceSystemCardBytes), 0o600); err != nil {
		t.Fatal(err)
	}

	// MODE2_RAW track is unsupported on PC Engine CD / Mega CD.
	copyFixtureCHD(t, root, "mixed.chd", "mixed_cdzl.chd")
	if _, err := OpenPceCD(t.Context(), root, "mixed.chd", bios); err == nil {
		t.Fatal("expected MODE2_RAW CHD to be refused for PC Engine CD")
	}

	var valid [chd.HeaderV5Bytes]byte
	copy(valid[:8], "MComprHD")
	binary.BigEndian.PutUint32(valid[8:12], chd.HeaderV5Bytes)
	binary.BigEndian.PutUint32(valid[12:16], 5)
	binary.BigEndian.PutUint64(valid[32:40], 4*chd.FrameBytes)
	binary.BigEndian.PutUint32(valid[56:60], 4*chd.FrameBytes)
	binary.BigEndian.PutUint32(valid[60:64], chd.FrameBytes)
	for _, tc := range []struct {
		name   string
		change func([]byte)
	}{
		{"non-CD units", func(h []byte) { binary.BigEndian.PutUint32(h[60:64], 512) }},
		{"parent", func(h []byte) { h[104] = 1 }},
		{"oversized geometry", func(h []byte) {
			maxFrames := uint64((protocol.PceCDMaxBytes-pceSystemCardBytes)/pceSectorBytes) + 1000
			binary.BigEndian.PutUint64(h[32:40], maxFrames*chd.FrameBytes)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hdr := valid
			tc.change(hdr[:])
			name := "bad.chd"
			if err := os.WriteFile(filepath.Join(root, name), hdr[:], 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenPceCD(t.Context(), root, name, bios); err == nil {
				t.Fatalf("invalid CHD %s was accepted", tc.name)
			}
		})
	}
}

func TestPsxCHDTakesRawModeTwo(t *testing.T) {
	root := t.TempDir()
	bios := filepath.Join(root, "scph.bin")
	if err := os.WriteFile(bios, bytes.Repeat([]byte{9}, 512<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	copyFixtureCHD(t, root, "mixed.chd", "mixed_cdzl.chd")
	disc, err := OpenPsxCD(t.Context(), root, "mixed.chd", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	body, err := io.ReadAll(disc)
	sum := sha256.Sum256(body)
	if err != nil || int64(len(body)) != disc.Size || hex.EncodeToString(sum[:]) != disc.Digest {
		t.Fatalf("disc size/digest mismatch: %v", err)
	}
	if string(body[:8]) != "FESPSX1\x00" {
		t.Fatal("wrong raw disc signature")
	}
	// The fixture's Mode 1 and raw Mode 2 tracks are both data tracks.
	tracks := binary.LittleEndian.Uint32(body[8:])
	data := 0
	for i := uint32(0); i < tracks; i++ {
		if binary.LittleEndian.Uint32(body[16+12*i+8:]) == 1 {
			data++
		}
	}
	if data < 2 {
		t.Fatalf("expected the fixture's Mode 1 and raw Mode 2 data tracks, got %d of %d", data, tracks)
	}
	sectors := int64(binary.LittleEndian.Uint32(body[12:]))
	if int64(len(body)) != 16+12*int64(tracks)+512<<10+sectors*pceSectorBytes {
		t.Fatal("raw sectors do not follow the TOC and BIOS")
	}
}
