// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/internal/launchertest"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// useLauncherRoom makes the test launcher the app's Home and lists backend's
// catalog in serial's state.
func useLauncherRoom(t *testing.T, app *tenfoot.App, serial *ProgramSerialPlatform, backend *ProgramBackend) {
	t.Helper()
	launchertest.Use(t, app)
	if serial != nil {
		serial.SetCatalog(backend.CatalogGames)
	}
}

func launcherReady(s tenfoot.Snapshot) bool { return launchertest.Ready(s) }
