// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	defaultProgramWindowLimit = 50
	maxProgramWindowLimit     = 100
	maxProgramRecents         = 32
)

type nativeLocalCore struct {
	CoreID     string   `json:"core_id"`
	PackageID  string   `json:"package_id"`
	Name       string   `json:"name"`
	ABI        string   `json:"abi"`
	Needs      string   `json:"needs"`
	Launchable bool     `json:"launchable"`
	Block      string   `json:"block,omitempty"`
	Inputs     []string `json:"inputs,omitempty"`
}

func defaultProgramLibrarySettings() hostclient.LibrarySettings {
	return normalizeProgramLibrarySettings(hostclient.LibrarySettings{
		AttractIdleSeconds: 180,
		VideoProfile:       "direct",
	})
}

func normalizeProgramLibrarySettings(s hostclient.LibrarySettings) hostclient.LibrarySettings {
	if strings.TrimSpace(s.VideoProfile) == "" {
		s.VideoProfile = "direct"
	}
	if s.AttractIdleSeconds <= 0 {
		s.AttractIdleSeconds = 180
	}
	if s.PreferredRegions == nil {
		s.PreferredRegions = []string{}
	}
	if s.Targets == nil {
		s.Targets = []hostclient.LibraryTarget{}
	}
	if s.Libraries == nil {
		s.Libraries = []hostclient.LibraryRoot{}
	}
	if s.Systems == nil {
		s.Systems = []hostclient.LibrarySystem{}
	}
	return s
}

func programEntryKind(e ProgramEntry) string {
	if e.Request.Tape != (packagestore.TapeRequest{}) || e.Request.Disk != (packagestore.TapeRequest{}) {
		return "title"
	}
	return "machine"
}

func programEntryCoreID(e ProgramEntry) string {
	tryCandidate := func(raw string) (string, bool) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == "native" {
			return "", false
		}
		if trimmed == "pcxt" {
			trimmed = "pcxt-dos"
		}
		cand := "fes." + strings.TrimPrefix(trimmed, "fes.")
		if cand == "fes.menu" || cand == "fes.dreamcast" {
			return "", false
		}
		if _, ok := runtimeadmission.FindDE25StandardCore(cand); ok {
			return cand, true
		}
		if _, ok := de25CoreTitles[cand]; ok {
			return cand, true
		}
		if protocol.ValidateGameID(strings.TrimPrefix(cand, "fes.")) == nil && e.Request.PackageID != "" {
			return cand, true
		}
		return "", false
	}
	if coreID, ok := tryCandidate(e.System); ok {
		return coreID
	}
	if programEntryKind(e) == "machine" {
		if coreID, ok := tryCandidate(e.ID); ok {
			return coreID
		}
	}
	return ""
}

func programEntryGameKey(e ProgramEntry) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(e.Title), " "))
	if normalized != "" {
		return normalized
	}
	return strings.ToLower(strings.TrimSpace(e.ID))
}

func programLetterBucket(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "#"
	}
	c := trimmed[0]
	if c >= 'a' && c <= 'z' {
		c -= 'a' - 'A'
	}
	if c >= 'A' && c <= 'Z' {
		return string(c)
	}
	return "#"
}

func (b *ProgramBackend) recordRecent(gameID string) {
	if b == nil || gameID == "" {
		return
	}
	b.viewMu.Lock()
	defer b.viewMu.Unlock()
	filtered := make([]string, 0, min(len(b.recents)+1, maxProgramRecents))
	filtered = append(filtered, gameID)
	for _, id := range b.recents {
		if id == gameID {
			continue
		}
		filtered = append(filtered, id)
		if len(filtered) >= maxProgramRecents {
			break
		}
	}
	b.recents = filtered
}

func (b *ProgramBackend) recentRankLocked() map[string]int64 {
	ranks := make(map[string]int64, len(b.recents))
	total := int64(len(b.recents))
	for i, id := range b.recents {
		ranks[id] = total - int64(i)
	}
	return ranks
}

func programEntryToGame(e ProgramEntry, recentRank int64) hostclient.Game {
	sys := e.System
	if sys == "" {
		sys = "native"
	}
	var playCount int64
	if recentRank > 0 {
		playCount = 1
	}
	return hostclient.Game{
		ID:           e.ID,
		Title:        e.Title,
		System:       sys,
		CoreID:       programEntryCoreID(e),
		PackageID:    e.Request.PackageID,
		Execution:    "fpga_native",
		State:        "available",
		RootOnline:   true,
		Launchable:   true,
		PlayCount:    playCount,
		LastPlayedAt: recentRank,
		VariantCount: 1,
		GameKey:      programEntryGameKey(e),
	}
}

type programGameFilter struct {
	platform      string
	coreIDs       map[string]struct{}
	coreEntryKind string
	collection    string
	q             string
	sortMode      string
	applySort     bool
	favoritesOnly bool
	playedOnly    bool
	byGame        bool
}

func parseProgramGameFilter(r *http.Request) (programGameFilter, string) {
	values := r.URL.Query()
	reqKind := strings.TrimSpace(values.Get("core_entry_kind"))
	if reqKind != "" && reqKind != "machine" && reqKind != "title" {
		return programGameFilter{}, "core_entry_kind must be machine or title"
	}
	var coreIDSet map[string]struct{}
	for _, cid := range values["core_id"] {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		if coreIDSet == nil {
			coreIDSet = make(map[string]struct{})
		}
		coreIDSet[cid] = struct{}{}
	}
	f := programGameFilter{
		platform:      strings.TrimSpace(values.Get("platform")),
		coreIDs:       coreIDSet,
		coreEntryKind: reqKind,
		collection:    strings.TrimSpace(values.Get("collection")),
		q:             strings.ToLower(strings.TrimSpace(values.Get("q"))),
		sortMode:      strings.TrimSpace(values.Get("sort")),
		favoritesOnly: queryParamTrue(values.Get("favorites_only")),
		playedOnly:    queryParamTrue(values.Get("played_only")),
		byGame:        strings.TrimSpace(values.Get("grouped")) == "game",
	}
	if f.collection == "" {
		if f.favoritesOnly {
			f.collection = "favorites"
		} else if f.playedOnly {
			f.collection = "played"
		}
	}
	return f, ""
}

func queryParamTrue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (b *ProgramBackend) filterGamesLocked(f programGameFilter) []hostclient.Game {
	if f.platform != "" && f.platform != "fpga" {
		return []hostclient.Game{}
	}
	if f.collection == "favorites" {
		return []hostclient.Game{}
	}
	recentRank := b.recentRankLocked()
	onlyRecent := f.collection == "recents" || f.collection == "continue" || f.collection == "played"
	effectiveKind := f.coreEntryKind
	if effectiveKind == "" && f.byGame && !onlyRecent {
		effectiveKind = "title"
	}

	out := make([]hostclient.Game, 0, len(b.entries))
	seenGameKey := make(map[string]int)
	for _, e := range b.entries {
		kind := programEntryKind(e)
		if effectiveKind != "" && kind != effectiveKind {
			continue
		}
		coreID := programEntryCoreID(e)
		if len(f.coreIDs) > 0 {
			if _, ok := f.coreIDs[coreID]; !ok {
				continue
			}
		}
		rank := recentRank[e.ID]
		if onlyRecent && rank == 0 {
			continue
		}
		if f.q != "" && !strings.Contains(strings.ToLower(e.Title), f.q) && !strings.Contains(strings.ToLower(e.System), f.q) {
			continue
		}
		g := programEntryToGame(e, rank)
		if f.byGame {
			if idx, ok := seenGameKey[g.GameKey]; ok {
				out[idx].VariantCount++
				continue
			}
			seenGameKey[g.GameKey] = len(out)
		}
		out = append(out, g)
	}

	if onlyRecent && (!f.applySort || f.sortMode == "") {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].LastPlayedAt > out[j].LastPlayedAt
		})
	} else if f.applySort {
		switch f.sortMode {
		case "platform", "system":
			sort.SliceStable(out, func(i, j int) bool {
				if out[i].System != out[j].System {
					return out[i].System < out[j].System
				}
				return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
			})
		case "title":
			sort.SliceStable(out, func(i, j int) bool {
				ai, aj := strings.ToLower(out[i].Title), strings.ToLower(out[j].Title)
				if ai != aj {
					return ai < aj
				}
				return out[i].ID < out[j].ID
			})
		}
	}
	return out
}

func (b *ProgramBackend) handleGamesList(r *http.Request) (*http.Response, error) {
	f, errMsg := parseProgramGameFilter(r)
	if errMsg != "" {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", errMsg)
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "limit is invalid")
		}
		limit = parsed
	}
	cursorOffset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("cursor")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "cursor is invalid")
		}
		cursorOffset = parsed
	}
	b.viewMu.RLock()
	games := b.filterGamesLocked(f)
	b.viewMu.RUnlock()
	if cursorOffset >= len(games) {
		games = []hostclient.Game{}
	} else if cursorOffset > 0 {
		games = games[cursorOffset:]
	}
	nextCursor := ""
	if limit > 0 && len(games) > limit {
		nextCursor = strconv.Itoa(cursorOffset + limit)
		games = games[:limit]
	}
	resp := map[string]any{"games": games}
	if nextCursor != "" {
		resp["next_cursor"] = nextCursor
	}
	if f.coreEntryKind != "" {
		resp["core_entry_kind"] = f.coreEntryKind
	}
	return programResponse(r, http.StatusOK, resp)
}

func (b *ProgramBackend) handleGamesWindow(r *http.Request) (*http.Response, error) {
	f, errMsg := parseProgramGameFilter(r)
	if errMsg != "" {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", errMsg)
	}
	if queryParamTrue(r.URL.Query().Get("has_save")) {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "has_save filter is unsupported")
	}
	f.applySort = true
	if f.sortMode == "" {
		f.sortMode = "title"
	}
	limit := defaultProgramWindowLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "limit is invalid")
		}
		limit = min(parsed, maxProgramWindowLimit)
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "catalog offset is invalid")
		}
		offset = parsed
	}
	letter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("letter")))

	b.viewMu.RLock()
	all := b.filterGamesLocked(f)
	b.viewMu.RUnlock()

	letterOffsets := make(map[string]int, 27)
	for i, g := range all {
		bucket := programLetterBucket(g.Title)
		if _, exists := letterOffsets[bucket]; !exists {
			letterOffsets[bucket] = i
		}
	}
	if letter != "" {
		if idx, ok := letterOffsets[letter]; ok {
			offset = idx
		}
	}
	total := len(all)
	if offset > total {
		offset = total
	}
	end := min(offset+limit, total)
	slice := append([]hostclient.Game(nil), all[offset:end]...)
	if slice == nil {
		slice = []hostclient.Game{}
	}
	return programResponse(r, http.StatusOK, hostclient.GameWindowPage{
		Games:         slice,
		Total:         total,
		Offset:        offset,
		LetterOffsets: letterOffsets,
	})
}

// CatalogGames lists every program, machines and titles, in catalog order,
// as the serial state reports it.
func (b *ProgramBackend) CatalogGames() []hostclient.Game {
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	return b.filterGamesLocked(programGameFilter{})
}

func (b *ProgramBackend) handleGameByID(r *http.Request) (*http.Response, error) {
	rawID := strings.TrimPrefix(r.URL.Path, "/api/v1/games/")
	id, err := url.PathUnescape(rawID)
	if err != nil || id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
	}
	b.viewMu.RLock()
	ranks := b.recentRankLocked()
	var found *hostclient.Game
	for _, e := range b.entries {
		if e.ID == id {
			g := programEntryToGame(e, ranks[e.ID])
			found = &g
			break
		}
	}
	b.viewMu.RUnlock()
	if found == nil {
		return programError(r, http.StatusNotFound, "GAME_NOT_FOUND", "game was not found")
	}
	return programResponse(r, http.StatusOK, found)
}

func (b *ProgramBackend) handleGameReleases(r *http.Request) (*http.Response, error) {
	values := r.URL.Query()
	key := strings.TrimSpace(values.Get("game_key"))
	if key == "" || len(values) != 1 || len(values["game_key"]) != 1 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "game_key is required")
	}
	b.viewMu.RLock()
	ranks := b.recentRankLocked()
	titles := []hostclient.Game{}
	machines := []hostclient.Game{}
	for _, e := range b.entries {
		if programEntryGameKey(e) != key {
			continue
		}
		g := programEntryToGame(e, ranks[e.ID])
		if programEntryKind(e) == "title" {
			titles = append(titles, g)
		} else {
			machines = append(machines, g)
		}
	}
	b.viewMu.RUnlock()
	releases := titles
	if len(releases) == 0 {
		releases = machines
	}
	return programResponse(r, http.StatusOK, map[string]any{
		"game_key": key,
		"releases": releases,
	})
}

func (b *ProgramBackend) handleHardware(r *http.Request) (*http.Response, error) {
	b.viewMu.RLock()
	computers := make([]hostclient.ShelfComputer, 0, len(b.entries))
	for _, e := range b.entries {
		if programEntryKind(e) != "machine" {
			continue
		}
		coreID := programEntryCoreID(e)
		if coreID == "" {
			continue
		}
		computers = append(computers, hostclient.ShelfComputer{
			GameID:    e.ID,
			Title:     e.Title,
			CoreID:    coreID,
			PackageID: e.Request.PackageID,
			Ready:     true,
		})
	}
	sessionWire := b.wire
	b.viewMu.RUnlock()
	return programResponse(r, http.StatusOK, map[string]any{
		"machines":  []any{},
		"computers": computers,
		"packages":  []any{},
		"session":   sessionWire,
	})
}

func (b *ProgramBackend) handleKitLocalCores(r *http.Request) (*http.Response, error) {
	b.viewMu.RLock()
	cores := make([]nativeLocalCore, 0, len(b.entries))
	seen := make(map[string]struct{}, len(b.entries))
	for _, e := range b.entries {
		if programEntryKind(e) != "machine" {
			continue
		}
		coreID := programEntryCoreID(e)
		if coreID == "" || protocol.ValidateDigest(e.Request.PackageID) != nil {
			continue
		}
		if _, exists := seen[coreID]; exists {
			continue
		}
		seen[coreID] = struct{}{}
		cores = append(cores, nativeLocalCore{
			CoreID:     coreID,
			PackageID:  e.Request.PackageID,
			Name:       e.Title,
			ABI:        "fes.computer",
			Launchable: true,
			Inputs:     []string{"keyboard", "gamepad"},
		})
	}
	b.viewMu.RUnlock()
	return programResponse(r, http.StatusOK, map[string]any{"cores": cores})
}

func (b *ProgramBackend) handleLibrarySettings(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		b.viewMu.RLock()
		current := normalizeProgramLibrarySettings(b.librarySettings)
		b.viewMu.RUnlock()
		return programResponse(r, http.StatusOK, current)
	}
	var data []byte
	var err error
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, 4097))
		if err != nil {
			return nil, err
		}
	}
	if len(data) > 4096 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "request too large")
	}
	var patch hostclient.LibrarySettingsPatch
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid library settings patch")
	}
	b.viewMu.Lock()
	next := normalizeProgramLibrarySettings(b.librarySettings)
	if patch.AttractIdleSeconds != nil && *patch.AttractIdleSeconds > 0 {
		next.AttractIdleSeconds = *patch.AttractIdleSeconds
	}
	if patch.PreferredRegions != nil {
		next.PreferredRegions = slices.Clone(*patch.PreferredRegions)
	}
	if patch.VideoProfile != nil {
		if *patch.VideoProfile != "direct" && *patch.VideoProfile != "scanlines" {
			b.viewMu.Unlock()
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "unknown video profile")
		}
		next.VideoProfile = *patch.VideoProfile
	}
	if patch.SelectedTarget != nil {
		next.SelectedTarget = strings.TrimSpace(*patch.SelectedTarget)
	}
	next = normalizeProgramLibrarySettings(next)
	b.librarySettings = next
	b.viewMu.Unlock()
	return programResponse(r, http.StatusOK, next)
}

// DefaultDE25CoreRecords returns built-in catalog metadata for the 13 DE25
// standard cores so Tenfoot Rooms UI shows families, labels, makers and hints
// even when FES/COREREC.JSN is not staged on the card.
func DefaultDE25CoreRecords() []corecatalog.CoreRecord {
	defs := []corecatalog.CoreV2{
		{
			CoreID: "fes.zx81", Label: "Sinclair ZX81", System: "zx81", FamilyID: "zx81",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingSupported, ReleaseScope: corecatalog.ReleaseV1,
			Description:  "PAL · 8 KiB BASIC · 1 KiB RAM",
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB ZX81 BASIC ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Sinclair ZX81", Order: 10, Mark: "ZX81", Model: "ZX81",
				Media: "Cassette .p", Hint: "Type LOAD \"\", then RUN.",
				Maker: "Sinclair", Year: "1981", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "1K, or 16K with the RAM pack"},
					{Label: "Saves", Value: "SAVE keeps your program as a new cassette"},
				},
			},
		},
		{
			CoreID: "fes.zx80", Label: "Sinclair ZX80", System: "zx81", FamilyID: "zx81",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			Description:  "PAL · 4 KiB BASIC · 1 KiB RAM",
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 4 KiB ZX80 BASIC ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Sinclair ZX81", Order: 20, Mark: "ZX80", Model: "ZX80",
				Media: "Cassette .p", Hint: "Choose a saved program before starting.",
				Maker: "Sinclair", Year: "1980", Room: "example.core",
			},
		},
		{
			CoreID: "fes.ts1000", Label: "Timex Sinclair 1000", System: "zx81", FamilyID: "zx81",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			Description:  "NTSC · 8 KiB BASIC · 2 KiB RAM",
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB ZX81 or TS1000 ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Sinclair ZX81", Order: 30, Mark: "TS1000", Model: "TS1000",
				Media: "Cassette .p", Hint: "Type LOAD \"\", then RUN.",
				Maker: "Sinclair", Year: "1982", Room: "example.core",
			},
		},
		{
			CoreID: "fes.ts1500", Label: "Timex Sinclair 1500", System: "zx81", FamilyID: "zx81",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			Description:  "NTSC · 8 KiB BASIC · 16 KiB RAM",
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB TS1500 ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Sinclair ZX81", Order: 40, Mark: "TS1500", Model: "TS1500",
				Media: "Cassette .p", Hint: "Type LOAD \"\", then RUN.",
				Maker: "Sinclair", Year: "1983", Room: "example.core",
			},
		},
		{
			CoreID: "fes.spectrum", Label: "ZX Spectrum 48K", System: "spectrum", FamilyID: "spectrum",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 16 KiB 48K ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "ZX Spectrum", Order: 50, Mark: "48K", Model: "48K",
				Media: "Tape or snapshot", Hint: "Tape .tzx / .tap / .pzx / .csw; snapshot .z80 / .sna",
				Maker: "Sinclair", Year: "1982", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "48K"},
					{Label: "Sound", Value: "Beeper"},
					{Label: "Joysticks", Value: "Pad 1 is Kempston, pad 2 is Sinclair"},
					{Label: "Saves", Value: "Tape saving is not available yet"},
				},
			},
		},
		{
			CoreID: "fes.spectrum128", Label: "ZX Spectrum 128K", System: "spectrum", FamilyID: "spectrum",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 32 KiB 128K or +2 ROM (ROM 0, then ROM 1)"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "ZX Spectrum", Order: 60, Mark: "128K", Model: "128K/+2",
				Media: "Tape or snapshot", Hint: "Tape .tzx / .tap / .pzx / .csw; snapshot .z80 / .sna",
				Maker: "Sinclair", Year: "1985", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "128K"},
					{Label: "Saves", Value: "Tape saving is not available yet"},
				},
			},
		},
		{
			CoreID: "fes.spectrum-plus3", Label: "ZX Spectrum +3", System: "spectrum", FamilyID: "spectrum",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 64 KiB +2A or +3 ROM (ROMs 0 to 3)"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "ZX Spectrum", Order: 70, Mark: "+3", Model: "+2A/+3",
				Media: "Tape, snapshot or disk", Disk: "Disk .dsk", Cassette: "Tape or snapshot",
				Hint: "Disk .dsk; snapshot .z80 / .sna", Drive: "Drive A",
				Maker: "Sinclair", Year: "1987", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "128K"},
					{Label: "Sound", Value: "Beeper and AY"},
					{Label: "Joysticks", Value: "Pad 1 is Kempston, pad 2 is Sinclair"},
					{Label: "Drives", Value: "Cassette and one 3-inch drive. No drive B"},
					{Label: "Saves", Value: "Tape saving is not available yet"},
				},
			},
		},
		{
			CoreID: "fes.pentagon", Label: "Pentagon 128", System: "spectrum", FamilyID: "spectrum",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 48 KiB image: the 128K ROMs, then TR-DOS"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "ZX Spectrum", Order: 80, Mark: "128", Model: "Pentagon",
				Media: "Tape, snapshot or disk", Disk: "Disk .trd", Cassette: "Tape or snapshot",
				Hint: "Disk .trd; tape .tzx / .tap / .pzx / .csw", Drive: "Drive A",
				Maker: "Sinclair", Year: "1991", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "128K"},
					{Label: "Saves", Value: "Tape saving is not available yet"},
				},
			},
		},
		{
			CoreID: "fes.atari-st", Label: "Atari ST", System: "atari-st", FamilyID: "fes.atari-st",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 192 KiB TOS image"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Atari ST", Order: 90, Mark: "ST", Model: "520ST",
				Media: "Disk .st", Hint: "Drive A  ·  raw .st disk", Drive: "Drive A", Shelf: true,
				Maker: "Atari", Year: "1985", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "512K"},
					{Label: "Joysticks", Value: "Pad 1 is joystick 1, pad 2 is joystick 0"},
					{Label: "Drives", Value: "Drive A. No drive B or hard disk"},
					{Label: "Saves", Value: "A disk keeps its changes when you stop or swap it"},
				},
			},
		},
		{
			CoreID: "fes.c64", Label: "Commodore 64", System: "c64", FamilyID: "fes.c64",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV1,
			MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "one 36 KiB image: BASIC, KERNAL and character ROMs, then the 1541 drive ROM"},
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "Commodore 64", Order: 100, Mark: "C64", Model: "C64 PAL",
				Media: "Disk .d64", Hint: "Drive  ·  1541  ·  unit 0", Drive: "Drive 8",
				Maker: "Commodore", Year: "1982", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Memory", Value: "64K"},
					{Label: "Sound", Value: "SID 6581"},
					{Label: "Joysticks", Value: "Pad 1 is port 2, pad 2 is port 1"},
					{Label: "Drives", Value: "One 1541 disk drive. No tape or cartridge yet"},
				},
			},
		},
		{
			CoreID: "fes.pcxt-dos", Label: "PC/XT", System: "pcxt", FamilyID: "fes.pcxt-dos",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV2,
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "PC/XT", Order: 160, Mark: "XT", Model: "PC/XT",
				Media: "Disk .img", Hint: "Drive A  ·  360 KiB floppy image", Drive: "Drive A", Shelf: true,
				Maker: "PC compatible", Year: "1983", Room: "example.core",
				Facts: []corecatalog.FactV2{
					{Label: "Firmware", Value: "Built in: FES XT BIOS"},
					{Label: "Memory", Value: "640K"},
					{Label: "Picture", Value: "CGA"},
					{Label: "Sound", Value: "PC speaker"},
					{Label: "Drives", Value: "Drive A, 360K. No hard disk"},
					{Label: "Saves", Value: "A disk keeps its changes when you stop"},
				},
			},
		},
		{
			CoreID: "fes.pc386", Label: "PC 386", System: "pc386", FamilyID: "fes.pc386",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV2,
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "PC 386", Order: 170, Mark: "386", Model: "386",
				Media: "Hard disk .img", Hint: "Choose a machine setup and hard disk image",
				Maker: "PC compatible", Year: "1986",
			},
		},
		{
			CoreID: "fes.pcp5", Label: "PC P5", System: "pcp5", FamilyID: "fes.pcp5",
			CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingExperimental, ReleaseScope: corecatalog.ReleaseV2,
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "PC P5", Order: 175, Mark: "P5", Model: "P5",
				Media: "Hard disk .img / floppy .img", Hint: "Choose a hard disk or floppy image",
				Maker: "PC compatible", Year: "1993",
			},
		},
		{
			CoreID: "fes.ramtest", Label: "RAM Tester", System: "ramtest", FamilyID: "fes.ramtest",
			CoreClass: corecatalog.ClassUtility, Origin: corecatalog.OriginFESNative,
			Standing: corecatalog.StandingSupported, ReleaseScope: corecatalog.ReleaseHeldBack,
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: "RAM Tester", Order: 230, Mark: "RAM",
				Media: "No media required", Hint: "Memory testing utility.",
				Maker: "FES",
			},
		},
	}
	records := make([]corecatalog.CoreRecord, 0, len(defs))
	for _, core := range defs {
		records = append(records, corecatalog.CoreRecord{
			SourceID: "fes-native-builtin",
			Core:     core,
		})
	}
	return records
}

// AttachPresentationArtwork attaches startup-discovered cover artwork handles
// and image blobs for /api/v1/presentation/games/{id} and /artwork/{handle}.
func (b *ProgramBackend) AttachPresentationArtwork(covers map[string]string, assets map[string]ProgramArtworkAsset) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	defer b.viewMu.Unlock()
	if len(covers) > 0 {
		b.gameCovers = make(map[string]string, len(covers))
		for k, v := range covers {
			b.gameCovers[k] = v
		}
	} else {
		b.gameCovers = nil
	}
	if len(assets) > 0 {
		b.artwork = make(map[string]ProgramArtworkAsset, len(assets))
		for k, v := range assets {
			b.artwork[k] = v
		}
	} else {
		b.artwork = nil
	}
}

func (b *ProgramBackend) handlePresentationGame(r *http.Request) (*http.Response, error) {
	if r.URL.RawQuery != "" {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "presentation requests do not accept query parameters")
	}
	rawID := strings.TrimPrefix(r.URL.Path, "/api/v1/presentation/games/")
	id, err := url.PathUnescape(rawID)
	if err != nil || id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
	}
	b.viewMu.RLock()
	found := false
	for _, e := range b.entries {
		if e.ID == id {
			found = true
			break
		}
	}
	handle := b.gameCovers[id]
	b.viewMu.RUnlock()
	if !found {
		return programError(r, http.StatusNotFound, "GAME_NOT_FOUND", "game was not found")
	}
	if handle == "" {
		return programResponse(r, http.StatusOK, hostclient.Presentation{
			GameID: id,
			State:  "unconfigured",
		})
	}
	return programResponse(r, http.StatusOK, hostclient.Presentation{
		GameID: id,
		State:  "ready",
		Presentation: &hostclient.PresentationInfo{
			CoverArtworkID: handle,
		},
	})
}

func (b *ProgramBackend) handlePresentationArtwork(r *http.Request) (*http.Response, error) {
	if r.URL.RawQuery != "" {
		return programError(r, http.StatusNotFound, "ARTWORK_UNAVAILABLE", "artwork is unavailable")
	}
	handle := strings.TrimPrefix(r.URL.Path, "/api/v1/presentation/artwork/")
	if !validArtworkHandleRE.MatchString(handle) {
		return programError(r, http.StatusNotFound, "ARTWORK_UNAVAILABLE", "artwork is unavailable")
	}
	b.viewMu.RLock()
	asset, ok := b.artwork[handle]
	b.viewMu.RUnlock()
	if !ok || (asset.MIME != "image/png" && asset.MIME != "image/jpeg") || len(asset.Data) == 0 {
		return programError(r, http.StatusNotFound, "ARTWORK_UNAVAILABLE", "artwork is unavailable")
	}
	return &http.Response{
		Request:       r,
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": []string{asset.MIME}},
		ContentLength: int64(len(asset.Data)),
		Body:          io.NopCloser(bytes.NewReader(asset.Data)),
	}, nil
}
