package hostclient

import (
	"context"
	"net/http"
	"net/url"
)

// NetworkShare is a network share the kit remembers. Path is the local
// folder it is served at while Mounted; games folders inside it are added
// with that path.
type NetworkShare struct {
	ID       string `json:"id"`
	Server   string `json:"server"`
	Share    string `json:"share"`
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path"`
	Mounted  bool   `json:"mounted"`
	Error    string `json:"error,omitempty"`
}

// NetworkShares is GET /api/v1/library/network-shares. Supported is false
// on a kit whose system has no FUSE (DE25 cards made before it was added).
type NetworkShares struct {
	Supported bool           `json:"supported"`
	Shares    []NetworkShare `json:"shares"`
}

// ListNetworkShares loads GET /api/v1/library/network-shares.
func (c *Client) ListNetworkShares(ctx context.Context) (NetworkShares, error) {
	var result NetworkShares
	if err := c.getJSON(ctx, "/api/v1/library/network-shares", &result); err != nil {
		return NetworkShares{}, err
	}
	if result.Shares == nil {
		result.Shares = []NetworkShare{}
	}
	return result, nil
}

// AddNetworkShare posts /api/v1/library/network-shares: the kit mounts the
// share and remembers it with its password once that worked. An empty
// username is the guest account.
func (c *Client) AddNetworkShare(ctx context.Context, server, share, username, password, domain string) (NetworkShare, error) {
	body := map[string]string{"server": server, "share": share, "username": username, "password": password, "domain": domain}
	var result NetworkShare
	err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/network-shares", body, &result, http.StatusCreated)
	return result, err
}

// RemoveNetworkShare unmounts a share and forgets it.
func (c *Client) RemoveNetworkShare(ctx context.Context, id string) error {
	return c.doJSONStatuses(ctx, http.MethodDelete, "/api/v1/library/network-shares/"+url.PathEscape(id), nil, nil, http.StatusNoContent)
}
