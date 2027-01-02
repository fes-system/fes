package fogcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type midiDigestCache struct {
	path    string
	modTime time.Time
	size    int64
	sha256  string
}

type soundFontClient interface {
	SoundFont(context.Context, string) (protocol.SoundFontStatus, error)
	StageSoundFont(context.Context, string, int64, io.Reader) (protocol.SoundFontStatus, error)
}

// MidiSettings returns the current host-level PC MIDI synth setting.
func (s *Service) MidiSettings() protocol.MidiSettings {
	s.midiMu.Lock()
	defer s.midiMu.Unlock()
	return protocol.MidiSettings{Enabled: s.midiEnabled}
}

// SetMidiEnabled updates the host-level PC MIDI synth toggle for subsequent pc386 launches.
func (s *Service) SetMidiEnabled(enabled bool) protocol.MidiSettings {
	s.midiMu.Lock()
	defer s.midiMu.Unlock()
	s.midiEnabled = enabled
	return protocol.MidiSettings{Enabled: s.midiEnabled}
}

func (s *Service) midiLaunchConfig() (bool, string) {
	s.midiMu.Lock()
	defer s.midiMu.Unlock()
	return s.midiEnabled, s.midiSoundFont
}

func (s *Service) openAndHashSoundFont(path string) (string, int64, *os.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
			Message: fmt.Sprintf("open configured SoundFont: %v", err)}
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) {
		_ = file.Close()
		return "", 0, nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
			Message: "configured SoundFont must be a regular .sf2 file up to 192 MiB"}
	}
	var head [12]byte
	if _, err := io.ReadFull(file, head[:]); err != nil || !protocol.ValidateSoundFontHeader(head[:]) {
		_ = file.Close()
		return "", 0, nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
			Message: "configured SoundFont must be a valid RIFF sfbk file"}
	}

	s.midiMu.Lock()
	cached := s.midiCache
	s.midiMu.Unlock()
	if cached.path == path && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) && protocol.ValidateDigest(cached.sha256) == nil {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			_ = file.Close()
			return "", 0, nil, canonicalError(protocol.CodeInternal, err)
		}
		return cached.sha256, info.Size(), file, nil
	}

	hash := sha256.New()
	_, _ = hash.Write(head[:])
	if _, err := io.Copy(hash, file); err != nil {
		_ = file.Close()
		return "", 0, nil, canonicalError(protocol.CodeInternal, err)
	}
	sha := hex.EncodeToString(hash.Sum(nil))
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return "", 0, nil, canonicalError(protocol.CodeInternal, err)
	}
	s.midiMu.Lock()
	s.midiCache = midiDigestCache{path: path, modTime: info.ModTime(), size: info.Size(), sha256: sha}
	s.midiMu.Unlock()
	return sha, info.Size(), file, nil
}

func (s *Service) prepareLaunchMidi(ctx context.Context, client any, coreID string, binding *protocol.LibraryMachineBinding) error {
	enabled, sfPath := s.midiLaunchConfig()
	binding.MidiEnabled = &enabled
	binding.SoundFont = nil
	if !enabled {
		return nil
	}
	if sfPath == "" {
		return s.prepareBundledLaunchMidi(ctx, client, coreID, binding)
	}
	sfClient, ok := client.(soundFontClient)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	sha, size, file, err := s.openAndHashSoundFont(sfPath)
	if err != nil {
		return err
	}
	defer file.Close()
	status, err := sfClient.SoundFont(ctx, sha)
	if err != nil {
		return err
	}
	if !status.Staged {
		if _, err := sfClient.StageSoundFont(ctx, sha, size, file); err != nil {
			return err
		}
	}
	binding.SoundFont = &protocol.StagedSoundFont{SHA256: sha, Size: size}
	return nil
}

func (s *Service) prepareBundledLaunchMidi(ctx context.Context, client any, coreID string, binding *protocol.LibraryMachineBinding) error {
	sf, ok := s.bundledSoundFontFor(coreID)
	if !ok {
		return nil
	}
	sfClient, ok := client.(soundFontClient)
	if !ok {
		return nil
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return nil
	}
	status, err := sfClient.SoundFont(ctx, sf.MediaID)
	if err != nil {
		return err
	}
	if !status.Staged {
		_, reader, err := store.OpenCoreMedia(ctx, sf.MediaID)
		if err != nil {
			return err
		}
		defer reader.Close()
		if _, err := sfClient.StageSoundFont(ctx, sf.MediaID, sf.Size, reader); err != nil {
			return err
		}
	}
	binding.SoundFont = &protocol.StagedSoundFont{SHA256: sf.MediaID, Size: sf.Size}
	return nil
}
