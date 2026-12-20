package targetclient

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	soundFontProbePath = "/v1/library/soundfonts/probe"
	soundFontStagePath = "/v1/library/soundfonts"
)

func soundFontsUnsupported() error {
	return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "admission",
		Message: "the kit's software predates SoundFont staging; install a newer kit bundle"}
}

// SoundFont reports whether the kit holds a staged SoundFont (.sf2).
func (c *Client) SoundFont(ctx context.Context, sha256 string) (protocol.SoundFontStatus, error) {
	if !lowerHex(sha256, 64) {
		return protocol.SoundFontStatus{}, fmt.Errorf("SoundFont identity is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(soundFontProbePath, nil).String(), http.NoBody)
	if err != nil {
		return protocol.SoundFontStatus{}, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set(protocol.SoundFontHeader, sha256)
	return c.soundFontExchange(request, sha256)
}

// StageSoundFont stores a SoundFont (.sf2) on the kit's data partition.
func (c *Client) StageSoundFont(ctx context.Context, sha256 string, size int64, body io.Reader) (protocol.SoundFontStatus, error) {
	if !lowerHex(sha256, 64) || !protocol.AdmitSoundFontSize(size) || body == nil {
		return protocol.SoundFontStatus{}, fmt.Errorf("SoundFont upload is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(soundFontStagePath, nil).String(), readOnlyReader{Reader: body})
	if err != nil {
		return protocol.SoundFontStatus{}, err
	}
	request.ContentLength = size
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(protocol.SoundFontHeader, sha256)
	if err := c.authorizeMutation(request); err != nil {
		return protocol.SoundFontStatus{}, err
	}
	return c.soundFontExchange(request, sha256)
}

func (c *Client) soundFontExchange(request *http.Request, sha256 string) (protocol.SoundFontStatus, error) {
	response, err := c.httpClient.Do(request)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return protocol.SoundFontStatus{}, newTransferError(err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return protocol.SoundFontStatus{}, soundFontsUnsupported()
	}
	var status protocol.SoundFontStatus
	if err := decodeResponse(response, &status); err != nil {
		return protocol.SoundFontStatus{}, err
	}
	if status.SHA256 != sha256 || (status.Staged && !protocol.AdmitSoundFontSize(status.Size)) || (!status.Staged && status.Size != 0) {
		return protocol.SoundFontStatus{}, fmt.Errorf("SoundFont response does not match the request")
	}
	return status, nil
}
