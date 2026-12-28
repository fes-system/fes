package hostapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

type favoriteService interface {
	SetFavorite(context.Context, string, bool) error
	LibraryState(context.Context, string) (libraryuser.State, error)
	LibraryStates(context.Context, []string) (map[string]libraryuser.State, error)
}

type collectionService interface {
	Collections(context.Context) ([]libraryuser.Collection, error)
	UpsertCollection(context.Context, string, string) (libraryuser.Collection, error)
	DeleteCollection(context.Context, string) error
	SetCollectionMember(context.Context, string, string, bool) error
	GameCollectionIDs(context.Context, string) ([]string, error)
	CollectionIDsByGame(context.Context, []string) (map[string][]string, error)
}

type editionPreferenceService interface {
	SetEditionPreference(context.Context, string, string, string) (libraryuser.EditionPreference, error)
	EditionPreferences(context.Context) ([]libraryuser.EditionPreference, error)
}

type librarySettingsService interface {
	LibrarySettings() fogcast.LibraryConfig
	SetLibrarySettings(context.Context, fogcast.LibraryConfig) error
	PatchLibrarySettings(context.Context, fogcast.LibraryConfigPatch) error
}

type settingsWrite struct {
	PrepareTarget             *string                  `json:"prepare_target"`
	AttractIdleSeconds        *int                     `json:"attract_idle_seconds"`
	PreferredRegions          *[]string                `json:"preferred_regions"`
	VideoProfile              *string                  `json:"video_profile"`
	Libraries                 *[]settingsLibraryWrite  `json:"libraries"`
	AddLibrary                *settingsLibraryAddition `json:"add_library"`
	ExpectedLibrariesRevision *string                  `json:"expected_libraries_revision"`
	Targets                   *[]settingsTargetWrite   `json:"targets"`
	SelectedTarget            *string                  `json:"selected_target"`
	ScanInBackground          bool                     `json:"scan_in_background"`
}

type settingsLibraryAddition struct {
	System              protocol.System `json:"system"`
	Root                string          `json:"root"`
	OnlyIfSystemMissing bool            `json:"only_if_system_missing,omitempty"`
}

type settingsLibraryWrite struct {
	ID     string          `json:"id"`
	System protocol.System `json:"system"`
	Root   string          `json:"root"`
}

type settingsTargetWrite struct {
	TargetID     string  `json:"target_id"`
	Name         string  `json:"name"`
	PreviousName string  `json:"original_name"`
	Address      string  `json:"address"`
	Agent        *string `json:"agent"`
	Enabled      bool    `json:"enabled"`
}

func handleLibrarySettings(w http.ResponseWriter, r *http.Request, service Service) {
	if r.Method == http.MethodGet {
		if err := rejectBody(w, r); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "settings request body must be empty")
			return
		}
		writeJSON(w, http.StatusOK, publicLibrarySettings(defaultLibrarySettings(service)))
		return
	}
	writer, ok := service.(librarySettingsService)
	if !ok {
		writeError(w, http.StatusNotFound, "SETTINGS_UNAVAILABLE", "library settings are unavailable")
		return
	}
	empty, patch, err := decodeOptionalSettings(w, r)
	if err != nil {
		return
	}
	if !empty {
		if err := applyLibrarySettingsWrite(r, writer, patch); err != nil {
			var apiErr *protocol.APIError
			if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeBadRequest {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library settings request is invalid")
				return
			}
			if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeStaleRevision {
				writeError(w, http.StatusConflict, string(protocol.CodeStaleRevision), "library settings changed; reload and retry")
				return
			}
			if errors.Is(err, errInvalidLibrarySettings) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library settings request is invalid")
				return
			}
			writeSessionError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, publicLibrarySettings(writer.LibrarySettings()))
}

var errInvalidLibrarySettings = errors.New("library settings request is invalid")

func applyLibrarySettingsWrite(r *http.Request, writer librarySettingsService, patch settingsWrite) error {
	if patch.VideoProfile != nil && *patch.VideoProfile != "direct" && *patch.VideoProfile != "scanlines" {
		return errInvalidLibrarySettings
	}
	var next fogcast.LibraryConfig
	if patch.AttractIdleSeconds != nil {
		next.AttractIdleSeconds = *patch.AttractIdleSeconds
	}
	if patch.PreferredRegions != nil {
		next.PreferredRegions = append([]string(nil), (*patch.PreferredRegions)...)
	}
	if patch.Libraries != nil {
		next.Libraries = make([]catalog.Root, 0, len(*patch.Libraries))
		for _, entry := range *patch.Libraries {
			next.Libraries = append(next.Libraries, catalog.Root{ID: entry.ID, System: entry.System, Path: entry.Root})
		}
	}
	if patch.Targets != nil {
		next.Targets = make([]fogcast.TargetConfig, 0, len(*patch.Targets))
		for _, entry := range *patch.Targets {
			target := fogcast.TargetConfig{Name: entry.Name, PreviousName: entry.PreviousName, Address: entry.Address, Enabled: entry.Enabled, TargetID: entry.TargetID}
			if entry.Agent != nil {
				target.Agent = *entry.Agent
				target.AgentSet = true
			}
			next.Targets = append(next.Targets, target)
		}
	}
	if patch.SelectedTarget != nil {
		next.SelectedTarget = *patch.SelectedTarget
	}
	if r.Method == http.MethodPut && (patch.AttractIdleSeconds == nil || patch.PreferredRegions == nil) {
		return errInvalidLibrarySettings
	}
	var addLibrary *fogcast.LibraryAddition
	if patch.AddLibrary != nil {
		addLibrary = &fogcast.LibraryAddition{
			System:              patch.AddLibrary.System,
			Path:                patch.AddLibrary.Root,
			OnlyIfSystemMissing: patch.AddLibrary.OnlyIfSystemMissing,
		}
	}
	return writer.PatchLibrarySettings(r.Context(), fogcast.LibraryConfigPatch{
		PrepareTarget:             patch.PrepareTarget,
		AttractIdleSeconds:        patch.AttractIdleSeconds,
		PreferredRegions:          patch.PreferredRegions,
		VideoProfile:              patch.VideoProfile,
		Libraries:                 libraryRootsPointer(next.Libraries, patch.Libraries != nil),
		AddLibrary:                addLibrary,
		ExpectedLibrariesRevision: patch.ExpectedLibrariesRevision,
		Targets:                   targetConfigsPointer(next.Targets, patch.Targets != nil),
		SelectedTarget:            patch.SelectedTarget,
		ScanInBackground:          patch.ScanInBackground,
	})
}

func libraryRootsPointer(roots []catalog.Root, present bool) *[]catalog.Root {
	if !present {
		return nil
	}
	copy := append([]catalog.Root(nil), roots...)
	return &copy
}

func targetConfigsPointer(targets []fogcast.TargetConfig, present bool) *[]fogcast.TargetConfig {
	if !present {
		return nil
	}
	copy := append([]fogcast.TargetConfig(nil), targets...)
	return &copy
}

func defaultLibrarySettings(service Service) fogcast.LibraryConfig {
	if settings, ok := service.(librarySettingsService); ok {
		return settings.LibrarySettings()
	}
	if attractor, ok := service.(attractService); ok {
		return fogcast.LibraryConfig{
			AttractIdleSeconds: attractor.AttractIdleSeconds(),
			PreferredRegions:   append([]string(nil), catalog.DefaultPreferredRegions...),
		}
	}
	normalized, _ := fogcast.NormalizeLibraryConfig(fogcast.LibraryConfig{})
	return normalized
}

func publicLibrarySettings(settings fogcast.LibraryConfig) map[string]any {
	videoProfile := settings.VideoProfile
	if videoProfile == "" {
		videoProfile = "direct"
	}
	regions := settings.PreferredRegions
	if regions == nil {
		regions = []string{}
	}
	libraries := make([]map[string]any, 0, len(settings.Libraries))
	for _, root := range settings.Libraries {
		libraries = append(libraries, map[string]any{
			"id": root.ID, "system": root.System, "root": root.Path,
		})
	}
	targets := make([]map[string]any, 0, len(settings.Targets))
	for _, target := range settings.Targets {
		targets = append(targets, map[string]any{
			"name": target.Name, "address": target.Address, "enabled": target.Enabled, "target_id": target.TargetID,
			"agent_configured": strings.TrimSpace(target.Agent) != "",
		})
	}
	platforms := make([]map[string]any, 0)
	for _, row := range systems.Rows() {
		platforms = append(platforms, map[string]any{"id": row.PlatformID, "label": row.Label})
	}
	return map[string]any{
		"attract_idle_seconds": settings.AttractIdleSeconds,
		"preferred_regions":    regions,
		"video_profile":        videoProfile,
		"libraries":            libraries,
		"libraries_revision":   settings.LibrariesRevision,
		"targets":              targets,
		"selected_target":      settings.SelectedTarget,
		"systems":              platforms,
	}
}

func decodeOptionalSettings(w http.ResponseWriter, r *http.Request) (bool, settingsWrite, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false, settingsWrite{}, err
	}
	if strings.TrimSpace(string(body)) == "" {
		return true, settingsWrite{}, nil
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	var patch settingsWrite
	if err := decoder.Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain one valid JSON object")
		return false, settingsWrite{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must contain exactly one JSON object")
		return false, settingsWrite{}, errors.New("trailing JSON")
	}
	return false, patch, nil
}

func handleCollections(w http.ResponseWriter, r *http.Request, service Service) {
	collections, ok := service.(collectionService)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"collections": []collectionResult{}})
		return
	}
	listed, err := collections.Collections(r.Context())
	if err != nil {
		writeCollectionError(w, err)
		return
	}
	result := make([]collectionResult, 0, len(listed))
	for _, item := range listed {
		result = append(result, publicCollection(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": result})
}

func handleCollection(w http.ResponseWriter, r *http.Request, service Service, create bool) {
	id := r.PathValue("id")
	if err := libraryuser.ValidateCollectionID(id); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "collection ID is invalid")
		return
	}
	collections, ok := service.(collectionService)
	if !ok {
		writeError(w, http.StatusNotFound, "COLLECTION_NOT_FOUND", "collection was not found")
		return
	}
	if !create {
		if err := collections.DeleteCollection(r.Context(), id); err != nil {
			writeCollectionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	collection, err := collections.UpsertCollection(r.Context(), id, name)
	if err != nil {
		writeCollectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, publicCollection(collection))
}

func handleCollectionMember(w http.ResponseWriter, r *http.Request, service Service, member bool) {
	collectionID := r.PathValue("id")
	gameID := r.PathValue("gameId")
	if err := libraryuser.ValidateCollectionID(collectionID); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "collection ID is invalid")
		return
	}
	if gameID == "" || protocol.ValidateGameID(gameID) != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
		return
	}
	collections, ok := service.(collectionService)
	if !ok {
		writeError(w, http.StatusNotFound, "COLLECTION_NOT_FOUND", "collection was not found")
		return
	}
	if err := collections.SetCollectionMember(r.Context(), collectionID, gameID, member); err != nil {
		if errors.Is(err, libraryuser.ErrNotFound) {
			writeError(w, http.StatusNotFound, "COLLECTION_NOT_FOUND", "collection was not found")
			return
		}
		writeCollectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": gameID, "collection": collectionID, "member": member})
}

func publicCollection(collection libraryuser.Collection) collectionResult {
	return collectionResult{ID: collection.ID, Name: collection.Name, CreatedAt: collection.CreatedAt}
}

func writeCollectionError(w http.ResponseWriter, err error) {
	if errors.Is(err, libraryuser.ErrNotFound) {
		writeError(w, http.StatusNotFound, "COLLECTION_NOT_FOUND", "collection was not found")
		return
	}
	if errors.Is(err, libraryuser.ErrReservedID) || errors.Is(err, libraryuser.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "collection request is invalid")
		return
	}
	writeSessionError(w, err)
}

type editionPreferenceWrite struct {
	Query    string `json:"query"`
	Platform string `json:"platform"`
	GameID   string `json:"game_id"`
}

func handleEditionPreferences(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "edition preference request body must be empty")
		return
	}
	store, ok := service.(editionPreferenceService)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"preferences": []editionPreferenceResult{}})
		return
	}
	listed, err := store.EditionPreferences(r.Context())
	if err != nil {
		writeSessionError(w, err)
		return
	}
	result := make([]editionPreferenceResult, 0, len(listed))
	for _, item := range listed {
		result = append(result, publicEditionPreference(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": result})
}

func handleSetEditionPreference(w http.ResponseWriter, r *http.Request, service Service) {
	store, ok := service.(editionPreferenceService)
	if !ok {
		writeError(w, http.StatusNotFound, "EDITION_PREFERENCE_UNAVAILABLE", "edition preferences are unavailable")
		return
	}
	var body editionPreferenceWrite
	if err := decodeSingleJSON(w, r, &body); err != nil {
		return
	}
	pref, err := store.SetEditionPreference(r.Context(), body.Query, body.Platform, body.GameID)
	if err != nil {
		if errors.Is(err, libraryuser.ErrInvalid) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "edition preference request is invalid")
			return
		}
		writeSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, publicEditionPreference(pref))
}

func publicEditionPreference(pref libraryuser.EditionPreference) editionPreferenceResult {
	return editionPreferenceResult{
		Query:    pref.Query,
		Platform: pref.Platform,
		GameID:   pref.GameID,
		ChosenAt: pref.ChosenAt,
	}
}

func handleFavorite(w http.ResponseWriter, r *http.Request, service Service, favorite bool) {
	id := r.PathValue("id")
	if id == "" || protocol.ValidateGameID(id) != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
		return
	}
	users, ok := service.(favoriteService)
	if !ok {
		writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "game was not found")
		return
	}
	if err := users.SetFavorite(r.Context(), id, favorite); err != nil {
		writeSessionError(w, err)
		return
	}
	state, _ := users.LibraryState(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "favorite": state.Favorite})
}
