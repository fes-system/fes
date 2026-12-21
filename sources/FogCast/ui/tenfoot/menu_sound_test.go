package tenfoot

import (
	"math"
	"strings"
	"testing"
	"time"
)

type recordingMenuAudioPlayer struct {
	app   *App
	kinds []MenuSoundKind
	pcms  [][]int16
}

func (p *recordingMenuAudioPlayer) PlayMenuSound(kind MenuSoundKind, pcm []int16) {
	// Verify App.mu is NOT held while invoking MenuAudioPlayer (zero deadlock).
	if p.app != nil {
		_ = p.app.Snapshot()
	}
	p.kinds = append(p.kinds, kind)
	p.pcms = append(p.pcms, append([]int16(nil), pcm...))
}

func TestMenuSoundPCMWaveforms(t *testing.T) {
	if got := MenuSoundPCM(MenuSoundNone); got != nil {
		t.Fatalf("MenuSoundPCM(None) = %v, want nil", got)
	}
	for _, kind := range []MenuSoundKind{MenuSoundMove, MenuSoundConfirm, MenuSoundBack} {
		pcm := MenuSoundPCM(kind)
		if len(pcm) == 0 || len(pcm)%2 != 0 {
			t.Fatalf("%s: bad length %d", kind, len(pcm))
		}
		var sumSq float64
		var peak int16
		for _, s := range pcm {
			sumSq += float64(s) * float64(s)
			abs := s
			if abs < 0 {
				abs = -abs
			}
			if abs > peak {
				peak = abs
			}
		}
		rms := math.Sqrt(sumSq / float64(len(pcm)))
		if rms < 500 {
			t.Fatalf("%s: rms too low: %.2f", kind, rms)
		}
		if peak > 16000 {
			t.Fatalf("%s: peak too high: %d", kind, peak)
		}
		for _, edge := range []int16{pcm[0], pcm[1], pcm[len(pcm)-2], pcm[len(pcm)-1]} {
			if edge < -100 || edge > 100 {
				t.Fatalf("%s: waveform edge %d not smoothly enveloped near 0", kind, edge)
			}
		}
		// Mutating returned slice must not affect subsequent calls.
		saved := pcm[len(pcm)/2]
		pcm[len(pcm)/2] = 12345
		again := MenuSoundPCM(kind)
		if again[len(again)/2] != saved {
			t.Fatalf("%s: MenuSoundPCM returned shared backing array", kind)
		}
	}
}

func TestMenuSoundsDefaultOffAndPreferenceRoundTrip(t *testing.T) {
	now := time.Unix(1700000000, 0)
	store := &testPreferenceStore{data: []byte(`{"layout":"grid"}`)}
	app := catalogApp(8)
	if err := app.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	if app.Snapshot().MenuSounds {
		t.Fatal("MenuSounds must default to off")
	}
	player := &recordingMenuAudioPlayer{app: app}
	app.SetMenuAudio(player)

	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "menu-sounds", now)
	row := settingsRowByID(t, app, "menu-sounds")
	if row.Value != "Off" {
		t.Fatalf("menu-sounds row = %#v, want Value=Off", row)
	}

	// Turning Menu Sounds ON immediately plays a confirm blip.
	app.HandleCommand(CmdSelect, now)
	if !app.Snapshot().MenuSounds {
		t.Fatal("expected MenuSounds=true after toggling row")
	}
	if settingsRowByID(t, app, "menu-sounds").Value != "On" {
		t.Fatalf("menu-sounds row = %#v, want Value=On", settingsRowByID(t, app, "menu-sounds"))
	}
	if len(player.kinds) != 1 || player.kinds[0] != MenuSoundConfirm {
		t.Fatalf("expected confirm blip when enabling MenuSounds, got %v", player.kinds)
	}
	if !strings.Contains(string(store.data), `"menu_sounds":true`) && !strings.Contains(string(store.data), `"menu_sounds": true`) {
		t.Fatalf("expected menu_sounds persisted in prefs JSON, got %s", store.data)
	}

	// Recreating App with the persisted PreferenceStore restores MenuSounds=true.
	restored := catalogApp(8)
	if err := restored.SetPreferenceStore(store); err != nil {
		t.Fatal(err)
	}
	if !restored.Snapshot().MenuSounds {
		t.Fatal("recreated App did not restore MenuSounds=true")
	}
}

func TestMenuSoundsPlaybackGatingAndReentrancy(t *testing.T) {
	now := time.Unix(1700000000, 0)
	app := catalogApp(8)
	player := &recordingMenuAudioPlayer{app: app}
	app.SetMenuAudio(player)

	// Disabled by default: zero sounds emitted.
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	if len(player.kinds) != 0 {
		t.Fatalf("expected 0 sounds when disabled, got %v", player.kinds)
	}

	app.SetMenuSounds(true)
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.HandleCommand(CmdSettings, now)
	app.HandleCommand(CmdNone, now)
	want := []MenuSoundKind{MenuSoundMove, MenuSoundMove, MenuSoundConfirm, MenuSoundBack}
	if len(player.kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v", player.kinds, want)
	}
	for i := range want {
		if player.kinds[i] != want[i] {
			t.Fatalf("kinds[%d] = %s, want %s", i, player.kinds[i], want[i])
		}
	}

	// Dismissing attract screen must not emit a spurious navigation sound.
	player.kinds = nil
	app.mu.Lock()
	app.settingsOpen = false
	app.attractActive = true
	app.mu.Unlock()
	app.HandleCommand(CmdDown, now)
	if len(player.kinds) != 0 {
		t.Fatalf("expected 0 sounds while dismissing attract, got %v", player.kinds)
	}

	// When a running core owns the display (not in menu/settings/overlay), stay silent.
	app.mu.Lock()
	app.attractActive = false
	app.session.State = "active"
	app.settingsOpen = false
	app.roomDuringPlay = false
	app.tapePickerOpen = false
	app.driveSettings.Open = false
	app.coreLibrary.Open = false
	app.firmwarePickerOpen = false
	app.firmwareCard.Open = false
	app.roomPickerOpen = false
	app.searchOpen = false
	app.console.open = false
	app.mu.Unlock()
	app.HandleCommand(CmdUp, now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	if len(player.kinds) != 0 {
		t.Fatalf("expected 0 sounds during active core session, got %v", player.kinds)
	}
}
