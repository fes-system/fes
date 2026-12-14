// Package kitinstaller bridges catalogmanager's CoreInstaller contract to a local kitpackages.Store.
package kitinstaller

import (
	"bytes"
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
)

// KitStoreInstaller installs and selects verified archives in a kitpackages.Store.
type KitStoreInstaller struct {
	Store *kitpackages.Store
}

func (k KitStoreInstaller) InstallAndSelect(ctx context.Context, coreID string, archive []byte, inspection corepackage.Inspection, videoParts []corepackage.FactoryVideoPart) error {
	if len(videoParts) > 0 {
		return errors.New("catalog manager: kit store installer does not support video part companions")
	}
	if k.Store == nil {
		return errors.New("catalog manager: missing core package store")
	}
	installed, _, err := k.Store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		return err
	}
	if installed.PackageID != inspection.PackageID {
		return errors.New("catalog manager: installed package identity mismatch")
	}
	selections, err := k.Store.Selections(ctx)
	if err != nil {
		return err
	}
	expectedID := ""
	for _, sel := range selections {
		if sel.CoreID == coreID {
			expectedID = sel.PackageID
			break
		}
	}
	_, err = k.Store.Select(ctx, coreID, expectedID, installed.PackageID)
	return err
}
