package hostclient

import (
	"context"
	"net/http"
)

// ShareServer is a file server the kit found on its network.
type ShareServer struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Via     []string `json:"via"`
}

// FindShareServers loads GET /api/v1/library/shares, which listens for
// about two seconds.
func (c *Client) FindShareServers(ctx context.Context) ([]ShareServer, error) {
	var result struct {
		Servers []ShareServer `json:"servers"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/shares", &result); err != nil {
		return nil, err
	}
	if result.Servers == nil {
		result.Servers = []ShareServer{}
	}
	return result.Servers, nil
}

// ListShares posts /api/v1/library/shares/list: a server's disk shares for
// that account (an empty username is the guest account).
func (c *Client) ListShares(ctx context.Context, address, username, password, domain string) ([]string, error) {
	body := map[string]string{"address": address, "username": username, "password": password, "domain": domain}
	var result struct {
		Shares []string `json:"shares"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/library/shares/list", body, &result); err != nil {
		return nil, err
	}
	if result.Shares == nil {
		result.Shares = []string{}
	}
	return result.Shares, nil
}
