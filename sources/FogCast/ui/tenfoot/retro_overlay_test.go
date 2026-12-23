package tenfoot

import (
	"fmt"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// The pickers' footers grow with the retro grid's scale, so a status message
// (an import error, the folder being read) still shows above the button hint
// at every kit size.
func TestRetroPickerStatusFitsTheFooter(t *testing.T) {
	status := strings.Repeat("Could not import that file because the card is full. ", 3)
	for _, size := range [][2]int{{1024, 600}, {1280, 720}, {1920, 1080}} {
		for _, picker := range []string{"fw", "tape"} {
			t.Run(fmt.Sprintf("%s-%dx%d", picker, size[0], size[1]), func(t *testing.T) {
				app := newTestApp(nil, size[0], size[1])
				snap := app.Snapshot()
				snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
				snap.Screen.Layout(size[0], size[1])
				rows := []FirmwarePickerRow{{Name: "a.rom", Kind: "file", Selectable: true}, {Name: "b.rom", Kind: "file", Selectable: true}}
				var panel listPanel
				labels := map[string]gpuTexture{}
				if picker == "fw" {
					snap.FirmwarePicker = FirmwarePickerSnapshot{Open: true, Title: "Choose ROM", Path: "/media/usb0", Rows: rows, Status: status}
					panel, _ = firmwarePickerPanel(snap)
					drawFirmwarePicker(gfx.NewRecorder(), snap, labels, map[string]struct{}{})
				} else {
					snap.TapePicker = TapePickerSnapshot{Open: true, Title: "Insert tape", Current: "Empty", Rows: []TapePickerRow{{Name: "a.tap", Kind: "file", Selectable: true}}, Status: status}
					panel, _ = tapePickerPanel(snap)
					drawTapePicker(gfx.NewRecorder(), snap, labels, map[string]struct{}{})
				}
				for _, key := range []string{picker + "-status-0", picker + "-status-1", picker + "-hint"} {
					if labels[key].labelDisplay == "" {
						t.Fatalf("%s not drawn; footer %d px", key, panel.FooterH)
					}
				}
				if panel.Y+panel.H > snap.Screen.contentTop()+snap.Screen.contentHeight() {
					t.Fatalf("panel %+v runs past the content area", panel)
				}
			})
		}
	}
}
