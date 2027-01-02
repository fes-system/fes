package hostapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/zx81tapes"
	"github.com/fes-system/fes/sources/software/protocol"
)

func launcherMeshContentRead(method, path string) bool {
	return method == http.MethodGet && (path == "/api/v1/mesh/content/source" || path == "/api/v1/mesh/content/object")
}

// launcherMeshContentTarget admits a content GET from an enabled
// configured kit. The foreground selected target is not consulted.
// A service that does not publish a target list admits only an id
// paired to the matched token.
func (a *applicationHandler) launcherMeshContentTarget(headerID string, paired map[string]struct{}) bool {
	if headerID == "" {
		return false
	}
	provider, ok := a.service.(interface{ LibrarySettings() fogcast.LibraryConfig })
	if !ok {
		_, ok := paired[headerID]
		return ok
	}
	settings := provider.LibrarySettings()
	if len(settings.Targets) == 0 {
		_, ok := paired[headerID]
		return ok
	}
	for _, target := range settings.Targets {
		if target.Enabled && target.TargetID == headerID {
			return true
		}
	}
	return false
}

// launcherPairedRead is a catalogue, presentation, or core-entry GET any
// enabled paired kit may perform, whether or not that kit is the selected target.
func launcherPairedRead(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	switch path {
	case "/api/v1/core-catalog", "/api/v1/core-expansions", "/api/v1/library/firmware/bundled", "/api/v1/kit/software/releases", "/api/v1/games", "/api/v1/games/window", "/api/v1/platforms", "/api/v1/health", "/api/v1/status", "/api/v1/session/disc", "/api/v1/session/input", "/api/v1/launcher/kit-lease", "/api/v1/library/attract", "/api/v1/library/cache", "/api/v1/library/collections", "/api/v1/library/core-entries", "/api/v1/library/facets", "/api/v1/library/hardware", "/api/v1/library/releases", "/api/v1/library/titles", "/api/v1/library/zx81-tapes", "/api/v1/core-packages", "/api/v1/target/capabilities", "/api/v1/target/core-packages", "/api/v1/target/core-selections":
		return true
	}
	return launcherArtworkPath(path) || launcherPresentationGamePath(path) || launcherGamePath(path) || launcherCoreEntryPath(path) || launcherCorePackageReadPath(path) || launcherROMSelectionPath(path) || launcherExpansionReadPath(path) || launcherCoreCatalogSetupPath(path)
}

// launcherCatalogFirmwarePath is one catalog firmware object (ADR 0014),
// which the launcher installs with its core.
func launcherCatalogFirmwarePath(path string) bool {
	id, ok := strings.CutPrefix(path, "/api/v1/library/firmware/catalog/")
	return ok && catalogFirmwareIDRE.MatchString(id)
}

var catalogFirmwareIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

func launcherGamePath(path string) bool {
	const prefix = "/api/v1/games/"
	return strings.HasPrefix(path, prefix) && protocol.ValidateGameID(path[len(prefix):]) == nil
}

// kitTarget resolves a paired target id to its configured name.
// An enabled library target matches on id. An empty target list does not.
// With no library settings, only the selected target id matches and the
// name stays empty so launch keeps the historical body.
func (a *applicationHandler) kitTarget(id string) (string, bool) {
	if id == "" {
		return "", false
	}
	provider, ok := a.service.(interface{ LibrarySettings() fogcast.LibraryConfig })
	if !ok {
		if id == a.selectedTargetID() {
			return "", true
		}
		return "", false
	}
	settings := provider.LibrarySettings()
	if len(settings.Targets) == 0 {
		return "", false
	}
	for _, target := range settings.Targets {
		if target.Enabled && target.TargetID == id {
			return target.Name, true
		}
	}
	return "", false
}

// sessionOwnerID is the foreground session target. A reported id wins.
// Otherwise the selected target owns the session.
func (a *applicationHandler) sessionOwnerID() string {
	if provider, ok := a.service.(interface{ SessionTarget() (string, string) }); ok {
		_, id := provider.SessionTarget()
		if id != "" {
			return id
		}
	}
	return a.selectedTargetID()
}

// writeKitSession reports one paired kit's own play. It does not read
// or mutate the foreground session.
func (a *applicationHandler) writeKitSession(w http.ResponseWriter, r *http.Request, name, id string) {
	if _, scoped := a.service.(interface {
		StatusTarget(context.Context, string) (protocol.Status, error)
	}); scoped && name != "" {
		// Observe the paired kit, including live interfaces and core generation.
		// The lightweight play list cannot establish a physical display binding.
		result, err := a.session.forTarget(name).status(fogcast.WithPairedTarget(r.Context(), id))
		if err != nil {
			writeSessionError(w, err)
			return
		}
		result.TargetID = id
		writeJSON(w, http.StatusOK, result)
		return
	}
	result := sessionResult{Target: name, TargetID: id, State: protocol.StateIdle}
	if lister, ok := a.service.(interface{ PlaySessions() []fogcast.PlaySession }); ok {
		for _, play := range lister.PlaySessions() {
			if play.Target != name {
				continue
			}
			result.State = protocol.StateActive
			if a.session != nil {
				result.ID = a.session.forTarget(name).id
			}
			result.Execution = play.Execution
			if play.GameID != "" {
				gameID := play.GameID
				result.GameID = &gameID
			}
			if play.System != "" {
				system := play.System
				result.System = &system
			}
			break
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// rewriteLauncherLaunch pins POST /api/v1/session/launch to this kit.
// An explicit target also skips mesh placement. That is intended: the
// kit menu launches on the kit itself.
func rewriteLauncherLaunch(w http.ResponseWriter, r *http.Request, name string) bool {
	limited := http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(limited)
	var fields map[string]json.RawMessage
	if decoder.Decode(&fields) != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false
	}
	if raw, present := fields["target"]; present {
		var target string
		if json.Unmarshal(raw, &target) != nil || target != name {
			writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
			return false
		}
	}
	encoded, err := json.Marshal(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false
	}
	fields["target"] = encoded
	body, err := json.Marshal(fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false
	}
	_ = limited.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return true
}

func launcherOperation(method, path string) bool {
	if storageOperation(method, path) {
		return true
	}
	if launcherLiveMutation(method, path) || method == http.MethodPost && launcherTapeImportPath(path) {
		return true
	}
	if launcherShelfOperation(method, path) || launcherCoreSettingsOperation(method, path) {
		return true
	}
	if method == http.MethodPut && (launcherExpansionSelectionPath(path) || launcherSlotExpansionSelectionPath(path)) {
		return true
	}
	if method == http.MethodPut && (launcherROMSelectionPath(path) || launcherHiddenGamePath(path)) {
		return true
	}
	if method == http.MethodPut && launcherCoreMediaSelectionPath(path) {
		return true
	}
	if method == http.MethodPut && (launcherCoreEntrySubPath(path, "/media-name") || launcherCoreEntrySubPath(path, "/media-set")) {
		return true
	}
	if (method == http.MethodPut || method == http.MethodDelete) && launcherCoreEntryPath(path) {
		return true
	}
	if (method == http.MethodPut || method == http.MethodDelete) && launcherTargetCoreSelectionPath(path) {
		return true
	}
	if method == http.MethodDelete && launcherTargetCorePackagePath(path) {
		return true
	}
	if method == http.MethodPut && launcherCatalogFirmwarePath(path) {
		return true
	}
	switch method + " " + path {
	case "GET /api/v1/core-catalog", "POST /api/v1/core-catalog/install", "POST /api/v1/core-catalog/entries", "POST /api/v1/library/atari-st-disks", "GET /api/v1/core-expansions", "POST /api/v1/core-expansions", "GET /api/v1/library/firmware/bundled", "GET /api/v1/kit/software/releases", "GET /api/v1/games", "GET /api/v1/games/window", "GET /api/v1/platforms", "GET /api/v1/health", "GET /api/v1/launcher/kit-lease", "GET /api/v1/status", "GET /api/v1/session", "GET /api/v1/session/disc", "GET /api/v1/session/input", "GET /api/v1/library/attract", "GET /api/v1/library/cache", "GET /api/v1/library/collections", "GET /api/v1/library/core-entries", "GET /api/v1/library/facets", "GET /api/v1/library/hardware", "GET /api/v1/library/releases", "GET /api/v1/library/titles", "GET /api/v1/library/zx81-tapes", "GET /api/v1/core-packages", "POST /api/v1/core-packages", "POST /api/v1/core-packages/with-video-parts", "POST /api/v1/target/core-packages/prune", "GET /api/v1/target/capabilities", "GET /api/v1/target/core-packages", "GET /api/v1/target/core-selections", "GET /api/v1/mesh/content/source", "GET /api/v1/mesh/content/object", "POST /api/v1/session/launch", "POST /api/v1/session/stop", "POST /api/v1/core-media", "POST /api/v1/core-media/hard-disk", "POST /api/v1/core-media/cd", "POST /api/v1/library/core-entries":
		return true
	}
	return method == http.MethodGet && (launcherArtworkPath(path) || launcherPresentationGamePath(path) || launcherGamePath(path) || launcherCoreEntryPath(path) || launcherCorePackageReadPath(path) || launcherROMSelectionPath(path) || launcherExpansionReadPath(path) || launcherCoreCatalogSetupPath(path))
}

// launcherShelfOperation admits a family's disk shelf: its list, a new disk,
// and the four actions on one disk.
func launcherShelfOperation(method, path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/library/disk-shelves/")
	if !ok {
		return false
	}
	core, rest, more := strings.Cut(rest, "/")
	if !validShelfCore(core) {
		return false
	}
	if !more {
		return method == http.MethodGet || method == http.MethodPost
	}
	game, action, ok := strings.Cut(rest, "/")
	if !ok || method != http.MethodPost || protocol.ValidateGameID(game) != nil {
		return false
	}
	return action == "copy" || action == "revert" || action == "rename" || action == "delete"
}

// launcherCoreSettingsOperation admits reading and changing the next-launch
// settings the kit keeps for one title or one port.
func launcherCoreSettingsOperation(method, path string) bool {
	return method == http.MethodPost && path == savedCoreOptionsPath || (method == http.MethodGet || method == http.MethodPut) && launcherCoreEntrySubPath(path, "/settings")
}

func launcherCoreCatalogSetupPath(path string) bool {
	const prefix, suffix = "/api/v1/core-catalog/", "/setup"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	return catalogCoreRE.MatchString(strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix))
}

func launcherCoreEntryPath(path string) bool {
	const prefix = "/api/v1/library/core-entries/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	game := path[len(prefix):]
	return game != "" && !strings.Contains(game, "/") && protocol.ValidateGameID(game) == nil
}

func launcherTargetCoreSelectionPath(path string) bool {
	const prefix = "/api/v1/target/core-selections/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	coreID := path[len(prefix):]
	return coreID != "" && !strings.Contains(coreID, "/") && kitCoreIDRE.MatchString(coreID)
}

func launcherTargetCorePackagePath(path string) bool {
	const prefix = "/api/v1/target/core-packages/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	id := path[len(prefix):]
	if len(id) != 64 {
		return false
	}
	for _, ch := range id {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

// launcherCorePackageReadPath admits only the installed package descriptor and
// its declared media-capability projection. It does not expose package upload,
// compatibility mutation, or arbitrary package subroutes on the kit listener.
func launcherCorePackageReadPath(path string) bool {
	const prefix, mediaSuffix = "/api/v1/core-packages/", "/media-capabilities"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	id := strings.TrimPrefix(path, prefix)
	if strings.HasSuffix(id, mediaSuffix) {
		id = strings.TrimSuffix(id, mediaSuffix)
	}
	if len(id) != 64 {
		return false
	}
	for _, ch := range id {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func launcherROMSelectionPath(path string) bool {
	const prefix, suffix = "/api/v1/library/core-entries/", "/rom"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	game := path[len(prefix) : len(path)-len(suffix)]
	return game != "" && !strings.Contains(game, "/") && protocol.ValidateGameID(game) == nil
}

// launcherHiddenGamePath admits hiding one game on a core, or listing it again.
func launcherHiddenGamePath(path string) bool {
	game, ok := strings.CutPrefix(path, "/api/v1/library/hidden-games/")
	return ok && protocol.ValidateGameID(game) == nil
}

func launcherCoreMediaSelectionPath(path string) bool {
	const prefix, suffix = "/api/v1/library/core-entries/", "/media"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	game := path[len(prefix) : len(path)-len(suffix)]
	return game != "" && !strings.Contains(game, "/") && protocol.ValidateGameID(game) == nil
}

// launcherCoreEntrySubPath admits /api/v1/library/core-entries/{game}{suffix}
// for one valid game ID.
func launcherCoreEntrySubPath(path, suffix string) bool {
	const prefix = "/api/v1/library/core-entries/"
	if len(path) <= len(prefix)+len(suffix) || !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	game := path[len(prefix) : len(path)-len(suffix)]
	return game != "" && !strings.Contains(game, "/") && protocol.ValidateGameID(game) == nil
}

// launcherExpansionSelectionPath admits the single-socket next-start selection.
// Multi-socket writes are admitted separately, with an explicit physical slot.
func launcherExpansionSelectionPath(path string) bool {
	const prefix = "/api/v1/library/core-entries/"
	const suffix = "/expansion"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	game := path[len(prefix) : len(path)-len(suffix)]
	if game == "" || strings.Contains(game, "/") {
		return false
	}
	return protocol.ValidateGameID(game) == nil
}

func launcherExpansionReadPath(path string) bool {
	const prefix = "/api/v1/library/core-entries/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	for _, suffix := range []string{"/expansion", "/expansions"} {
		if strings.HasSuffix(path, suffix) {
			return launcherCoreEntryPath(strings.TrimSuffix(path, suffix))
		}
	}
	return false
}

func launcherSlotExpansionSelectionPath(path string) bool {
	const marker = "/expansions/"
	base, slot, ok := strings.Cut(path, marker)
	return ok && launcherCoreEntryPath(base) && len(slot) == 1 && slot[0] >= '1' && slot[0] <= '7'
}

func launcherLiveMutation(method, path string) bool {
	return method == http.MethodPost && (path == "/api/v1/session/display" || path == "/api/v1/session/cpu-hdmi" || path == "/api/v1/session/core-options" || path == "/api/v1/session/recording" || path == "/api/v1/session/live-media" ||
		path == "/api/v1/session/live-media/clear" || path == "/api/v1/session/cartridge" ||
		path == "/api/v1/session/disk/insert" || path == "/api/v1/session/disk/eject" ||
		path == "/api/v1/session/cd/insert" || path == "/api/v1/session/cd/eject")
}

func launcherTapeImportPath(path string) bool {
	const prefix, suffix = "/api/v1/library/zx81-tapes/", "/import"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	_, ok := zx81tapes.Lookup(strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix))
	return ok
}

func launcherArtworkPath(path string) bool {
	const prefix = "/api/v1/presentation/artwork/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	handle := path[len(prefix):]
	if len(handle) != 64 {
		return false
	}
	for _, r := range handle {
		if r >= 'A' && r <= 'F' {
			r += 'a' - 'A'
		}
		if r < '0' || (r > '9' && r < 'a') || r > 'f' {
			return false
		}
	}
	return true
}

func launcherPresentationGamePath(path string) bool {
	const prefix = "/api/v1/presentation/games/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return protocol.ValidateGameID(path[len(prefix):]) == nil
}

func (a *applicationHandler) selectedTargetID() string {
	if provider, ok := a.service.(interface{ LibrarySettings() fogcast.LibraryConfig }); ok {
		settings := provider.LibrarySettings()
		for _, target := range settings.Targets {
			if target.Name == settings.SelectedTarget && target.Enabled {
				return target.TargetID
			}
		}
		return ""
	}
	if connection := targetConnection(a.service); connection != nil {
		return connection.TargetID
	}
	return ""
}
