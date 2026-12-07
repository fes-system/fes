// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
)

func TestStagedCoreRecordsMatchTheOfferedCoresInTheIndex(t *testing.T) {
	newProgramMenuFixtureContext(t, context.Background(), "", func(f *programMenuFixture) {
		ctx := context.Background()
		export := stagingCatalogExport(t, f)
		_, staged, err := buildStagedCatalog(ctx, export, []string{"first", "second"})
		if err != nil || len(staged) != 2 {
			t.Fatal(staged, err)
		}
		d := staged[0].Descriptor
		byPackage := corecatalog.CoreV2{CoreID: d.Core.ID, Label: "By package", ReleaseScope: corecatalog.ReleaseV1}
		byPackage.Artifact.PackageID = staged[0].PackageID
		byPackage.Compatibility.Platform = "other_board"
		byPlatform := corecatalog.CoreV2{CoreID: d.Core.ID, Label: "By platform"}
		byPlatform.Compatibility.Platform = d.Target.Platform
		other := corecatalog.CoreV2{CoreID: "fes.other", Label: "Not offered"}
		for name, tc := range map[string]struct {
			cores []corecatalog.CoreV2
			want  string
		}{
			"package":  {[]corecatalog.CoreV2{byPlatform, byPackage, other}, "By package"},
			"platform": {[]corecatalog.CoreV2{byPlatform, other}, "By platform"},
			"unlisted": {[]corecatalog.CoreV2{other}, ""},
		} {
			raw, err := StagedCoreRecords(ctx, export, []string{"first", "second"}, corecatalog.IndexV2{Cores: tc.cores}, corecatalog.OfficialSourceID)
			if err != nil {
				t.Fatal(name, err)
			}
			records, err := corecatalog.DecodeCoreRecords(raw)
			if err != nil {
				t.Fatal(name, err)
			}
			if tc.want == "" {
				if len(records) != 0 {
					t.Fatalf("%s: records for unlisted cores: %+v", name, records)
				}
				continue
			}
			// Both offered entries are one core; the first offered package decides.
			if len(records) != 1 || records[0].Core.Label != tc.want || records[0].PackageID != staged[0].PackageID || records[0].SourceID != corecatalog.OfficialSourceID {
				t.Fatalf("%s: %+v", name, records)
			}
		}
		if _, err := StagedCoreRecords(ctx, export, []string{"missing"}, corecatalog.IndexV2{}, corecatalog.OfficialSourceID); err == nil {
			t.Fatal("unknown export entry accepted")
		}
	})
}
