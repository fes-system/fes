package protocol

import "net/http"

// General MIDI SoundFont (.sf2) staging and MPU-401 synth launch settings.
const (
	SoundFontMinBytes int64 = 12
	SoundFontMaxBytes int64 = 192 << 20
	// SoundFontHeader carries the optional staged SoundFont SHA-256 on launch.
	SoundFontHeader = "X-FogCast-SoundFont"
	// MidiEnabledHeader carries the optional "true"/"false" synth toggle on launch.
	MidiEnabledHeader = "X-FogCast-Midi-Enabled"
	// StagedSoundFontCorruptMessage follows a launch whose staged SoundFont no
	// longer matched its header or digest; the kit removed it.
	StagedSoundFontCorruptMessage = "the staged SoundFont was corrupt and has been removed; launch again to stage it again"
	SoundFontStorageFullMessage   = "the kit's data partition has no room for this SoundFont"
)

// AdmitSoundFontSize reports a byte size within the SoundFont bounds.
func AdmitSoundFontSize(size int64) bool {
	return size >= SoundFontMinBytes && size <= SoundFontMaxBytes
}

// ValidateSoundFontHeader checks the RIFF/sfbk container signature.
func ValidateSoundFontHeader(head []byte) bool {
	return len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "sfbk"
}

// StagedSoundFont names an immutable SoundFont (.sf2) staged on the kit by digest.
type StagedSoundFont struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func (s StagedSoundFont) Valid() bool {
	return ValidateDigest(s.SHA256) == nil && (s.Size == 0 || AdmitSoundFontSize(s.Size))
}

// SoundFontStatus reports one SoundFont the kit holds for MPU-401 launches.
type SoundFontStatus struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Staged bool   `json:"staged"`
}

// MidiSettings carries the host-level PC MIDI synth preference.
type MidiSettings struct {
	Enabled bool `json:"enabled"`
}

func parseMidiEnabledHeader(h http.Header) (*bool, bool) {
	vals := h.Values(MidiEnabledHeader)
	if len(vals) == 0 {
		return nil, true
	}
	if len(vals) != 1 {
		return nil, false
	}
	switch vals[0] {
	case "true":
		v := true
		return &v, true
	case "false":
		v := false
		return &v, true
	default:
		return nil, false
	}
}
