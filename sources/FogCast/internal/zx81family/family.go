// Package zx81family recognizes the machines built from the ZX81 shell for
// Tenfoot setup behaviour that still keys on core id. The host picks ROM BASIC
// SAVE and the hardware room by declared interfaces instead. Their names, order and detail lines come from each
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
