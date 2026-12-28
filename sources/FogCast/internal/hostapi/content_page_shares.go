package hostapi

import (
	"net/http"
)

// The content page's Network share tab: long share addresses, names and
// passwords are typed on a phone or computer instead of with a pad. It
// drives the same host calls as the loopback API; the kit host mounts the
// share and keeps its password, and the TV picks the games folder inside.

// pageShares is the host's share service, or a 501 when this host does not
// mount shares (a desktop, or FesOS).
func (p *ContentPage) pageShares(w http.ResponseWriter) (networkShareService, bool) {
	return networkShares(w, p.service)
}

// findShareServers answers GET /api/shares/servers with the file servers
// that answered on the network.
func (p *ContentPage) findShareServers(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.pageShares(w); !ok {
		return
	}
	handleFindShareServers(w, r)
}

// listShares answers POST /api/shares/list {address, username, password,
// domain} with the server's folder shares; the password is not kept.
func (p *ContentPage) listShares(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.pageShares(w); !ok {
		return
	}
	handleListShares(w, r)
}

// addShare answers POST /api/shares {server, share, username, password,
// domain}: the host mounts the share and remembers it once that worked.
func (p *ContentPage) addShare(w http.ResponseWriter, r *http.Request) {
	handleAddNetworkShare(w, r, p.service)
}

// removeShare answers DELETE /api/shares/{id}.
func (p *ContentPage) removeShare(w http.ResponseWriter, r *http.Request) {
	handleRemoveNetworkShare(w, r, p.service)
}
