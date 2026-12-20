package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// RemovableMediaUnit returns the supported, observed unit 0 of this generation.
func RemovableMediaUnit(p *SessionCorePackage) (protocol.MediaUnitStatus, bool) {
	if p == nil {
		return protocol.MediaUnitStatus{}, false
	}
	u, ok := protocol.MediaUnit(sessionPackageStatus(p), 0)
	if !ok {
		return u, false
	}
	switch u.Interface {
	case protocol.Zx81TapeInterface(), protocol.SpectrumTapeInterface(), protocol.Apple2FloppyInterface(), protocol.C64DiskInterface(), protocol.AtariStFloppyInterface(), protocol.PcxtFloppyInterface():
		return u, true
	}
	return protocol.MediaUnitStatus{}, false
}

func RemovableMediaCapable(p *SessionCorePackage) bool {
	_, ok := RemovableMediaUnit(p)
	return ok || LiveMediaCapable(p)
}

func spectrumSnapshotsCapable(p *SessionCorePackage) bool {
	if p == nil {
		return false
	}
	for _, i := range p.ActiveInterfaces {
		if i.ID == protocol.SpectrumSnapshotInterfaceID && i.Major == 1 && i.Minor == 0 {
			return true
		}
	}
	return false
}

// spectrumDiskCapable reports an active unit-1 Spectrum disk beside the
// cassette; the host converts .trd and .scl images for a TR-DOS drive and
// .dsk images for a +3 drive, and refuses one for the other.
func spectrumDiskCapable(p *SessionCorePackage) bool {
	if p == nil {
		return false
	}
	u, ok := protocol.MediaUnit(sessionPackageStatus(p), protocol.SpectrumDiskUnit)
	return ok && u.Interface == protocol.SpectrumDiskInterface()
}

// AdmitRemovableMedia applies the active unit's format and observed size
// limits. A Spectrum tape image is converted to the unit's PZX stream on
// insert, and a snapshot to its restore stream, so each is bounded as an
// image and the host checks the stream and whether the package runs it. A
// Spectrum disk goes to the unit-1 disk beside the cassette; without that
// unit a .dsk is an Apple II disk.
func AdmitRemovableMedia(p *SessionCorePackage, name string, size int64) bool {
	if protocol.AdmitSpectrumDiskName(name) && (spectrumDiskCapable(p) || !protocol.AdmitComputerDiskName(name)) {
		return spectrumDiskCapable(p) && protocol.AdmitSpectrumDiskSize(size)
	}
	u, ok := RemovableMediaUnit(p)
	if !ok {
		return LiveMediaCapable(p) && protocol.AdmitTapeMediaName(name) && protocol.AdmitTapeMediaSize(size)
	}
	if u.Interface == protocol.SpectrumTapeInterface() {
		if protocol.AdmitSpectrumSnapshotName(name) && !spectrumSnapshotsCapable(p) {
			return false
		}
		return protocol.AdmitSpectrumCassetteName(name) && protocol.AdmitSpectrumTapeSize(size)
	}
	if size < int64(u.MinBytes) || size > int64(u.MaxBytes) {
		return false
	}
	switch u.Interface {
	case protocol.Zx81TapeInterface():
		return protocol.AdmitTapeMediaName(name)
	case protocol.Apple2FloppyInterface():
		return protocol.AdmitDiskMediaName(name)
	case protocol.C64DiskInterface():
		return protocol.AdmitC64DiskName(name)
	case protocol.AtariStFloppyInterface():
		return protocol.AdmitAtariStFloppyName(name) && protocol.AdmitAtariStFloppySize(size)
	case protocol.PcxtFloppyInterface():
		return protocol.AdmitPcxtFloppyName(name) && size == protocol.PcxtFloppyBytes
	}
	return false
}

// RemovableMediaRequestError is the pre-dispatch refusal for the active unit.
// A C64 disk session must not be told it needs a ZX81 .p tape. The refusal
// happens before the host is asked to change media.
func RemovableMediaRequestError(p *SessionCorePackage, name string) *protocol.APIError {
	var err *protocol.APIError
	switch {
	case protocol.AdmitSpectrumDiskName(name) && spectrumDiskCapable(p):
		err = protocol.SpectrumDiskRequestError()
	default:
		if u, ok := RemovableMediaUnit(p); ok {
			switch u.Interface {
			case protocol.Apple2FloppyInterface(), protocol.C64DiskInterface(), protocol.AtariStFloppyInterface(), protocol.PcxtFloppyInterface():
				err = protocol.DiskMediaRequestError()
			case protocol.SpectrumTapeInterface():
				err = protocol.CassetteMediaRequestError()
			}
		}
		if err == nil {
			err = protocol.LiveMediaRequestError()
		}
	}
	err.NoChange = true
	return err
}

func removableMediaBinding(s SessionResult) (protocol.DevelopmentMediaBinding, error) {
	return unitMediaBinding(s, 0)
}

func unitMediaBinding(s SessionResult, unit uint8) (protocol.DevelopmentMediaBinding, error) {
	b := protocol.DevelopmentMediaBinding{Target: s.Target, TargetID: s.TargetID}
	if s.CorePackage != nil {
		b.PackageID, b.Generation = s.CorePackage.PackageID, s.CorePackage.Generation
	}
	if s.State != "active" || strings.TrimSpace(s.ID) == "" || b.Target == "" || !b.Valid() || !protocol.ValidMediaUnit(unit) {
		return b, protocol.LiveMediaIdentityError()
	}
	if _, ok := protocol.MediaUnit(sessionPackageStatus(s.CorePackage), unit); ok {
		return b, nil
	}
	if unit == 0 && (RemovableMediaCapable(s.CorePackage) || LiveMediaCapable(s.CorePackage)) {
		return b, nil
	}
	return b, protocol.MediaUnitIdentityError()
}

func admitUnitMedia(p *SessionCorePackage, unit uint8, name string, size int64) bool {
	if p == nil || !protocol.ValidMediaUnit(unit) {
		return false
	}
	u, ok := protocol.MediaUnit(sessionPackageStatus(p), unit)
	if !ok {
		return unit == 0 && LiveMediaCapable(p) && protocol.AdmitTapeMediaName(name) && protocol.AdmitTapeMediaSize(size)
	}
	switch u.Interface {
	case protocol.SpectrumDiskInterface():
		return protocol.AdmitSpectrumDiskName(name) && protocol.AdmitSpectrumDiskSize(size)
	case protocol.SpectrumTapeInterface():
		if protocol.AdmitSpectrumSnapshotName(name) && !spectrumSnapshotsCapable(p) {
			return false
		}
		return protocol.AdmitSpectrumCassetteName(name) && protocol.AdmitSpectrumTapeSize(size)
	case protocol.Zx81TapeInterface():
		return protocol.AdmitTapeMediaName(name) && size >= int64(u.MinBytes) && size <= int64(u.MaxBytes)
	case protocol.Apple2FloppyInterface():
		return protocol.AdmitDiskMediaName(name) && size >= int64(u.MinBytes) && size <= int64(u.MaxBytes)
	case protocol.C64DiskInterface():
		return protocol.AdmitC64DiskName(name) && size >= int64(u.MinBytes) && size <= int64(u.MaxBytes)
	case protocol.AtariStFloppyInterface():
		return protocol.AdmitAtariStFloppyName(name) && protocol.AdmitAtariStFloppySize(size) && size >= int64(u.MinBytes) && size <= int64(u.MaxBytes)
	case protocol.PcxtFloppyInterface():
		return protocol.AdmitPcxtFloppyName(name) && size == protocol.PcxtFloppyBytes
	default:
		return false
	}
}

func unitMediaRequestError(p *SessionCorePackage, unit uint8) *protocol.APIError {
	var err *protocol.APIError
	if p != nil {
		if u, ok := protocol.MediaUnit(sessionPackageStatus(p), unit); ok {
			switch u.Interface {
			case protocol.SpectrumDiskInterface():
				err = protocol.SpectrumDiskRequestError()
			case protocol.SpectrumTapeInterface():
				err = protocol.CassetteMediaRequestError()
			case protocol.Apple2FloppyInterface(), protocol.C64DiskInterface(), protocol.AtariStFloppyInterface(), protocol.PcxtFloppyInterface():
				err = protocol.DiskMediaRequestError()
			case protocol.Zx81TapeInterface():
				err = protocol.LiveMediaRequestError()
			default:
				err = protocol.MediaUnitRequestError()
			}
		}
	}
	if err == nil {
		err = protocol.LiveMediaRequestError()
	}
	err.NoChange = true
	return err
}

// ReplaceRemovableMediaForSession never resolves a newer foreground session.
// The host checks the imported object's size and contents against this binding.
func (c *Client) ReplaceRemovableMediaForSession(ctx context.Context, prior SessionResult, mediaID, name string) (SessionResult, error) {
	unit := uint8(0)
	if protocol.AdmitSpectrumDiskName(name) && spectrumDiskCapable(prior.CorePackage) {
		unit = protocol.SpectrumDiskUnit
	}
	return c.ReplaceUnitMediaForSession(ctx, prior, unit, mediaID, name)
}

// ReplaceUnitMediaForSession inserts a household object into one explicit
// media unit of the captured session.
func (c *Client) ReplaceUnitMediaForSession(ctx context.Context, prior SessionResult, unit uint8, mediaID, name string) (SessionResult, error) {
	b, err := unitMediaBinding(prior, unit)
	if err != nil {
		return SessionResult{}, err
	}
	size := int64(1)
	if u, ok := protocol.MediaUnit(sessionPackageStatus(prior.CorePackage), unit); ok {
		size = int64(u.MinBytes)
	}
	if protocol.ValidateDigest(mediaID) != nil || !admitUnitMedia(prior.CorePackage, unit, name, size) {
		return SessionResult{}, unitMediaRequestError(prior.CorePackage, unit)
	}
	payload, err := json.Marshal(protocol.LiveMediaRequest{Unit: &unit, MediaID: mediaID, Name: name})
	if err != nil {
		return SessionResult{}, err
	}
	return c.postRemovableMedia(ctx, prior, "/api/v1/session/live-media", bytes.NewReader(payload), int64(len(payload)), prior.ID, b)
}

func (c *Client) ClearRemovableMediaForSession(ctx context.Context, prior SessionResult) (SessionResult, error) {
	b, err := removableMediaBinding(prior)
	if err != nil {
		return SessionResult{}, err
	}
	unit := uint8(0)
	payload, err := json.Marshal(protocol.LiveMediaClearRequest{Unit: &unit})
	if err != nil {
		return SessionResult{}, err
	}
	return c.postRemovableMedia(ctx, prior, "/api/v1/session/live-media/clear", bytes.NewReader(payload), int64(len(payload)), prior.ID, b)
}

// ClearUnitMediaForSession ejects one explicit media unit of the captured
// session.
func (c *Client) ClearUnitMediaForSession(ctx context.Context, prior SessionResult, unit uint8) (SessionResult, error) {
	b, err := unitMediaBinding(prior, unit)
	if err != nil {
		return SessionResult{}, err
	}
	payload, err := json.Marshal(protocol.LiveMediaClearRequest{Unit: &unit})
	if err != nil {
		return SessionResult{}, err
	}
	return c.postRemovableMedia(ctx, prior, "/api/v1/session/live-media/clear", bytes.NewReader(payload), int64(len(payload)), prior.ID, b)
}

// liveMediaTimeout bounds a media change on a running kit, including a
// cartridge relaunch.
const liveMediaTimeout = 450 * time.Second

func (c *Client) postRemovableMedia(ctx context.Context, prior SessionResult, path string, body io.Reader, length int64, sessionID string, b protocol.DevelopmentMediaBinding) (SessionResult, error) {
	ctx, cancel := context.WithTimeout(ctx, liveMediaTimeout)
	defer cancel()
	transport := *c.HTTPClient()
	transport.Timeout = 0
	client := *c
	client.httpClient = &transport
	result, err := client.postLiveMedia(ctx, path, body, length, sessionID, b)
	if err == nil && (result.ID != prior.ID || result.Target != prior.Target || result.TargetID != prior.TargetID || result.CorePackage == nil || result.CorePackage.PackageID != b.PackageID || result.CorePackage.Generation != b.Generation) {
		return result, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "live media response did not confirm the captured session", Phase: "recovery"}
	}
	return result, err
}
