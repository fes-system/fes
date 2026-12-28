package tenfoot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/kitdev"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// While a test job holds a kit in developer mode, Home's bottom bar names
// the job beside the kit's name. A long job name gives way to the button
// legend instead of being drawn over it.
func TestHomeBottomBarKeepsTheJobClearOfTheLegend(t *testing.T) {
	for _, size := range [][2]int{{1920, 1080}, {1366, 768}, {1024, 600}, {800, 480}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) { homeFooterFits(t, size[0], size[1]) })
	}
}

func homeFooterFits(t *testing.T, width, height int) {
	user := filepath.Join(t.TempDir(), "dev-user")
	store := kitdev.New(filepath.Join(t.TempDir(), "dev-mode.json"), user)
	if _, err := store.Set(kitdev.Settings{Enabled: true, Hold: true}); err != nil {
		t.Fatal(err)
	}
	job := "claude-atari-hdmi-pr1574-kit-b-x"
	if err := os.WriteFile(user, []byte(job+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := devModeAppSized(t, store, width, height)
	app.SetKitDisplay("fes-kit-native")
	app.mu.Lock()
	app.kitName = "FES-100 LIVING ROOM UPSTAIRS"
	app.publishKitNameLocked()
	app.mu.Unlock()
	readDevModeNow(app)
	snap := waitFor(t, app, "Home names the job", func(s Snapshot) bool {
		return roomTextHas(s, "Release kit") && roomTextHas(s, "FES-100 LIVING ROOM UPSTAIRS")
	})
	writeHomeScreenshot(t, snap, "home-footer-held")

	// The bottom bar is the last full-width rect drawn; its texts lie in it.
	var bar *rooms.Op
	for i := range snap.Room.Frame.Ops {
		op := &snap.Room.Frame.Ops[i]
		if op.Kind == rooms.OpRect && op.X == 0 && int(op.W) >= width && int(op.Y) > height*3/4 {
			bar = op
		}
	}
	if bar == nil {
		t.Fatal("no bottom bar drawn")
	}
	var legend, right *rooms.Op
	for i := range snap.Room.Frame.Ops {
		op := &snap.Room.Frame.Ops[i]
		if op.Kind != rooms.OpText || op.Y < bar.Y {
			continue
		}
		if op.Align == "right" {
			right = op
		} else if legend == nil || op.X < legend.X {
			legend = op
		}
	}
	if legend == nil || right == nil {
		t.Fatalf("bottom bar: legend %v, right %v", legend, right)
	}
	if !strings.Contains(right.Text, "FES-100 LIVING ROOM UPSTAIRS") {
		t.Fatalf("right text %q lost the kit name", right.Text)
	}
	legendEnd := legend.X + float32(gfx.MeasureTextWeight(legend.Text, legend.Size, legend.Face))
	rightStart := right.X - float32(gfx.MeasureTextWeight(right.Text, right.Size, right.Face))
	if rightStart < legendEnd {
		t.Fatalf("%q starts at %v, over the legend %q that ends at %v", right.Text, rightStart, legend.Text, legendEnd)
	}
}
