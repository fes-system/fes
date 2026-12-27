package main

import (
	"context"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/software/internal/kitmemory"
)

// kitBinaryName is the kit bundle's name for this binary. The bundle builds
// cmd/fogcast-api as bin/fogcast-kit, a multi-call binary: `fogcast-kit host`
// is the kit's FogCast host, which the base supervisor starts (#863 slice 5).
const kitBinaryName = "fogcast-kit"

// kitContentListen is where a kit serves its PIN-protected games page on
// the LAN.
const kitContentListen = ":8080"

// kitContentPageSettings saves whether that page asks for its PIN, beside
// the kit's other choices on the card's FAT.
const kitContentPageSettings = "/media/fat/fogcast/content-page.json"

// kitMain is fogcast-kit's entry point: `host [flags]` runs this API in kit
// mode, -kit -headless -content-listen :8080 plus flags.
func kitMain(ctx context.Context, args []string, stdout, stderr io.Writer, open openService) int {
	if len(args) > 0 && args[0] == "catalog" {
		return catalogMain(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "host" {
		kitmemory.SetLimit(kitmemory.Host)
		// Later flags win, so a -content-listen in args replaces the default.
		return run(ctx, append([]string{"-kit", "-headless", "-content-listen", kitContentListen}, args[1:]...), stdout, stderr, open)
	}
	fmt.Fprintln(stderr, "fogcast-kit: usage: fogcast-kit host [fogcast-api flags] | catalog schema|inspect|checkpoint|restore; the kit UI is fogcast-tenfoot")
	return 2
}
