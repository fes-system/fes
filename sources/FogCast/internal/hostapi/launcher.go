package hostapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

// LauncherPairing is one kit authorized on the launcher listener.
// A bearer identifies exactly one kit: a token appears once and a target
// id appears once.
type LauncherPairing struct {
	Token    string `json:"token"`
	TargetID string `json:"target_id"`
}

// LauncherConfig authorizes one or more paired kits. The secret is separate
// from the host-to-agent bearer and is never returned through the application
// API. When either top-level field is set, both are required and count as one
// pairing, ahead of Pairings.
type LauncherConfig struct {
	Token    string            `json:"token,omitempty"`
	TargetID string            `json:"target_id,omitempty"`
	Pairings []LauncherPairing `json:"pairings,omitempty"`
}

// ErrLauncherSharedToken rejects a launcher configuration in which one
// bearer is paired with more than one target_id. Session stop, status and
// input are owner-scoped per kit, so a shared bearer would let one kit act
// as another. The message names the fix and never includes the token.
var ErrLauncherSharedToken = errors.New("launcher pairing token is shared by more than one target_id; mint a separate per-kit bearer for each paired kit")

type launcherTokenGroup struct {
	token   string
	targets map[string]struct{}
}

func (c LauncherConfig) effectivePairings() ([]LauncherPairing, error) {
	var out []LauncherPairing
	if c.Token != "" || c.TargetID != "" {
		if c.Token == "" || c.TargetID == "" {
			return nil, errors.New("invalid launcher configuration")
		}
		out = append(out, LauncherPairing{Token: c.Token, TargetID: c.TargetID})
	}
	return append(out, c.Pairings...), nil
}

func validLauncherToken(token string) bool {
	if len(token) < 32 || len(token) > 256 || strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\t ") {
		return false
	}
	for _, b := range []byte(token) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}

func (c LauncherConfig) Validate() error {
	pairings, err := c.effectivePairings()
	if err != nil || len(pairings) == 0 || len(pairings) > 32 {
		return errors.New("invalid launcher configuration")
	}
	seen := make(map[string]struct{}, len(pairings))
	for _, pairing := range pairings {
		if !validLauncherToken(pairing.Token) || !discovery.ValidID(pairing.TargetID) {
			return errors.New("invalid launcher configuration")
		}
		if _, dup := seen[pairing.TargetID]; dup {
			return errors.New("invalid launcher configuration")
		}
		seen[pairing.TargetID] = struct{}{}
	}
	// Every pair is compared in constant time; the loop does not stop at
	// the first match.
	shared := 0
	for i := range pairings {
		for j := i + 1; j < len(pairings); j++ {
			shared |= subtle.ConstantTimeCompare([]byte(pairings[i].Token), []byte(pairings[j].Token))
		}
	}
	if shared == 1 {
		return ErrLauncherSharedToken
	}
	return nil
}

// tokenGroups buckets effective pairings by distinct token. Validate
// admits one target id per token, so each group names one kit.
func (c LauncherConfig) tokenGroups() ([]launcherTokenGroup, error) {
	pairings, err := c.effectivePairings()
	if err != nil {
		return nil, err
	}
	groups := make([]launcherTokenGroup, 0, len(pairings))
	index := make(map[string]int, len(pairings))
	for _, pairing := range pairings {
		slot, ok := index[pairing.Token]
		if !ok {
			slot = len(groups)
			index[pairing.Token] = slot
			groups = append(groups, launcherTokenGroup{token: pairing.Token, targets: map[string]struct{}{}})
		}
		groups[slot].targets[pairing.TargetID] = struct{}{}
	}
	return groups, nil
}

// UsesToken reports whether token equals any configured pairing token.
// Comparison does not stop at the first hit and does not echo the token.
// An empty token is never a pairing token.
func (c LauncherConfig) UsesToken(token string) bool {
	if token == "" {
		return false
	}
	matched := subtle.ConstantTimeCompare([]byte(c.Token), []byte(token))
	for i := range c.Pairings {
		matched |= subtle.ConstantTimeCompare([]byte(c.Pairings[i].Token), []byte(token))
	}
	return matched == 1
}

// matchLauncherToken compares the Authorization header with every distinct
// pairing token. It does not return on the first hit.
func matchLauncherToken(groups []launcherTokenGroup, authorization string) (map[string]struct{}, bool) {
	auth := []byte(authorization)
	var targets map[string]struct{}
	matched := 0
	for i := range groups {
		equal := subtle.ConstantTimeCompare(auth, []byte("Bearer "+groups[i].token))
		if equal == 1 {
			targets = groups[i].targets
		}
		matched |= equal
	}
	if matched != 1 {
		return nil, false
	}
	return targets, true
}

type applicationHandler struct {
	targetMu    sync.RWMutex
	browser     http.Handler
	routes      http.Handler
	service     Service
	remoteInput host.RemoteInputController
	session     *sessionCoordinator
	streamHub   *StreamHub
}

func (a *applicationHandler) StreamHub() *StreamHub {
	return a.streamHub
}

type launcherTargetContextKey struct{}

func withLauncherTarget(ctx context.Context, target string) context.Context {
	return context.WithValue(ctx, launcherTargetContextKey{}, target)
}

func launcherTargetFromContext(ctx context.Context) string {
	target, _ := ctx.Value(launcherTargetContextKey{}).(string)
	return target
}

func (a *applicationHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/library/settings" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		// Settings updates already serialize their actual persistence in the
		// service. Preserve concurrent patch admission while excluding paired
		// launcher operations between their target check and execution.
		a.targetMu.RLock()
		defer a.targetMu.RUnlock()
	}
	a.browser.ServeHTTP(w, r)
}

// NewLauncherHandler uses the same session coordinator as the browser API,
// while allowing only the explicitly enumerated launcher operations.
func NewLauncherHandler(api http.Handler, config LauncherConfig) (http.Handler, error) {
	a, ok := api.(*applicationHandler)
	groups, groupErr := config.tokenGroups()
	if !ok || config.Validate() != nil || groupErr != nil || len(groups) == 0 {
		return nil, errors.New("invalid launcher configuration")
	}
	return noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targets, authorized := matchLauncherToken(groups, r.Header.Get("Authorization"))
		if !authorized {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "launcher authentication required")
			return
		}
		headerID := r.Header.Get("X-FogCast-Target-ID")
		// Content GETs are how a kit reads BIOS, media, and expansion
		// while another target stays selected. They keep a launcher
		// bearer and name an enabled configured kit. They do not require
		// that kit to be paired to the presented token or to be the
		// foreground selection. Every other launcher operation does.
		contentRead := launcherMeshContentRead(r.Method, r.URL.Path)
		if contentRead {
			// Ensure calls this listener while Launch holds targetMu. Content
			// reads name an enabled kit, independent of foreground selection,
			// so they must not wait for the foreground operation to finish.
			if !a.launcherMeshContentTarget(headerID, targets) {
				writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
				return
			}
			a.routes.ServeHTTP(w, r)
			return
		}
		if _, pairedToken := targets[headerID]; !pairedToken {
			writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == ndsframe.Path {
			a.launcherNDSFrame(w, r, headerID)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/launcher/input" {
			a.launcherInput(w, r, headerID)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/launcher/kit-lease" {
			if provider, ok := a.service.(interface {
				PairedTargetStatus(context.Context, string) (kitlease.Status, bool, bool, error)
			}); ok {
				status, reachable, ready, err := provider.PairedTargetStatus(r.Context(), headerID)
				if err != nil {
					writeError(w, http.StatusServiceUnavailable, "TARGET_UNAVAILABLE", "paired target status is unavailable")
					return
				}
				status.TargetReachable, status.TargetReady = reachable, ready
				writeJSON(w, http.StatusOK, status)
				return
			}
			provider, ok := a.service.(interface {
				PairedTargetKitLeaseStatus(context.Context, string) (kitlease.Status, error)
			})
			if !ok {
				writeError(w, http.StatusServiceUnavailable, "TARGET_UNAVAILABLE", "paired target lease status is unavailable")
				return
			}
			status, err := provider.PairedTargetKitLeaseStatus(r.Context(), headerID)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "TARGET_UNAVAILABLE", "paired target lease status is unavailable")
				return
			}
			writeJSON(w, http.StatusOK, status)
			return
		}
		// Paired reads do not take targetMu. Launch holds it while running,
		// and health/cache reads for another kit must remain responsive.
		pairedRead := launcherPairedRead(r.Method, r.URL.Path)
		pairedStop := r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/stop"
		pairedLaunch := r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/launch"
		pairedMedia := launcherLiveMutation(r.Method, r.URL.Path)
		pairedStorage := storageOperation(r.Method, r.URL.Path)
		pairedImport := r.Method == http.MethodPost && (r.URL.Path == "/api/v1/core-media" || r.URL.Path == "/api/v1/core-media/hard-disk" || r.URL.Path == "/api/v1/core-media/cd" || r.URL.Path == "/api/v1/core-expansions" || r.URL.Path == "/api/v1/library/atari-st-disks" || r.URL.Path == "/api/v1/core-packages" || r.URL.Path == "/api/v1/core-packages/with-video-parts" || launcherTapeImportPath(r.URL.Path))
		if !pairedRead && !pairedStop && !pairedLaunch && !pairedMedia && !pairedImport && !pairedStorage {
			a.targetMu.Lock()
			defer a.targetMu.Unlock()
		}
		name, pairedKit := a.kitTarget(headerID)
		if !pairedKit {
			writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
			return
		}
		if explicitTarget := strings.TrimSpace(r.URL.Query().Get("target")); explicitTarget != "" && explicitTarget != name {
			writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the paired target")
			return
		}
		if !launcherOperation(r.Method, r.URL.Path) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "launcher operation is unavailable")
			return
		}
		if pairedStorage {
			a.routes.ServeHTTP(w, r)
			return
		}
		if pairedMedia {
			binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
			if !valid || name == "" || binding.Target != name || binding.TargetID != headerID || len(r.Header.Values(protocol.HostTargetIDHeader)) != 1 {
				writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher media binding does not match the paired target")
				return
			}
			r = r.WithContext(withLauncherTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		if pairedImport {
			// The kit's media selector imports any tape or disk it can insert.
			if r.URL.Path == "/api/v1/core-media" && (!protocol.AdmitRemovableMediaSize(r.ContentLength) || len(r.TransferEncoding) != 0) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("launcher media import requires 1..%d bytes", protocol.MaxRemovableMediaBytes))
				return
			}
			if r.URL.Path == "/api/v1/core-media/cd" && (!protocol.AdmitAtapiCdSize(r.ContentLength) || len(r.TransferEncoding) != 0) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", protocol.CdImageRequestError().Message)
				return
			}
			if r.URL.Path == "/api/v1/core-media/hard-disk" && (!protocol.AdmitHardDiskImportSize(r.ContentLength) || len(r.TransferEncoding) != 0) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", protocol.HardDiskImportSizeMessage)
				return
			}
			a.routes.ServeHTTP(w, r)
			return
		}
		if pairedRead {
			if r.URL.Path == "/api/v1/health" || r.URL.Path == "/api/v1/status" || r.URL.Path == "/api/v1/session/input" || r.URL.Path == "/api/v1/games" || launcherGamePath(r.URL.Path) || launcherCoreEntryPath(r.URL.Path) || r.URL.Path == "/api/v1/library/cache" || r.URL.Path == "/api/v1/kit/software/releases" || r.URL.Path == "/api/v1/target/capabilities" || r.URL.Path == "/api/v1/target/core-packages" || r.URL.Path == "/api/v1/target/core-selections" {
				r = r.WithContext(fogcast.WithPairedTarget(r.Context(), headerID))
			}
			if (r.URL.Path == "/api/v1/target/capabilities" || r.URL.Path == "/api/v1/target/core-packages" || r.URL.Path == "/api/v1/target/core-selections") && name != "" {
				r = r.WithContext(fogcast.WithSessionTarget(r.Context(), name))
			}
			r = r.WithContext(withLauncherTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		if pairedStop {
			r = r.WithContext(fogcast.WithPairedTarget(r.Context(), headerID))
			r = r.WithContext(withLauncherTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		if launcherShelfOperation(r.Method, r.URL.Path) || launcherCoreSettingsOperation(r.Method, r.URL.Path) {
			// Saved disk changes and title settings live on a kit: they are
			// this kit's, even when another target remains foreground.
			r = r.WithContext(fogcast.WithSessionTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && (launcherExpansionSelectionPath(r.URL.Path) || launcherSlotExpansionSelectionPath(r.URL.Path)) {
			// The body stays the caller's exact selection. This does not
			// rewrite a target or move the foreground host selection.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && launcherROMSelectionPath(r.URL.Path) {
			// The body stays the caller's exact named-ROM selection. This does
			// not rewrite a target or move the foreground host selection.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && launcherHiddenGamePath(r.URL.Path) {
			// The library's own choice for a core: it belongs to no target.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && launcherCoreMediaSelectionPath(r.URL.Path) {
			// The body stays the caller's exact next-start media selection. This
			// does not rewrite a target or move the foreground host selection.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && (launcherCoreEntrySubPath(r.URL.Path, "/media-name") || launcherCoreEntrySubPath(r.URL.Path, "/media-set")) {
			// The body stays the caller's exact selected-media name or disk
			// set. The host checks that this package and media are still
			// selected.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPut && launcherCoreEntryPath(r.URL.Path) {
			// The body stays the caller's exact package selection. Compatibility
			// and persistence checks must use this kit, even when another target
			// remains foreground.
			r = r.WithContext(fogcast.WithSessionTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		if ((r.Method == http.MethodPut || r.Method == http.MethodDelete) && launcherTargetCoreSelectionPath(r.URL.Path)) ||
			(r.Method == http.MethodDelete && launcherTargetCorePackagePath(r.URL.Path)) ||
			(r.Method == http.MethodPost && r.URL.Path == "/api/v1/target/core-packages/prune") {
			ctx := fogcast.WithPairedTarget(r.Context(), headerID)
			if name != "" {
				ctx = fogcast.WithSessionTarget(ctx, name)
			}
			a.routes.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if r.Method == http.MethodDelete && launcherCoreEntryPath(r.URL.Path) {
			// The service checks whether the entry is active on any target.
			a.routes.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost && (r.URL.Path == "/api/v1/library/core-entries" || r.URL.Path == "/api/v1/core-catalog/install" || r.URL.Path == "/api/v1/core-catalog/entries") {
			// System setup installs a package or creates one entry. The body
			// retains the selected catalog and package. Compatibility uses this
			// kit, even when another target remains foreground.
			r = r.WithContext(fogcast.WithSessionTarget(r.Context(), name))
			a.routes.ServeHTTP(w, r)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/session":
			if name == "" && headerID == a.sessionOwnerID() {
				a.routes.ServeHTTP(w, r)
				return
			}
			a.writeKitSession(w, r, name, headerID)
			return
		case "GET /api/v1/status", "GET /api/v1/session/input":
			if headerID != a.sessionOwnerID() {
				writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
				return
			}
			a.routes.ServeHTTP(w, r)
			return
		case "POST /api/v1/session/launch":
			// No library name preserves the old fakes: the selected target
			// must be this kit, and the body is forwarded unchanged.
			if name == "" {
				if a.selectedTargetID() != headerID {
					writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
					return
				}
				a.routes.ServeHTTP(w, r)
				return
			}
			// An explicit target also skips mesh placement. That is intended:
			// the kit menu launches on the kit itself.
			if !rewriteLauncherLaunch(w, r, name) {
				return
			}
			a.routes.ServeHTTP(w, r)
			return
		default:
			writeError(w, http.StatusNotFound, "NOT_FOUND", "launcher operation is unavailable")
		}
	})), nil
}
