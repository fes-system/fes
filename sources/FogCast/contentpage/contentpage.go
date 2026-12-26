// Package contentpage exports the shared LAN browser content-upload HTML and
// HTTP constants used by both the Linux kit host and the bare-metal FesOS target.
package contentpage

import _ "embed"

//go:embed content_page.html
var HTML []byte

const (
	// DefaultPort is the TCP port where the kit serves the LAN content upload page.
	DefaultPort = 8080

	// SessionCookie is the HttpOnly session cookie issued on successful PIN login.
	SessionCookie = "fes_content"

	// Header is the custom CSRF-mitigation header required on every API request.
	Header = "X-FES-Content"

	// ReserveBytes is kept free on the card after an upload for saves and catalog state.
	ReserveBytes = 64 << 20

	// CSP is the Content-Security-Policy header attached to the content page HTML.
	CSP = "default-src 'self'; img-src 'self' blob:; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'"
)
