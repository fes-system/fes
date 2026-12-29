package targetclient

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	diskImageProbePath = "/v1/library/disk-images/probe"
	diskImageStagePath = "/v1/library/disk-images"
	discImageProbePath = "/v1/library/disc-images/probe"
	discImageStagePath = "/v1/library/disc-images"
)

// diskImagesUnsupported is how an agent that predates hard-disk staging
// answers: its mux has no such route.
func diskImagesUnsupported() error {
	return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "admission",
		Message: "the FES software predates hard-disk images; update the FES software"}
}

// DiskImage reports whether the kit holds a staged hard-disk image.
func (c *Client) DiskImage(ctx context.Context, sha256 string) (protocol.DiskImageStatus, error) {
	if !lowerHex(sha256, 64) {
		return protocol.DiskImageStatus{}, fmt.Errorf("disk image identity is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(diskImageProbePath, nil).String(), http.NoBody)
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set(protocol.DiskImageHeader, sha256)
	return c.diskImageExchange(request, sha256)
}

// StageDiskImage stores a hard-disk image on the kit; the kit verifies its
// digest before it can be launched.
func (c *Client) StageDiskImage(ctx context.Context, sha256 string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	return c.uploadImage(ctx, sha256, size, body, false)
}

// StageNDSCard keeps partial sectors intact without changing disk admission.
func (c *Client) StageNDSCard(ctx context.Context, sha256 string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	return c.uploadImage(ctx, sha256, size, body, true)
}

func (c *Client) uploadImage(ctx context.Context, sha256 string, size int64, body io.Reader, card bool) (protocol.DiskImageStatus, error) {
	validSize := protocol.AdmitStagedDiskImageSize(size)
	if card {
		validSize = protocol.AdmitNDSCardSize(size)
	}
	if !lowerHex(sha256, 64) || !validSize || body == nil {
		return protocol.DiskImageStatus{}, fmt.Errorf("disk image upload is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(diskImageStagePath, nil).String(), readOnlyReader{Reader: body})
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	request.ContentLength = size
	if card {
		request.Header.Set(protocol.ImageRoleHeader, string(protocol.NDSPlatform))
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(protocol.DiskImageHeader, sha256)
	if err := c.authorizeMutation(request); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	return c.diskImageExchange(request, sha256)
}

// DiscImage reports the staged game disc the kit made from source.
func (c *Client) DiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, error) {
	if !lowerHex(source, 64) {
		return protocol.DiskImageStatus{}, fmt.Errorf("disc source is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(discImageProbePath, nil).String(), http.NoBody)
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	request.Header.Set(protocol.DiscSourceHeader, source)
	return c.discImageExchange(c.httpClient, request)
}

// StageDiscImage stores a game disc on the kit, which answers with the digest
// of the bytes it wrote.
func (c *Client) StageDiscImage(ctx context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	if !lowerHex(source, 64) || !protocol.AdmitDiscImageSize(size) || body == nil {
		return protocol.DiskImageStatus{}, fmt.Errorf("disc image upload is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(discImageStagePath, nil).String(), readOnlyReader{Reader: body})
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	request.ContentLength = size
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(protocol.DiscSourceHeader, source)
	if err := c.authorizeMutation(request); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	// The disc is unpacked and written to the card while it is sent, so the
	// caller's context bounds the upload, not the client's own timeout.
	client := *c.httpClient
	client.Timeout = 0
	return c.discImageExchange(&client, request)
}

func (c *Client) discImageExchange(client *http.Client, request *http.Request) (protocol.DiskImageStatus, error) {
	request.Header.Set("Authorization", "Bearer "+c.token)
	response, err := client.Do(request)
	if err != nil {
		return protocol.DiskImageStatus{}, newTransferError(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return protocol.DiskImageStatus{}, diskImagesUnsupported()
	}
	var status protocol.DiskImageStatus
	if err := decodeResponse(response, &status); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	if status.Staged && (!lowerHex(status.SHA256, 64) || !protocol.AdmitDiscImageSize(status.Size)) {
		return protocol.DiskImageStatus{}, fmt.Errorf("disc image response is invalid")
	}
	return status, nil
}

func (c *Client) diskImageExchange(request *http.Request, sha256 string) (protocol.DiskImageStatus, error) {
	response, err := c.httpClient.Do(request)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return protocol.DiskImageStatus{}, newTransferError(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return protocol.DiskImageStatus{}, diskImagesUnsupported()
	}
	var status protocol.DiskImageStatus
	if err := decodeResponse(response, &status); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	if status.SHA256 != sha256 || (status.Staged && !protocol.AdmitStagedDiskImageSize(status.Size) && !protocol.AdmitNDSCardSize(status.Size)) || (!status.Staged && status.Size != 0) {
		return protocol.DiskImageStatus{}, fmt.Errorf("disk image response does not match the request")
	}
	return status, nil
}
