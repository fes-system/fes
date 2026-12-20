package tenfoot

import (
	"math"
	"sync"
)

// MenuSoundSampleRate is the fixed PCM sample rate for Tenfoot UI feedback sounds.
const MenuSoundSampleRate = 48000

// MenuSoundKind identifies a short UI navigation sound event.
type MenuSoundKind int

const (
	MenuSoundNone MenuSoundKind = iota
	MenuSoundMove
	MenuSoundConfirm
	MenuSoundBack
)

// String returns the canonical name of k.
func (k MenuSoundKind) String() string {
	switch k {
	case MenuSoundMove:
		return "move"
	case MenuSoundConfirm:
		return "confirm"
	case MenuSoundBack:
		return "back"
	default:
		return "none"
	}
}

// MenuAudioPlayer plays short, non-blocking 48 kHz stereo signed 16-bit PCM
// UI feedback sounds when menu sounds are enabled. Implementations must be
// safe to call from the UI event loop without blocking and may safely query
// App (App invokes PlayMenuSound after releasing a.mu).
type MenuAudioPlayer interface {
	PlayMenuSound(kind MenuSoundKind, pcm48kStereo []int16)
}

var (
	menuSoundOnce    sync.Once
	menuSoundMove    []int16
	menuSoundConfirm []int16
	menuSoundBack    []int16
)

func initMenuSounds() {
	menuSoundOnce.Do(func() {
		menuSoundMove = synthGlideStereo(22, 880.0, 1046.5, 6000.0)
		menuSoundConfirm = synthTwoStepStereo(40, 18, 659.25, 880.0, 7000.0)
		menuSoundBack = synthGlideStereo(35, 587.33, 440.0, 6000.0)
	})
}

func raisedCosineEnv(i, n, fade int) float64 {
	if fade <= 0 || n <= 1 {
		return 1.0
	}
	if i < fade {
		return 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(fade)))
	}
	rem := n - 1 - i
	if rem < fade {
		return 0.5 * (1.0 - math.Cos(math.Pi*float64(rem)/float64(fade)))
	}
	return 1.0
}

func synthGlideStereo(durationMS int, startHz, endHz, peak float64) []int16 {
	frames := durationMS * MenuSoundSampleRate / 1000
	if frames <= 0 {
		return nil
	}
	fade := frames / 4
	if fade < 24 {
		fade = 24
	}
	if fade*2 > frames {
		fade = frames / 2
	}
	out := make([]int16, frames*2)
	phase := 0.0
	denom := float64(frames - 1)
	if denom < 1 {
		denom = 1
	}
	for i := 0; i < frames; i++ {
		t := float64(i) / denom
		freq := startHz + (endHz-startHz)*t
		phase += 2.0 * math.Pi * freq / float64(MenuSoundSampleRate)
		env := raisedCosineEnv(i, frames, fade)
		sample := int16(math.Round(peak * env * math.Sin(phase)))
		out[i*2] = sample
		out[i*2+1] = sample
	}
	return out
}

func synthTwoStepStereo(durationMS, splitMS int, firstHz, secondHz, peak float64) []int16 {
	frames := durationMS * MenuSoundSampleRate / 1000
	split := splitMS * MenuSoundSampleRate / 1000
	if frames <= 0 {
		return nil
	}
	fade := frames / 6
	if fade < 24 {
		fade = 24
	}
	if fade*2 > frames {
		fade = frames / 2
	}
	out := make([]int16, frames*2)
	phase := 0.0
	for i := 0; i < frames; i++ {
		freq := firstHz
		if i >= split {
			freq = secondHz
		}
		phase += 2.0 * math.Pi * freq / float64(MenuSoundSampleRate)
		env := raisedCosineEnv(i, frames, fade)
		sample := int16(math.Round(peak * env * math.Sin(phase)))
		out[i*2] = sample
		out[i*2+1] = sample
	}
	return out
}

// MenuSoundPCM returns a copy of the pre-synthesized 48 kHz interleaved stereo
// signed 16-bit PCM waveform for kind, or nil for MenuSoundNone.
func MenuSoundPCM(kind MenuSoundKind) []int16 {
	initMenuSounds()
	var src []int16
	switch kind {
	case MenuSoundMove:
		src = menuSoundMove
	case MenuSoundConfirm:
		src = menuSoundConfirm
	case MenuSoundBack:
		src = menuSoundBack
	default:
		return nil
	}
	return append([]int16(nil), src...)
}

func menuSoundForCommand(cmd Command) MenuSoundKind {
	switch cmd {
	case CmdUp, CmdDown, CmdLeft, CmdRight:
		return MenuSoundMove
	case CmdSelect:
		return MenuSoundConfirm
	case CmdBack:
		return MenuSoundBack
	default:
		return MenuSoundNone
	}
}

// SetMenuAudio installs the non-blocking UI feedback audio sink. Passing nil
// disables playback while keeping the user preference intact.
func (a *App) SetMenuAudio(player MenuAudioPlayer) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.menuAudio = player
	a.mu.Unlock()
}

// SetMenuSounds sets whether optional Home menu sounds are enabled (off by default).
func (a *App) SetMenuSounds(on bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.setMenuSoundsLocked(on, false)
	a.mu.Unlock()
}

func (a *App) setMenuSoundsLocked(on bool, persist bool) {
	a.menuSounds = on
	if persist {
		a.persistPrefsLocked("menu-sounds")
	}
}

func (a *App) toggleMenuSoundsLocked() {
	a.setMenuSoundsLocked(!a.menuSounds, true)
	if a.menuSounds {
		a.status = "menu sounds on"
	} else {
		a.status = "menu sounds off"
	}
}

func (a *App) takePendingMenuSoundLocked() (MenuSoundKind, MenuAudioPlayer) {
	kind := a.pendingMenuSound
	a.pendingMenuSound = MenuSoundNone
	if kind == MenuSoundNone || !a.menuSounds || a.menuAudio == nil {
		return MenuSoundNone, nil
	}
	return kind, a.menuAudio
}

func playMenuSound(player MenuAudioPlayer, kind MenuSoundKind) {
	if player == nil || kind == MenuSoundNone {
		return
	}
	if pcm := MenuSoundPCM(kind); len(pcm) > 0 {
		player.PlayMenuSound(kind, pcm)
	}
}

func (a *App) menuAudioActiveLocked() bool {
	return !a.sessionStopOfferedLocked() ||
		a.settingsOpen ||
		a.roomDuringPlay ||
		a.tapePickerOpen ||
		a.driveSettings.Open ||
		a.coreLibrary.Open ||
		a.firmwarePickerOpen ||
		a.firmwareCard.Open ||
		a.roomPickerOpen ||
		a.searchOpen ||
		a.console.open
}
