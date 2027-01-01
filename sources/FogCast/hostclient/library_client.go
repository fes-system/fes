package hostclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// ListGames fetches one catalog page. grouped=1 stays on. availability=ready
// stays the default unless GameListQuery.Availability is set.
func (c *Client) ListGames(ctx context.Context, query GameListQuery) ([]Game, string, error) {
	page, err := c.ListGamePage(ctx, query)
	if err != nil {
		return nil, "", err
	}
	return page.Games, page.NextCursor, nil
}

func encodeGameListQuery(query GameListQuery) url.Values {
	limit := query.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	values := url.Values{}
	values.Set("grouped", "1")
	availability := "ready"
	if value := strings.TrimSpace(query.Availability); value != "" {
		availability = value
	}
	values.Set("availability", availability)
	values.Set("limit", strconv.Itoa(limit))
	for _, platform := range query.Platforms {
		if platform = strings.TrimSpace(platform); platform != "" {
			values.Add("platform", platform)
		}
	}
	for _, coreID := range query.CoreIDs {
		if coreID = strings.TrimSpace(coreID); coreID != "" {
			values.Add("core_id", coreID)
		}
	}
	if len(query.CoreIDs) > 0 {
		for _, system := range query.CoreSystems {
			if system = strings.TrimSpace(system); system != "" {
				values.Add("core_system", system)
			}
		}
	}
	if query.CoreEntryKind != "" {
		values.Set("core_entry_kind", query.CoreEntryKind)
	}
	if sort := catalogSortParam(query.Sort); sort != "" {
		values.Set("sort", sort)
	}
	if q := strings.TrimSpace(query.Q); q != "" {
		values.Set("q", q)
	}
	if collection := strings.TrimSpace(query.Collection); collection != "" {
		values.Set("collection", collection)
	}
	if genre := strings.TrimSpace(query.Genre); genre != "" {
		values.Set("genre", genre)
	}
	if year := strings.TrimSpace(query.Year); year != "" {
		values.Set("year", year)
	}
	if region := strings.TrimSpace(query.Region); region != "" {
		values.Set("region", region)
	}
	if query.HidePrerelease {
		values.Set("hide_prerelease", "1")
	}
	if query.HideHacks {
		values.Set("hide_hacks", "1")
	}
	if strings.TrimSpace(query.Cursor) != "" {
		values.Set("cursor", query.Cursor)
	}
	return values
}

// ListGamePage fetches one catalog page, including an optional shelf notice.
func (c *Client) ListGamePage(ctx context.Context, query GameListQuery) (GamePage, error) {
	values := encodeGameListQuery(query)
	var page GamePage
	if err := c.getJSON(ctx, "/api/v1/games?"+values.Encode(), &page); err != nil {
		return GamePage{}, err
	}
	if query.CoreEntryKind != "" && page.CoreEntryKind != query.CoreEntryKind {
		return GamePage{}, fmt.Errorf("hostclient: host did not apply the core entry kind filter")
	}
	if page.Games == nil {
		page.Games = []Game{}
	}
	for i, game := range page.Games {
		page.Games[i] = preferLaunchable(game)
		page.Games[i].CoreEntryKind = query.CoreEntryKind
	}
	return page, nil
}

// ListGamesWindow fetches one random-access slice plus total count and A–Z letter buckets.
func (c *Client) ListGamesWindow(ctx context.Context, wq GameWindowQuery) (GameWindowPage, error) {
	values := encodeGameListQuery(wq.Query)
	switch {
	case wq.ByGame:
		values.Set("grouped", "game")
	case !wq.Grouped:
		values.Set("grouped", "0")
	}
	if wq.Offset > 0 {
		values.Set("offset", strconv.Itoa(wq.Offset))
	}
	if letter := strings.TrimSpace(wq.Letter); letter != "" {
		values.Set("letter", letter)
	}
	if wq.Around != "" {
		values.Set("around", wq.Around)
	}
	if wq.FavoritesOnly {
		values.Set("favorites_only", "1")
	}
	if wq.PlayedOnly {
		values.Set("played_only", "1")
	}
	if wq.HiddenOn != "" {
		values.Set("hidden_on", wq.HiddenOn)
	}
	if wq.ShowHidden {
		values.Set("show_hidden", "1")
	}
	var page GameWindowPage
	if err := c.getJSON(ctx, "/api/v1/games/window?"+values.Encode(), &page); err != nil {
		return GameWindowPage{}, err
	}
	if page.Games == nil {
		page.Games = []Game{}
	}
	for i, game := range page.Games {
		page.Games[i] = preferLaunchable(game)
	}
	if page.LetterOffsets == nil {
		page.LetterOffsets = map[string]int{}
	}
	return page, nil
}

// Game loads one catalog row from GET /api/v1/games/{id}.
func (c *Client) Game(ctx context.Context, id string) (Game, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Game{}, fmt.Errorf("hostclient: game id is required")
	}
	var game Game
	if err := c.getJSON(ctx, "/api/v1/games/"+url.PathEscape(id), &game); err != nil {
		return Game{}, err
	}
	return preferLaunchable(game), nil
}

// CoreLibrary loads the selected core entries and the installed package
// inventory. Both reads are required for a truthful selected-package status.
func (c *Client) CoreLibrary(ctx context.Context) (CoreLibrary, error) {
	var entries struct {
		Entries []CoreEntry `json:"entries"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/core-entries", &entries); err != nil {
		return CoreLibrary{}, err
	}
	var packages struct {
		Packages []corePackageWire `json:"packages"`
	}
	if err := c.getJSON(ctx, "/api/v1/core-packages", &packages); err != nil {
		return CoreLibrary{}, err
	}
	result := CoreLibrary{
		Entries:  entries.Entries,
		Packages: make([]CorePackage, 0, len(packages.Packages)),
	}
	if result.Entries == nil {
		result.Entries = []CoreEntry{}
	}
	for _, packageInfo := range packages.Packages {
		result.Packages = append(result.Packages, CorePackage{
			PackageID:     strings.TrimSpace(packageInfo.PackageID),
			CoreID:        strings.TrimSpace(packageInfo.Descriptor.Core.ID),
			Name:          strings.TrimSpace(packageInfo.Descriptor.Core.Name),
			Version:       strings.TrimSpace(packageInfo.Descriptor.Core.Version),
			Compatibility: strings.TrimSpace(packageInfo.Compatibility),
			Descriptor:    packageInfo.Descriptor,
		})
	}
	return result, nil
}

func catalogSortParam(sort string) string {
	switch strings.TrimSpace(sort) {
	case "title":
		return "title"
	case "recently_added":
		return "recently_added"
	case "platform", "system":
		return "platform"
	default:
		return ""
	}
}

// preferLaunchable keeps a grouped row launchable when the region-picked
// representative is offline or otherwise blocked but a sibling variant is not.
// Editions keeps those siblings for rooms; Variants stays empty on the row
// returned to existing callers.
func preferLaunchable(game Game) Game {
	editions := game.Variants
	if game.LaunchEligible() {
		game.Editions = editions
		game.Variants = nil
		return game
	}
	for _, variant := range editions {
		if !variant.LaunchEligible() {
			continue
		}
		chosen := variant
		chosen.Variants = nil
		chosen.Editions = editions
		if !chosen.Favorite {
			chosen.Favorite = game.Favorite
		}
		if len(chosen.Collections) == 0 {
			chosen.Collections = game.Collections
		}
		if chosen.VariantCount < game.VariantCount {
			chosen.VariantCount = game.VariantCount
		}
		return chosen
	}
	game.Editions = editions
	game.Variants = nil
	return game
}

// Collections loads GET /api/v1/library/collections.
func (c *Client) Collections(ctx context.Context) ([]Collection, error) {
	var page struct {
		Collections []Collection `json:"collections"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/collections", &page); err != nil {
		return nil, err
	}
	if page.Collections == nil {
		page.Collections = []Collection{}
	}
	return page.Collections, nil
}

// SetCollectionMember calls PUT or DELETE /api/v1/library/collections/{id}/{gameId}.
func (c *Client) SetCollectionMember(ctx context.Context, collectionID, gameID string, member bool) error {
	collectionID = strings.TrimSpace(collectionID)
	gameID = strings.TrimSpace(gameID)
	if collectionID == "" {
		return fmt.Errorf("collection id is empty")
	}
	if gameID == "" {
		return fmt.Errorf("game id is empty")
	}
	method := http.MethodPut
	if !member {
		method = http.MethodDelete
	}
	path := "/api/v1/library/collections/" + url.PathEscape(collectionID) + "/" + url.PathEscape(gameID)
	var result struct {
		ID         string `json:"id"`
		Collection string `json:"collection"`
		Member     bool   `json:"member"`
	}
	if err := c.mutateJSON(ctx, method, path, &result); err != nil {
		return err
	}
	if result.Member != member {
		return fmt.Errorf("host API member = %v, want %v", result.Member, member)
	}
	return nil
}

// UpsertCollection calls PUT /api/v1/library/collections/{id}?name=... with an empty body.
func (c *Client) UpsertCollection(ctx context.Context, id, name string) (Collection, error) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if id == "" {
		return Collection{}, fmt.Errorf("collection id is empty")
	}
	if name == "" {
		return Collection{}, fmt.Errorf("collection name is empty")
	}
	path := "/api/v1/library/collections/" + url.PathEscape(id) + "?name=" + url.QueryEscape(name)
	var result Collection
	if err := c.mutateJSON(ctx, http.MethodPut, path, &result); err != nil {
		return Collection{}, err
	}
	if strings.TrimSpace(result.ID) == "" {
		result.ID = id
	}
	if strings.TrimSpace(result.Name) == "" {
		result.Name = name
	}
	return result, nil
}

// DeleteCoreEntry removes a library entry while retaining its saved data.
func (c *Client) DeleteCoreEntry(ctx context.Context, gameID string) error {
	if protocol.ValidateGameID(gameID) != nil {
		return fmt.Errorf("game id is invalid")
	}
	var result struct {
		GameID string `json:"game_id"`
	}
	if err := c.mutateJSON(ctx, http.MethodDelete, "/api/v1/library/core-entries/"+url.PathEscape(gameID), &result); err != nil {
		return err
	}
	if result.GameID != gameID {
		return fmt.Errorf("host API returned a different game id")
	}
	return nil
}

// DeleteCollection calls DELETE /api/v1/library/collections/{id}.
func (c *Client) DeleteCollection(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("collection id is empty")
	}
	var result struct {
		ID string `json:"id"`
	}
	return c.mutateJSON(ctx, http.MethodDelete, "/api/v1/library/collections/"+url.PathEscape(id), &result)
}

// SetFavorite calls PUT or DELETE /api/v1/library/favorites/{id}.
func (c *Client) SetFavorite(ctx context.Context, gameID string, favorite bool) error {
	gameID = strings.TrimSpace(gameID)
	if gameID == "" {
		return fmt.Errorf("game id is empty")
	}
	method := http.MethodPut
	if !favorite {
		method = http.MethodDelete
	}
	path := "/api/v1/library/favorites/" + url.PathEscape(gameID)
	var result struct {
		ID       string `json:"id"`
		Favorite bool   `json:"favorite"`
	}
	if err := c.mutateJSON(ctx, method, path, &result); err != nil {
		return err
	}
	if result.Favorite != favorite {
		return fmt.Errorf("host API favorite = %v, want %v", result.Favorite, favorite)
	}
	return nil
}

// SetHidden hides a game on one core, or keeps it in that core's list
// (PUT /api/v1/library/hidden-games/{id}).
func (c *Client) SetHidden(ctx context.Context, gameID, coreID string, hidden bool) error {
	var result struct {
		Hidden bool `json:"hidden"`
	}
	return c.doJSON(ctx, http.MethodPut, "/api/v1/library/hidden-games/"+url.PathEscape(gameID),
		map[string]any{"core_id": coreID, "hidden": hidden}, &result)
}

// EditionPreferences loads GET /api/v1/library/edition-preferences.
func (c *Client) EditionPreferences(ctx context.Context) ([]EditionPreference, error) {
	var page struct {
		Preferences []EditionPreference `json:"preferences"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/edition-preferences", &page); err != nil {
		return nil, err
	}
	if page.Preferences == nil {
		page.Preferences = []EditionPreference{}
	}
	return page.Preferences, nil
}

// SetEditionPreference calls PUT /api/v1/library/edition-preferences.
func (c *Client) SetEditionPreference(ctx context.Context, query, platform, gameID string) (EditionPreference, error) {
	query = strings.TrimSpace(query)
	gameID = strings.TrimSpace(gameID)
	if query == "" {
		return EditionPreference{}, fmt.Errorf("edition query is empty")
	}
	if gameID == "" {
		return EditionPreference{}, fmt.Errorf("game id is empty")
	}
	var result EditionPreference
	payload := map[string]string{
		"query":    query,
		"platform": strings.TrimSpace(platform),
		"game_id":  gameID,
	}
	if err := c.doJSON(ctx, http.MethodPut, "/api/v1/library/edition-preferences", payload, &result); err != nil {
		return EditionPreference{}, err
	}
	if strings.TrimSpace(result.GameID) == "" {
		result.GameID = gameID
	}
	return result, nil
}

// Facets loads GET /api/v1/library/facets. Nil genre/year arrays become empty.
func (c *Client) Facets(ctx context.Context) (FacetValues, error) {
	var values FacetValues
	if err := c.getJSON(ctx, "/api/v1/library/facets", &values); err != nil {
		return FacetValues{Genres: []string{}, Years: []string{}}, err
	}
	return normalizeFacets(values), nil
}

func normalizeFacets(values FacetValues) FacetValues {
	if values.Genres == nil {
		values.Genres = []string{}
	}
	if values.Years == nil {
		values.Years = []string{}
	}
	return values
}

// Platforms loads GET /api/v1/platforms.
func (c *Client) Platforms(ctx context.Context) ([]Platform, error) {
	var page struct {
		Platforms []Platform `json:"platforms"`
	}
	if err := c.getJSON(ctx, "/api/v1/platforms", &page); err != nil {
		return nil, err
	}
	if page.Platforms == nil {
		page.Platforms = []Platform{}
	}
	return page.Platforms, nil
}

// FetchLibrary walks catalog pages until maxGames or the cursor ends.
func (c *Client) FetchLibrary(ctx context.Context, query GameListQuery, maxGames int) ([]Game, error) {
	if query.Limit <= 0 {
		query.Limit = defaultPageLimit
	}
	if maxGames <= 0 {
		maxGames = defaultMaxGames
	}
	var (
		all    []Game
		cursor string
	)
	for {
		if err := ctx.Err(); err != nil {
			return all, err
		}
		query.Cursor = cursor
		page, next, err := c.ListGames(ctx, query)
		if err != nil {
			return all, err
		}
		remain := maxGames - len(all)
		if remain <= 0 {
			break
		}
		if len(page) > remain {
			page = page[:remain]
		}
		all = append(all, page...)
		if next == "" || len(all) >= maxGames {
			break
		}
		cursor = next
	}
	return all, nil
}

// LibraryCache loads GET /api/v1/library/cache (ROM used/free from the target).
func (c *Client) LibraryCache(ctx context.Context) (LibraryCache, error) {
	var result LibraryCache
	err := c.getJSON(ctx, "/api/v1/library/cache", &result)
	return result, err
}

// GamePresentation loads presentation metadata, including cover artwork IDs.
func (c *Client) GamePresentation(ctx context.Context, gameID string) (Presentation, error) {
	var result Presentation
	path := "/api/v1/presentation/games/" + url.PathEscape(strings.TrimSpace(gameID))
	err := c.getJSON(ctx, path, &result)
	return result, err
}

// LibrarySettings loads GET /api/v1/library/settings.
func (c *Client) LibrarySettings(ctx context.Context) (LibrarySettings, error) {
	var result LibrarySettings
	if err := c.getJSON(ctx, "/api/v1/library/settings", &result); err != nil {
		return LibrarySettings{}, err
	}
	return normalizeLibrarySettings(result), nil
}

// PatchLibrarySettings sends PATCH /api/v1/library/settings with only set fields.
func (c *Client) PatchLibrarySettings(ctx context.Context, patch LibrarySettingsPatch) (LibrarySettings, error) {
	payload, err := patch.payload()
	if err != nil {
		return LibrarySettings{}, err
	}
	var result LibrarySettings
	if err := c.doJSON(ctx, http.MethodPatch, "/api/v1/library/settings", payload, &result); err != nil {
		return LibrarySettings{}, err
	}
	return normalizeLibrarySettings(result), nil
}

func normalizeLibrarySettings(result LibrarySettings) LibrarySettings {
	if result.VideoProfile == "" {
		result.VideoProfile = "direct"
	}
	if result.PreferredRegions == nil {
		result.PreferredRegions = []string{}
	}
	if result.Targets == nil {
		result.Targets = []LibraryTarget{}
	}
	if result.Libraries == nil {
		result.Libraries = []LibraryRoot{}
	}
	if result.Systems == nil {
		result.Systems = []LibrarySystem{}
	}
	if result.AttractIdleSeconds <= 0 {
		result.AttractIdleSeconds = defaultAttractIdleSeconds
	}
	return result
}

// DeleteScannedGame deletes a scanned game's file from a kit host's library
// folder, with its favourites, collections and play state.
func (c *Client) DeleteScannedGame(ctx context.Context, gameID string) error {
	if protocol.ValidateGameID(gameID) != nil {
		return fmt.Errorf("game id is invalid")
	}
	var result struct {
		GameID string `json:"game_id"`
	}
	if err := c.libraryOperation().mutateJSON(ctx, http.MethodDelete, "/api/v1/games/"+url.PathEscape(gameID), &result); err != nil {
		return err
	}
	if result.GameID != gameID {
		return fmt.Errorf("host API returned a different game id")
	}
	return nil
}

// GameReleases lists one game's releases across systems from
// GET /api/v1/library/releases, for a GameKey a ByGame window returned.
func (c *Client) GameReleases(ctx context.Context, gameKey string) ([]Game, error) {
	gameKey = strings.TrimSpace(gameKey)
	if gameKey == "" {
		return nil, fmt.Errorf("game key is required")
	}
	var body struct {
		Releases []Game `json:"releases"`
	}
	values := url.Values{}
	values.Set("game_key", gameKey)
	if err := c.getJSON(ctx, "/api/v1/library/releases?"+values.Encode(), &body); err != nil {
		return nil, err
	}
	if body.Releases == nil {
		body.Releases = []Game{}
	}
	return body.Releases, nil
}
