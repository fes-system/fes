package corecatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// InstalledEntry picks the index entry for an installed core. An index may
// list one core id per platform, so the entry naming the installed package
// wins, then the single entry for the target's platform. With no platform
// known, only an index with a single entry for the core id is used.
func InstalledEntry(idx IndexV2, coreID, packageID, platform string) (CoreV2, bool) {
	var candidates []CoreV2
	for _, entry := range idx.Cores {
		if entry.CoreID != coreID {
			continue
		}
		if packageID != "" && entry.Artifact.PackageID == packageID {
			return entry, true
		}
		candidates = append(candidates, entry)
	}
	if platform == "" {
		if len(candidates) == 1 {
			return candidates[0], true
		}
		return CoreV2{}, false
	}
	var match []CoreV2
	for _, entry := range candidates {
		if entry.Compatibility.Platform == platform {
			match = append(match, entry)
		}
	}
	if len(match) == 1 {
		return match[0], true
	}
	return CoreV2{}, false
}

// CoreRecord is the verified catalog entry of one installed core and the
// source and package it was matched for.
type CoreRecord struct {
	SourceID  string `json:"source_id"`
	PackageID string `json:"package_id"`
	// Installed says that the core is on the FES, so a launcher lists it even
	// when its catalog holds it back. Removing the core clears it.
	Installed bool   `json:"installed,omitempty"`
	Core      CoreV2 `json:"core"`
}

// CoreRecordsScope names the file a host writes beside cores it stages for a
// launcher with no catalog client (TamaGo): the entries it matched from a
// verified index, read back offline instead of fetching the catalog.
const CoreRecordsScope = "fes-core-records-v1"

// MaxCoreRecordsBytes bounds an encoded core records file.
const MaxCoreRecordsBytes = 64 << 10

type coreRecords struct {
	Format  int          `json:"format"`
	Scope   string       `json:"scope"`
	Records []CoreRecord `json:"records"`
}

// EncodeCoreRecords writes records as a bounded core records file.
func EncodeCoreRecords(records []CoreRecord) ([]byte, error) {
	if err := checkCoreRecords(records); err != nil {
		return nil, err
	}
	if records == nil {
		records = []CoreRecord{}
	}
	raw, err := json.Marshal(coreRecords{Format: 1, Scope: CoreRecordsScope, Records: records})
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxCoreRecordsBytes {
		return nil, fmt.Errorf("core records: %d bytes exceed the %d byte bound", len(raw), MaxCoreRecordsBytes)
	}
	return raw, nil
}

// DecodeCoreRecords reads a core records file. Unknown fields inside an entry
// are ignored, so a launcher keeps reading records written by a newer host.
func DecodeCoreRecords(raw []byte) ([]CoreRecord, error) {
	if len(raw) > MaxCoreRecordsBytes {
		return nil, errors.New("core records: file exceeds its bound")
	}
	var file coreRecords
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("core records: %w", err)
	}
	if dec.More() {
		return nil, errors.New("core records: trailing data")
	}
	if file.Format != 1 || file.Scope != CoreRecordsScope {
		return nil, errors.New("core records: unsupported format")
	}
	if err := checkCoreRecords(file.Records); err != nil {
		return nil, err
	}
	return file.Records, nil
}

func checkCoreRecords(records []CoreRecord) error {
	seen := map[string]bool{}
	for _, r := range records {
		if !coreV2RE.MatchString(r.Core.CoreID) {
			return fmt.Errorf("core records: invalid core id %q", r.Core.CoreID)
		}
		if seen[r.Core.CoreID] {
			return fmt.Errorf("core records: duplicate core id %q", r.Core.CoreID)
		}
		if err := validateOptionsV2(r.Core); err != nil {
			return fmt.Errorf("core records: %s options: %w", r.Core.CoreID, err)
		}
		seen[r.Core.CoreID] = true
	}
	return nil
}
