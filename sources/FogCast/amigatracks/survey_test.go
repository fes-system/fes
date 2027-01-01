package amigatracks

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// TestSurvey converts every IPF in the ZIPs of ST_DIR. Not for main.
func TestSurvey(t *testing.T) {
	dir := os.Getenv("ST_DIR")
	if dir == "" {
		t.Skip()
	}
	zips, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
	disks, games := map[string]int{}, map[string]int{}
	for _, z := range zips {
		r, err := zip.OpenReader(z)
		if err != nil {
			fmt.Println("ERR", z, err)
			continue
		}
		worst := "ok"
		for _, f := range r.File {
			if !strings.EqualFold(filepath.Ext(f.Name), ".ipf") {
				continue
			}
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			image, err := AtariSTFromIPF(data)
			result, why := "ok", ""
			if err != nil {
				result = err.Error()
				_, tracks, _ := readIPF(data)
				odd := map[string][]string{}
				for n, tr := range tracks {
					if tr == nil {
						continue
					}
					if _, err := tr.stSectors(n / 2); err != nil {
						w := "odd"
						if len(tr.stMarks()) == 0 {
							w = "nosync"
						}
						odd[w] = append(odd[w], fmt.Sprintf("%d.%d", n/2, n%2))
					}
				}
				for w, l := range odd {
					if len(l) > 6 {
						l = append(l[:6], fmt.Sprintf("… %d", len(l)))
					}
					why += fmt.Sprint(w, l)
				}
			} else {
				g, _ := corepackage.AtariStGeometryForSize(int64(len(image)))
				why = fmt.Sprint(g)
				if !corepackage.ValidAtariStBase(image, true) {
					result = "ok but bpb"
				}
				_, tracks, _ := readIPF(data)
				for n := 160; n < len(tracks); n++ {
					if tracks[n] != nil {
						if s, err := tracks[n].stSectors(n / 2); err != nil || n >= 164 && len(s) != 0 {
							why += fmt.Sprintf(" past-end %d.%d nosync=%v", n/2, n%2, len(tracks[n].stMarks()) == 0)
						}
					}
				}
			}
			disks[result]++
			if worst == "ok" || result != "ok" && worst == "ok but bpb" {
				worst = result
			}
			fmt.Printf("%s | %s | %s\n", result, filepath.Base(f.Name), why)
		}
		games[worst]++
		r.Close()
	}
	fmt.Println("== disks", disks)
	fmt.Println("== games", games)
}
