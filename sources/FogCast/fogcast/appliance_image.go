package fogcast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// applianceImageClient is the target's appliance release store, used by a
// host on the kit to follow its update channel for the OS image (ADR 0012).
type applianceImageClient interface {
	ApplianceStatus(context.Context) (targetclient.ApplianceStatus, error)
	ApplianceImages(context.Context) (appliance.StoredImages, error)
	ApplianceCapacityForBoard(context.Context, appliance.Manifest, string) (appliance.Capacity, error)
	StageApplianceForBoard(context.Context, appliance.Manifest, io.Reader, string) error
	ActivateAppliance(context.Context, string) error
	ConfirmAppliance(context.Context, string, string) error
}

func (s *Service) applianceImages(ctx context.Context) (applianceImageClient, error) {
	client, err := s.kitSoftwareClient(ctx)
	if err != nil {
		return nil, err
	}
	images, ok := client.(applianceImageClient)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return images, nil
}

// ApplianceImageState reads the booted image, trial and stored images. It
// neither claims a lease nor changes the boot selection.
func (s *Service) ApplianceImageState(parent context.Context) (appliance.ImageState, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	client, err := s.applianceImages(ctx)
	if err != nil {
		return appliance.ImageState{}, err
	}
	status, err := client.ApplianceStatus(ctx)
	if err != nil {
		return appliance.ImageState{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	images, err := client.ApplianceImages(ctx)
	if err != nil {
		return appliance.ImageState{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return appliance.ImageState{Status: bootStatus(status), Images: images.Images}, nil
}

// StageApplianceImage checks release capacity, then uploads one image to the
// kit's release store. Staging does not change the boot selection. The
// caller's context bounds the upload; the target checks the image against
// its manifest, its board and its stable kernel.
func (s *Service) StageApplianceImage(ctx context.Context, m appliance.Manifest, content io.Reader) error {
	client, err := s.applianceImages(ctx)
	if err != nil {
		return err
	}
	status, err := client.ApplianceStatus(ctx)
	if err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	board := status.Board
	if board == "" {
		board = appliance.Board
	}
	if err := m.ValidateForBoard(board); err != nil {
		return canonicalError(protocol.CodeBadRequest, fmt.Errorf("image is not for this kit: %w", err))
	}
	if status.Trial || status.Corrupt || status.Pending != "" {
		return canonicalError(protocol.CodeBusy, errors.New("the kit's release store is not in a stable update state"))
	}
	capacity, err := client.ApplianceCapacityForBoard(ctx, m, board)
	if err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if !capacity.Possible {
		return &protocol.APIError{Code: protocol.CodeUpdateNoSpace, StatusCode: http.StatusInsufficientStorage,
			Message: fmt.Sprintf("insufficient release storage: need %d bytes, available %d bytes", capacity.Required, capacity.Available)}
	}
	if err := client.StageApplianceForBoard(ctx, m, content, board); err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return nil
}

// ActivateApplianceImage selects a staged image for a trial boot and reboots
// the kit, ending anything it runs. The caller activates only when the kit
// is idle; the kit lease refuses it while another client holds the kit.
func (s *Service) ActivateApplianceImage(parent context.Context, image string) error {
	if !appliance.ValidHash(image) {
		return canonicalError(protocol.CodeBadRequest, errors.New("invalid image SHA-256"))
	}
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	client, err := s.applianceImages(ctx)
	if err != nil {
		return err
	}
	if err := client.ActivateAppliance(ctx, image); err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return nil
}

// ConfirmApplianceImage confirms the running boot's trial once the agent
// reports raw idle. It confirms only the image this boot is trying.
func (s *Service) ConfirmApplianceImage(parent context.Context) (appliance.BootStatus, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	client, err := s.applianceImages(ctx)
	if err != nil {
		return appliance.BootStatus{}, err
	}
	status, err := client.ApplianceStatus(ctx)
	if err != nil {
		return appliance.BootStatus{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if !status.Trial || status.TrialBootID != status.BootID || status.TrialImage != status.ImageSHA256 {
		return bootStatus(status), canonicalError(protocol.CodeBadRequest, errors.New("this boot is not an image trial"))
	}
	if !status.RawIdleReady {
		return bootStatus(status), canonicalError(protocol.CodeBusy, errors.New("the kit is not idle yet"))
	}
	if err := client.ConfirmAppliance(ctx, status.BootID, status.ImageSHA256); err != nil {
		return bootStatus(status), canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	confirmed, err := client.ApplianceStatus(ctx)
	if err != nil {
		return bootStatus(status), canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return bootStatus(confirmed), nil
}

func bootStatus(s targetclient.ApplianceStatus) appliance.BootStatus {
	return appliance.BootStatus{
		Board: s.Board, BootID: s.BootID, ImageSHA256: s.ImageSHA256, Trial: s.Trial, RawIdleReady: s.RawIdleReady,
		Good: s.Good, Previous: s.Previous, Pending: s.Pending, TrialBootID: s.TrialBootID, TrialImage: s.TrialImage, Corrupt: s.Corrupt,
	}
}
