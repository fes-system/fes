package tenfoot

import (
	"strings"
	"testing"
)

// On a folder both A and the details button open it, so the footer says
// "open"; only a file row offers "info".
func TestFirmwarePickerHintFollowsTheFocusedRow(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	app.mu.Lock()
	defer app.mu.Unlock()
	app.firmwarePickerOpen = true
	app.firmwarePickerRows = []FirmwarePickerRow{
		{Name: "..", Kind: firmwarePickerKindParent},
		{Name: "C64", Kind: firmwarePickerKindDir, Path: "/games/C64"},
		{Name: "kernal.bin", Kind: firmwarePickerKindFile, Size: 8192, Selectable: true},
	}
	app.firmwarePickerIndex = 1
	if hint := app.firmwarePickerSnapshotLocked().Hint; !strings.Contains(hint, " open") || strings.Contains(hint, "info") {
		t.Fatalf("folder hint = %q", hint)
	}
	app.firmwarePickerIndex = 0
	if hint := app.firmwarePickerSnapshotLocked().Hint; !strings.Contains(hint, "up a folder") || strings.Contains(hint, "info") {
		t.Fatalf("parent hint = %q", hint)
	}
	app.firmwarePickerIndex = 2
	if hint := app.firmwarePickerSnapshotLocked().Hint; !strings.Contains(hint, " import") || !strings.Contains(hint, " info") {
		t.Fatalf("file hint = %q", hint)
	}
}
