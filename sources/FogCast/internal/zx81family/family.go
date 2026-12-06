// Package zx81family recognizes the machines built from the ZX81 shell for
// behaviour that still keys on core id: the rear expansion socket and the
// ROM BASIC SAVE path. Their names, order and detail lines come from each
// core's saved catalog entry (family_id "zx81"). These checks move to a
// versioned interface the cores declare (fes-system/fes#1).
package zx81family

// CoreIDs lists the ZX81-family core ids in setup order. The setup picker
// uses it only when no catalog entries are saved (TamaGo).
func CoreIDs() []string {
	return []string{"fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500"}
}

// Known reports whether coreID is a ZX81-family package.
func Known(coreID string) bool {
	for _, id := range CoreIDs() {
		if id == coreID {
			return true
		}
	}
	return false
}

// Saves reports whether coreID runs the ZX81 ROM BASIC SAVE path.
// The ZX80 compile uses $0207 as its cassette entry, so it has no tape write.
func Saves(coreID string) bool {
	switch coreID {
	case "fes.zx81", "fes.ts1000", "fes.ts1500":
		return true
	default:
		return false
	}
}
