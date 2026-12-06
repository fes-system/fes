//go:build linux && !android

package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCDCHDMatchesCueEnvelope(t *testing.T) {
	for _, tool := range []string{"chdman", "prlimit"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is required for CHD extraction", tool)
		}
	}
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
			testCDCHDMatchesCueEnvelope(t, test.biosBytes, test.signature, test.open)
		})
	}
}

func testCDCHDMatchesCueEnvelope(t *testing.T, biosBytes int, signature string, open func(context.Context, string, string, string) (*PceCDImage, error)) {
	t.Helper()
	root := t.TempDir()
	bios := filepath.Join(root, "system.pce")
	cue := `FILE "disc.bin" BINARY
  TRACK 01 MODE1/2352
    INDEX 01 00:00:00
  TRACK 02 AUDIO
    INDEX 00 00:00:04
    INDEX 01 00:00:06
`
	for name, data := range map[string][]byte{
		"system.pce": bytes.Repeat([]byte{7}, biosBytes),
		"disc.cue":   []byte(cue),
		"disc.bin":   bytes.Repeat([]byte{1, 23, 45, 217}, 10*pceSectorBytes/4),
	} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "chdman", "createcd", "-i", "disc.cue", "-o", "disc.CHD", "-c", "none")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v\n%s", err, output)
	}
	raw, err := open(t.Context(), root, "disc.cue", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	chd, err := open(t.Context(), root, "disc.CHD", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer chd.Close()
	if raw.Size != chd.Size || raw.Digest != chd.Digest {
		t.Fatalf("normalized disc differs: CUE %d/%s, CHD %d/%s", raw.Size, raw.Digest, chd.Size, chd.Digest)
	}
	transferred, err := io.ReadAll(chd)
	if err != nil || int64(len(transferred)) != chd.Size || !bytes.HasPrefix(transferred, []byte(signature)) {
		t.Fatalf("stream after extraction cleanup: %d bytes, %v", len(transferred), err)
	}
}

func TestPceCHDHeaderRejectsNonCDAndOversizedImages(t *testing.T) {
	var valid [chdV5HeaderBytes]byte
	copy(valid[:8], "MComprHD")
	binary.BigEndian.PutUint32(valid[8:12], chdV5HeaderBytes)
	binary.BigEndian.PutUint32(valid[12:16], 5)
	binary.BigEndian.PutUint64(valid[32:40], 4*chdCDUnitBytes)
	binary.BigEndian.PutUint32(valid[56:60], 4*chdCDUnitBytes)
	binary.BigEndian.PutUint32(valid[60:64], chdCDUnitBytes)
	for _, tc := range []struct {
		name   string
		change func([]byte)
	}{
		{"non-CD units", func(h []byte) { binary.BigEndian.PutUint32(h[60:64], 512) }},
		{"parent", func(h []byte) { h[104] = 1 }},
		{"oversized geometry", func(h []byte) { binary.BigEndian.PutUint64(h[32:40], 450000*chdCDUnitBytes) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := valid
			tc.change(header[:])
			file := filepath.Join(t.TempDir(), "disc.chd")
			if err := os.WriteFile(file, header[:], 0600); err != nil {
				t.Fatal(err)
			}
			source, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			if err := checkPceCHD(source); err == nil {
				t.Fatal("invalid header was accepted")
			}
		})
	}
}
