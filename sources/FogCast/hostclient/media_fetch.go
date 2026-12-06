package hostclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
)

// Attract loads GET /api/v1/library/attract?limit=N.
func (c *Client) Attract(ctx context.Context, limit int) (AttractPlaylist, error) {
	if limit <= 0 {
		limit = defaultAttractLimit
	}
	var page AttractPlaylist
	if err := c.getJSON(ctx, "/api/v1/library/attract?limit="+strconv.Itoa(limit), &page); err != nil {
		return AttractPlaylist{}, err
	}
	if page.Items == nil {
		page.Items = []AttractItem{}
	}
	if page.IdleSeconds <= 0 {
		page.IdleSeconds = defaultAttractIdleSeconds
	}
	return page, nil
}

// Artwork fetches raw cover bytes from GET /api/v1/presentation/artwork/{handle}.
func (c *Client) Artwork(ctx context.Context, handle string) ([]byte, string, error) {
	handle = NormalizeHandle(handle)
	if handle == "" {
		return nil, "", fmt.Errorf("artwork handle is invalid")
	}
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/presentation/artwork/"+handle, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "image/*")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxArtworkBytes)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", APIStatusError(resp.StatusCode, body)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// FetchVideoFile streams GET /api/v1/presentation/artwork/{handle} to a temp file.
// The caller must remove the file. Accept is video/*; the still Artwork path is unchanged.
func (c *Client) FetchVideoFile(ctx context.Context, handle string) (string, error) {
	handle = NormalizeHandle(handle)
	if handle == "" {
		return "", fmt.Errorf("artwork handle is invalid")
	}
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/presentation/artwork/"+handle, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "video/*")
	resp, err := c.videoHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil && len(body) == 0 {
			return "", readErr
		}
		return "", APIStatusError(resp.StatusCode, body)
	}
	contentType := resp.Header.Get("Content-Type")
	if imageContentType(contentType) {
		return "", fmt.Errorf("artwork is not video (%s)", contentType)
	}
	if resp.ContentLength > maxVideoBytes {
		return "", fmt.Errorf("video exceeds %d bytes", maxVideoBytes)
	}
	file, err := os.CreateTemp("", "fogcast-attract-*.bin")
	if err != nil {
		return "", err
	}
	path := file.Name()
	ok := false
	defer func() {
		_ = file.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	n, err := io.Copy(file, io.LimitReader(resp.Body, maxVideoBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxVideoBytes {
		return "", fmt.Errorf("video exceeds %d bytes", maxVideoBytes)
	}
	if resp.ContentLength >= 0 && n < resp.ContentLength {
		return "", fmt.Errorf("%w: read %d of %d bytes", ErrResponseTruncated, n, resp.ContentLength)
	}
	if n < 16 {
		return "", fmt.Errorf("video is too small")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var header [16]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		return "", err
	}
	if !videoContentType(contentType) && sniffVideoMIME(header[:]) == "" {
		return "", fmt.Errorf("artwork is not video (%s)", contentType)
	}
	ok = true
	return path, nil
}
