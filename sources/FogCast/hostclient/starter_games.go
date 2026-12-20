package hostclient

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
)

// InstallStarterGame uploads a starter game archive from the catalog to the
// kit host, which puts the game in its system's Starter games folder.
func (c *Client) InstallStarterGame(ctx context.Context, id string, archive []byte) error {
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/library/starter-games/"+url.PathEscape(id), bytes.NewReader(archive))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(archive))
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.libraryOperation().httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return APIStatusError(resp.StatusCode, body)
	}
	return nil
}
