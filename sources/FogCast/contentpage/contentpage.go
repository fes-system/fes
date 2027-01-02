// SPDX-License-Identifier: GPL-3.0-or-later

// Package contentpage exports the shared LAN browser content-upload HTML,
// HTTP constants, PIN/session/CSRF auth, router, and maintenance handlers used
// by both the Linux kit host and the bare-metal FesOS target.
package contentpage

import (
	_ "embed"
	"errors"
	"time"
)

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

	// PINTries is the number of wrong PIN attempts before rotating the PIN.
	PINTries = 10

	// SessionTTL is how long a browser login cookie stays valid.
	SessionTTL = 12 * time.Hour

	// MaxSessions caps the number of concurrent browser sessions.
	MaxSessions = 32

	// DefaultFailureDelay slows wrong PIN attempts when no override is supplied.
	DefaultFailureDelay = time.Second

	// MaxBackupArchiveSize caps maintenance backup/restore ZIP archives.
	MaxBackupArchiveSize = 20 << 20
)

// ErrInvalidBackup reports archive, manifest, path, size, or SHA-256 validation errors.
var ErrInvalidBackup = errors.New("invalid backup archive")
