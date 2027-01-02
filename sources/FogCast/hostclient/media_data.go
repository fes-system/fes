package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/fes-system/fes/sources/software/protocol"
	"net/http"
	"time"
)

func DiskBinding(prior SessionResult) (protocol.MediaUnitBinding, error) {
	if prior.ID == "" || prior.Target == "" || prior.State != "active" || prior.CorePackage == nil || !protocol.ComputerMediaABI(prior.CorePackage.ABI.ID, int64(prior.CorePackage.ABI.Major), int64(prior.CorePackage.ABI.Minor)) {
		return protocol.MediaUnitBinding{}, protocol.MediaUnitIdentityError()
	}
	b := protocol.MediaUnitBinding{PackageID: prior.CorePackage.PackageID, Generation: prior.CorePackage.Generation, Unit: protocol.AtariStFloppyUnit, Target: prior.Target, TargetID: prior.TargetID}
	u, known := protocol.MediaUnit(diskPackage(prior.CorePackage), b.Unit)
	companion := map[protocol.RuntimeContract]protocol.RuntimeContract{
		protocol.C64DiskWriteInterface():       protocol.C64DiskInterface(),
		protocol.AtariStFloppyWriteInterface(): protocol.AtariStFloppyInterface(),
		protocol.PcxtFloppyWriteInterface():    protocol.PcxtFloppyInterface(),
	}
	known = known && (u.Interface == protocol.AtariStFloppyInterface() || u.Interface == protocol.PcxtFloppyInterface() ||
		(u.Interface == protocol.C64DiskInterface() && protocol.FloppyWriteUnitCapable(diskPackage(prior.CorePackage), u)))
	for _, iface := range prior.CorePackage.ActiveInterfaces {
		for write, base := range companion {
			if iface.ID == write.ID && (u.Interface != base || iface.Major != write.Major || iface.Minor != write.Minor) {
				known = false
			}
		}
	}
	if !b.Valid() || !known {
		return b, protocol.MediaUnitIdentityError()
	}
	return b, nil
}
func (c *Client) InsertLibraryDiskForSession(ctx context.Context, prior SessionResult, gameID, baseID string) (SessionResult, error) {
	b, err := DiskBinding(prior)
	if err != nil {
		return SessionResult{}, err
	}
	library := protocol.LibraryMediaBinding{MediaUnitBinding: b, GameID: gameID, BaseMediaID: baseID}
	if !library.Valid() {
		return SessionResult{}, protocol.MediaUnitRequestError()
	}
	payload, _ := json.Marshal(map[string]string{"game_id": gameID, "base_media_id": baseID})
	after, err := c.postDisk(ctx, "/api/v1/session/disk/insert", prior, b, payload)
	if err != nil {
		return after, err
	}
	old, _ := protocol.MediaUnit(diskPackage(prior.CorePackage), b.Unit)
	current, ok := protocol.MediaUnit(diskPackage(after.CorePackage), b.Unit)
	if !ok || current.Interface != old.Interface || current.MinBytes != old.MinBytes || current.MaxBytes != old.MaxBytes || current.ChunkBytes != old.ChunkBytes || current.State != protocol.MediaUnitReady {
		return after, errors.New("disk insertion response lost its durable binding")
	}
	if protocol.FloppyWriteUnitCapable(diskPackage(prior.CorePackage), old) {
		if !protocol.PersistentMediaUnitCapable(diskPackage(after.CorePackage), current) || current.Persistence.GameID != gameID || current.Persistence.BaseMediaID != baseID {
			return after, errors.New("disk insertion response lost its durable binding")
		}
	} else if current.Persistence != nil {
		return after, errors.New("read-only disk insertion returned a durable binding")
	}
	return after, nil
}
func diskPackage(p *SessionCorePackage) *protocol.CorePackageStatus {
	if p == nil {
		return nil
	}
	out := &protocol.CorePackageStatus{
		CoreID: p.CoreID, ProgrammingProfile: p.ProgrammingProfile, PackageID: p.PackageID, Generation: p.Generation,
		ABI:        protocol.RuntimeContract{ID: p.ABI.ID, Major: p.ABI.Major, Minor: p.ABI.Minor},
		MediaUnits: p.MediaUnits, PersistenceMode: p.PersistenceMode,
	}
	for _, i := range p.ActiveInterfaces {
		out.ActiveInterfaces = append(out.ActiveInterfaces, protocol.RuntimeInterface{ID: i.ID, Major: i.Major, Minor: i.Minor})
	}
	return out
}
func (c *Client) SaveDiskForSession(ctx context.Context, prior SessionResult) (SessionResult, error) {
	b, err := DiskBinding(prior)
	if err != nil {
		return SessionResult{}, err
	}
	bound := false
	for _, u := range prior.CorePackage.MediaUnits {
		if u.Unit == b.Unit && u.CanSave() && u.Persistence != nil && u.Valid() {
			bound = true
		}
	}
	if !bound || !protocol.MediaDataBound(diskPackage(prior.CorePackage)) || prior.CorePackage.PersistenceMode != "persistent" {
		return SessionResult{}, protocol.MediaUnitRequestError()
	}
	after, err := c.postDisk(ctx, "/api/v1/session/disk/save", prior, b, nil)
	if err != nil {
		return after, err
	}
	retained := false
	for _, u := range after.CorePackage.MediaUnits {
		if u.Unit == b.Unit && u.State == protocol.MediaUnitReady && u.CanSave() && u.Persistence != nil && u.Valid() && protocol.ValidateDigest(u.Persistence.Revision) == nil {
			for _, old := range prior.CorePackage.MediaUnits {
				if old.Unit == u.Unit && old.Interface == u.Interface && old.MinBytes == u.MinBytes && old.MaxBytes == u.MaxBytes && old.ChunkBytes == u.ChunkBytes && old.Persistence != nil && old.Persistence.GameID == u.Persistence.GameID && old.Persistence.BaseMediaID == u.Persistence.BaseMediaID {
					retained = true
				}
			}
		}
	}
	if !retained || !protocol.MediaDataBound(diskPackage(after.CorePackage)) || after.CorePackage.PersistenceMode != "persistent" {
		return after, errors.New("disk checkpoint response lost its durable binding")
	}
	return after, nil
}
func (c *Client) postDisk(ctx context.Context, path string, prior SessionResult, b protocol.MediaUnitBinding, payload []byte) (SessionResult, error) {
	req, err := c.NewRequest(ctx, http.MethodPost, path, bytes.NewReader(payload))
	if err != nil {
		return SessionResult{}, err
	}
	b.SetHeaders(req.Header)
	req.Header.Set(protocol.HostSessionIDHeader, prior.ID)
	req.ContentLength = int64(len(payload))
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.HTTPClient()
	budget := 150 * time.Second
	if len(payload) > 0 {
		budget = 450 * time.Second
	}
	if client.Timeout == 0 || client.Timeout < budget {
		client.Timeout = budget
	}
	order := c.beginSessionObservation()
	response, err := client.Do(req)
	if err != nil {
		return SessionResult{}, err
	}
	defer response.Body.Close()
	raw, err := ReadResponseBody(response, maxResponseBytes)
	if err != nil {
		return SessionResult{}, err
	}
	result, err := DecodeSession(response.StatusCode, raw)
	if err == nil && response.StatusCode != http.StatusOK {
		return result, liveMediaAPIError(result)
	}
	if err != nil {
		return result, err
	}
	if result.ID != prior.ID || result.Target != prior.Target || result.TargetID != prior.TargetID || result.CorePackage == nil || result.CorePackage.PackageID != b.PackageID || result.CorePackage.Generation != b.Generation {
		return SessionResult{}, errors.New("disk response changed session identity")
	}
	c.recordSessionMutation(order, result)
	return result, nil
}
