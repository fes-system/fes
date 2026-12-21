package hostclient

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fes-system/fes/sources/software/protocol"
)

// PcCdBinding binds pc386's ATAPI CD-ROM drive (unit 3) of the session.
func PcCdBinding(prior SessionResult) (protocol.MediaUnitBinding, error) {
	if prior.ID == "" || prior.Target == "" || prior.State != "active" || prior.CorePackage == nil {
		return protocol.MediaUnitBinding{}, protocol.MediaUnitIdentityError()
	}
	b := protocol.MediaUnitBinding{
		PackageID:  prior.CorePackage.PackageID,
		Generation: prior.CorePackage.Generation,
		Unit:       protocol.AtapiCdUnit,
		Target:     prior.Target,
		TargetID:   prior.TargetID,
	}
	if u, ok := protocol.MediaUnit(diskPackage(prior.CorePackage), protocol.AtapiCdUnit); !ok || u.Interface != protocol.AtapiCdInterface() || !b.Valid() {
		return b, protocol.MediaUnitIdentityError()
	}
	return b, nil
}

// InsertPcCdForSession mounts a catalog CD-ROM image in unit 3 while execution runs.
func (c *Client) InsertPcCdForSession(ctx context.Context, prior SessionResult, gameID, mediaID string) (SessionResult, error) {
	b, err := PcCdBinding(prior)
	if err != nil {
		return SessionResult{}, err
	}
	if !protocol.ValidMediaGameID(gameID) || protocol.ValidateDigest(mediaID) != nil {
		return SessionResult{}, protocol.MediaUnitRequestError()
	}
	payload, _ := json.Marshal(struct {
		GameID  string `json:"game_id"`
		MediaID string `json:"media_id"`
	}{gameID, mediaID})
	after, err := c.postDisk(ctx, "/api/v1/session/cd/insert", prior, b, payload)
	if err != nil {
		return after, err
	}
	current, ok := protocol.MediaUnit(diskPackage(after.CorePackage), protocol.AtapiCdUnit)
	if !ok || current.Interface != protocol.AtapiCdInterface() || current.State != protocol.MediaUnitReady {
		return after, errors.New("CD insertion response did not report drive ready")
	}
	return after, nil
}

// EjectPcCdForSession empties pc386's ATAPI CD-ROM drive (unit 3).
func (c *Client) EjectPcCdForSession(ctx context.Context, prior SessionResult) (SessionResult, error) {
	b, err := PcCdBinding(prior)
	if err != nil {
		return SessionResult{}, err
	}
	after, err := c.postDisk(ctx, "/api/v1/session/cd/eject", prior, b, nil)
	if err != nil {
		return after, err
	}
	if current, ok := protocol.MediaUnit(diskPackage(after.CorePackage), protocol.AtapiCdUnit); !ok || current.State != protocol.MediaUnitEmpty {
		return after, errors.New("CD eject response still shows a disc")
	}
	return after, nil
}
