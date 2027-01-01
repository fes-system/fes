package amigatracks

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDensity lists, for every IPF of ST_DIR that converts, the tracks whose
// density names a protection or whose length is unusual, and the layout its
// boot sector names. ST_OUT: also write the images of the ZIPs that match
// ST_ONLY there. Not for main.
func TestDensity(t *testing.T) {
	dir := os.Getenv("ST_DIR")
	if dir == "" {
		t.Skip()
	}
	zips, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
	named := map[string]int{}
	for _, z := range zips {
		r, err := zip.OpenReader(z)
		if err != nil {
			continue
		}
		for _, f := range r.File {
			if !strings.EqualFold(filepath.Ext(f.Name), ".ipf") {
				continue
			}
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			image, err := AtariSTFromIPF(data)
			if err != nil {
				continue
			}
			name := filepath.Base(f.Name)
			var odd []string
			lengths, perTrack := map[int]int{}, map[int]int{}
			for at := 0; at+12 <= len(data); {
				kind, size := string(data[at:at+4]), int(binary.BigEndian.Uint32(data[at+4:]))
				b := data[at+12 : at+size]
				field := func(n int) int { return int(binary.BigEndian.Uint32(b[4*n:])) }
				at += size
				switch kind {
				case "IMGE":
					lengths[field(9)/500*500]++
					perTrack[field(10)]++
					if d := field(2); d != 2 && d != 1 || field(12) != 0 {
						odd = append(odd, fmt.Sprintf("%d.%d density=%d trackflags=%d cells=%d blocks=%d", field(0), field(1), d, field(12), field(9), field(10)))
					}
				case "DATA":
					at += field(0)
				}
			}
			result := "plain"
			if len(odd) != 0 {
				result = "NAMED"
			}
			named[result]++
			bpb := func(n int) int { return int(binary.LittleEndian.Uint16(image[n:])) }
			fmt.Printf("%s | %s | size=%d bpb total=%d spt=%d sides=%d | cells %v blocks %v | %d odd %v\n", result, name,
				len(image), bpb(19), bpb(24), bpb(26), lengths, perTrack, len(odd), odd[:min(len(odd), 6)])
			if out := os.Getenv("ST_OUT"); out != "" && strings.Contains(strings.ToLower(name), strings.ToLower(os.Getenv("ST_ONLY"))) {
				if err := os.WriteFile(filepath.Join(out, strings.TrimSuffix(name, filepath.Ext(name))+".st"), image, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		r.Close()
	}
	fmt.Println("== disks", named)
}
