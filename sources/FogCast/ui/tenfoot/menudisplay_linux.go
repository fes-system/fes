//go:build linux

package tenfoot

import (
	"context"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func runMenuDisplay(ctx context.Context, opts Options) error {
	if homeRooms, _ := parseHomePref(opts.Home); homeRooms {
		go rooms.PrepareDrawAssets()
	}
	dev, err := openChangeDrivenMenu(opts.MenuSocket)
	if err != nil {
		return err
	}
	defer dev.Close()
	return runDirectDisplay(ctx, opts, dev, "menu-display")
}
