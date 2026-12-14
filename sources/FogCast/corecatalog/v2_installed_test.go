package corecatalog

import (
	"strings"
	"testing"
)

func TestInstalledEntryPrefersPackageThenPlatform(t *testing.T) {
	de10 := CoreV2{CoreID: "fes.pong", Label: "Pong DE10"}
	de10.Compatibility.Platform = "de10_nano"
	de10.Artifact.PackageID = strings.Repeat("a", 64)
	de25 := CoreV2{CoreID: "fes.pong", Label: "Pong DE25"}
	de25.Compatibility.Platform = "de25_nano"
	idx := IndexV2{Cores: []CoreV2{de10, de25, {CoreID: "fes.other"}}}
	if got, ok := InstalledEntry(idx, "fes.pong", strings.Repeat("a", 64), "de25_nano"); !ok || got.Label != "Pong DE10" {
		t.Fatalf("package match: %+v %v", got, ok)
	}
	if got, ok := InstalledEntry(idx, "fes.pong", strings.Repeat("b", 64), "de25_nano"); !ok || got.Label != "Pong DE25" {
		t.Fatalf("platform match: %+v %v", got, ok)
	}
	if _, ok := InstalledEntry(idx, "fes.pong", "", ""); ok {
		t.Fatal("two platforms and no platform known picked an entry")
	}
	if _, ok := InstalledEntry(idx, "fes.pong", "", "mister"); ok {
		t.Fatal("other platform picked an entry")
	}
}

func TestCoreRecordsRoundTripAndRefuseBadFiles(t *testing.T) {
	records := []CoreRecord{{SourceID: OfficialSourceID, PackageID: strings.Repeat("c", 64), Core: CoreV2{CoreID: "fes.pong", Label: "Pong", ReleaseScope: "v1"}}}
	raw, err := EncodeCoreRecords(records)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCoreRecords(raw)
	if err != nil || len(got) != 1 || got[0].Core.Label != "Pong" || got[0].PackageID != records[0].PackageID {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	newer := strings.Replace(string(raw), `"label":"Pong"`, `"label":"Pong","future_field":1`, 1)
	if _, err := DecodeCoreRecords([]byte(newer)); err != nil {
		t.Fatalf("unknown entry field refused: %v", err)
	}
	empty, err := EncodeCoreRecords(nil)
	if err != nil || !strings.Contains(string(empty), `"records":[]`) {
		t.Fatalf("empty records: %s %v", empty, err)
	}
	for name, bad := range map[string]string{
		"scope":     strings.Replace(string(raw), CoreRecordsScope, "other", 1),
		"format":    strings.Replace(string(raw), `"format":1`, `"format":2`, 1),
		"core id":   strings.Replace(string(raw), `"fes.pong"`, `"Pong"`, 1),
		"trailing":  string(raw) + "{}",
		"duplicate": strings.Replace(string(raw), `]}`, `,`+string(raw[strings.Index(string(raw), `{"source_id"`):strings.LastIndex(string(raw), `]}`)])+`]}`, 1),
	} {
		if _, err := DecodeCoreRecords([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := EncodeCoreRecords(append(records, records[0])); err == nil {
		t.Fatal("encoded duplicate core ids")
	}
}
