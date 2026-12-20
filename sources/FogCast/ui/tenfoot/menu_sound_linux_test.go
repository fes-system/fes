//go:build linux

package tenfoot

import (
	"testing"
	"time"
)

func TestMenuSoundsNativeKeyboardDispatchAndReentrancy(t *testing.T) {
	now := time.Unix(1700000000, 0)
	app := catalogApp(8)
	player := &recordingMenuAudioPlayer{app: app}
	app.SetMenuAudio(player)

	id := rawDeviceID(1)
	const (
		codeDown  uint16 = 108 // KEY_DOWN
		codeEnter uint16 = 28  // KEY_ENTER
		codeEsc   uint16 = 1   // KEY_ESC
	)
	app.mu.Lock()
	app.delegatedV2Active = true
	app.nativeKeyboardGeneration = 1
	if err := app.nativeUIRaw.replace(nativeRawBoundary{
		Publisher: [16]byte{1},
		Devices:   []nativeRawDevice{{ID: id}},
	}); err != nil {
		app.mu.Unlock()
		t.Fatal(err)
	}
	app.mu.Unlock()

	press := func(code uint16) {
		t.Helper()
		dec, err := app.recordNativeKeyboardEdge(1, nativeRawEdge{Device: id, Code: code, Down: true})
		if err != nil {
			t.Fatalf("recordNativeKeyboardEdge(down %d): %v", code, err)
		}
		if dec.UIAction == 0 {
			t.Fatalf("expected UIAction for code %d, got %+v", code, dec)
		}
		app.handleNativeKeyboardUIOnly(id, code, nativeKeyName(code), nativeHIDUsage(code), true, dec.UIAction, now)
		if _, err := app.recordNativeKeyboardEdge(1, nativeRawEdge{Device: id, Code: code, Down: false}); err != nil {
			t.Fatalf("recordNativeKeyboardEdge(up %d): %v", code, err)
		}
	}

	// Default off: initial presses stay silent.
	press(codeDown)
	press(codeEnter)
	press(codeEsc)
	if len(player.kinds) != 0 {
		t.Fatalf("expected 0 sounds with MenuSounds disabled, got %v", player.kinds)
	}

	// Enabled: initial UI presses emit move, confirm, back without holding App.mu.
	app.SetMenuSounds(true)
	press(codeDown)
	press(codeEnter)
	press(codeEsc)
	want := []MenuSoundKind{MenuSoundMove, MenuSoundConfirm, MenuSoundBack}
	if len(player.kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v", player.kinds, want)
	}
	for i := range want {
		if player.kinds[i] != want[i] {
			t.Fatalf("kinds[%d] = %s, want %s", i, player.kinds[i], want[i])
		}
	}
}
