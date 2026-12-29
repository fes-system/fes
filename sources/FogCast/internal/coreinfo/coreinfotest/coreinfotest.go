// Package coreinfotest holds catalog entries for tests: the official catalog's
// first-party cores as config/catalog-v2/official.toml publishes them (label,
// family, standing, release scope, firmware file and presentation), plus the
// Apple II, ColecoVision, RISC-V, SMS and SG-1000 cores the official catalog does not list.
package coreinfotest

import (
	_ "embed"
	"encoding/json"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

//go:embed cores.json
var coresJSON []byte

// Cores returns a fresh copy of the fixture entries.
func Cores() []corecatalog.CoreV2 {
	var out []corecatalog.CoreV2
	if err := json.Unmarshal(coresJSON, &out); err != nil {
		panic(err)
	}
	return out
}
