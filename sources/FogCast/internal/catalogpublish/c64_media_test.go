package catalogpublish

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestC64MediaChecksEachSelectedPackage(t *testing.T) {
	disk := corepackage.Interface{ID: "fes.media.c64-disk", Major: 1, Required: true}
	write := corepackage.Interface{ID: "fes.media.c64-disk-write", Major: 1, Required: true}
	tape := corepackage.Interface{ID: "fes.media.c64-tape", Major: 1, Required: true}
	optional := write
	optional.Required = false
	show := &corecatalog.PresentationV2{Shelf: true, Cassette: "Tape .tap"}
	for _, tc := range []struct {
		name, core string
		ifaces     []corepackage.Interface
		hints      *corecatalog.PresentationV2
		ext, want  string
	}{
		{"protected disk only", "fes.c64", []corepackage.Interface{disk}, nil, ".d64", ""},
		{"protected shelf", "fes.c64", []corepackage.Interface{disk, tape}, show, ".d64", write.ID},
		{"optional writer", "fes.c64", []corepackage.Interface{disk, optional, tape}, show, ".d64", write.ID},
		{"missing drive", "fes.c64", []corepackage.Interface{write, tape}, show, ".d64", write.ID},
		{"cassette label", "fes.c64", []corepackage.Interface{disk, write}, show, ".d64", tape.ID},
		{"tape extension", "fes.c64", []corepackage.Interface{disk}, nil, ".TAP", tape.ID},
		{"tape only", "fes.c64", []corepackage.Interface{disk, tape}, nil, ".tap", ""},
		{"both", "fes.c64", []corepackage.Interface{disk, write, tape}, show, ".tap", ""},
		{"other tape format", "fes.spectrum", nil, nil, ".tap", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := corepackage.Descriptor{
				Core:       corepackage.Core{ID: tc.core},
				ABI:        corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1},
				Target:     corepackage.Target{Platform: "de10_nano"},
				Interfaces: tc.ifaces,
			}
			err := checkC64Media(d, corecatalog.MediaProfileV2{Extensions: []string{tc.ext}}, tc.hints)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), d.Target.Platform) {
				t.Fatalf("want %s and platform, got %v", tc.want, err)
			}
		})
	}
}
