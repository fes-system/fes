package rooms

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// GameWindowQuery requests a bounded slice plus A–Z jump buckets for large libraries.
type GameWindowQuery struct {
	Query  hostclient.GameListQuery
	Offset int
	Limit  int
	Letter string
	// Around asks for the page that holds this game ID, when it is listed.
	Around        string
	FavoritesOnly bool
	PlayedOnly    bool
	// ByGame returns one row per game across systems, each with GameKey.
	ByGame bool
	// Editions lists each edition of a title as its own row instead of one
	// row per title with its editions in the title's detail.
	Editions bool
	// HiddenOn is a core ID: the games that don't work on it are left out,
	// or with ShowHidden listed with the reason.
	HiddenOn   string
	ShowHidden bool
}

// GameWindowPage is the host response returned by WindowedServices.QueryWindow.
type GameWindowPage struct {
	Games         []hostclient.Game
	Total         int
	Offset        int
	LetterOffsets map[string]int
	// ArcadeSets are the MAME zips FES knows for the arcade cores asked for.
	ArcadeSets []hostclient.ArcadeSet
	// Hidden counts the games that don't work on HiddenOn's core; nil when
	// the host can't hide games.
	Hidden *int
}

// HiddenServices hides a game on one core, or keeps it in that core's list.
type HiddenServices interface {
	SetHidden(ctx context.Context, gameID, coreID string, hidden bool) error
}

// FavoriteServices marks or clears a game as a favourite.
type FavoriteServices interface {
	SetFavorite(ctx context.Context, gameID string, favorite bool) error
}

// ReleaseServices lists one game's releases across systems for a GameKey a
// ByGame window returned.
type ReleaseServices interface {
	GameReleases(ctx context.Context, gameKey string) ([]hostclient.Game, error)
}

// WindowedServices may be implemented by a Services backend that supports fast
// server/SQLite-backed random-access paging and A–Z letter bucket counts.
type WindowedServices interface {
	QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error)
}

var (
	errNoServices     = errors.New("library is not available in this launcher")
	errNoGameGrouping = errors.New("this launcher cannot group games across systems")
)

func (r *Instance) installLibrary() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"query":       r.libraryQuery,
		"window":      r.libraryWindow,
		"platforms":   r.libraryPlatforms,
		"collections": r.libraryCollections,
		"game":        r.libraryGame,
		"releases":    r.libraryReleases,
		// set_favorite(game_id, on, cb(ok, err)) marks or clears a favourite.
		"set_favorite": r.librarySetFavorite,
		// set_hidden(game_id, core_id, on, cb(ok, err)) hides a game on one
		// core, or keeps it in that core's list.
		"set_hidden": r.librarySetHidden,
		// games_folders(systems) opens Settings › Games folders on those
		// systems and comes back to the room when it closes.
		"games_folders": func(L *lua.LState) int {
			action := Action{Kind: ActionGamesFolders}
			L.CheckTable(1).ForEach(func(_, value lua.LValue) {
				if id, ok := value.(lua.LString); ok && string(id) != "" {
					action.Systems = append(action.Systems, string(id))
				}
			})
			r.actions = append(r.actions, action)
			return 0
		},
	})
	r.installFolderLibraryAPI(t)
	r.installGamesPlacesAPI(t)
	return t
}

func optString(t *lua.LTable, key string) string {
	if t == nil {
		return ""
	}
	if v, ok := t.RawGetString(key).(lua.LString); ok {
		return strings.TrimSpace(string(v))
	}
	return ""
}

func optBool(t *lua.LTable, key string) bool {
	if t == nil {
		return false
	}
	v, ok := t.RawGetString(key).(lua.LBool)
	return ok && bool(v)
}

func optInt(t *lua.LTable, key string, def int) int {
	if t == nil {
		return def
	}
	if v, ok := t.RawGetString(key).(lua.LNumber); ok && v > 0 {
		return int(v)
	}
	return def
}

func optInt64(t *lua.LTable, key string) int64 {
	if t == nil {
		return 0
	}
	if v, ok := t.RawGetString(key).(lua.LNumber); ok {
		return int64(v)
	}
	return 0
}

// optPlatforms reads the platforms list, or the one platform.
func optPlatforms(opts *lua.LTable) []string {
	if platforms := optStrings(opts, "platforms"); len(platforms) > 0 {
		return platforms
	}
	if platform := optString(opts, "platform"); platform != "" {
		return []string{platform}
	}
	return nil
}

// library.query({platform or platforms, core_ids, core_systems, core_entry_kind, collection, q, sort, genre,
// year, region, hide_prerelease, hide_hacks, limit, home_family},
// function(games, err, transient, more) end) returns a cancellation function.
func (r *Instance) libraryQuery(L *lua.LState) int {
	opts := L.OptTable(1, nil)
	cb := L.CheckFunction(2)
	q := hostclient.GameListQuery{
		Platforms:      optPlatforms(opts),
		CoreIDs:        optStrings(opts, "core_ids"),
		CoreSystems:    optStrings(opts, "core_systems"),
		Collection:     optString(opts, "collection"),
		Q:              optString(opts, "q"),
		Sort:           optString(opts, "sort"),
		Genre:          optString(opts, "genre"),
		Year:           optString(opts, "year"),
		Region:         optString(opts, "region"),
		HidePrerelease: optBool(opts, "hide_prerelease"),
		HideHacks:      optBool(opts, "hide_hacks"),
		HomeFamily:     optBool(opts, "home_family"),
		CoreEntryKind:  optString(opts, "core_entry_kind"),
	}
	max := optInt(opts, "limit", 200)
	if max > r.budget.MaxQueryGames {
		max = r.budget.MaxQueryGames
	}
	if r.opts.Services == nil {
		r.deliver(asyncResult{cb: cb, err: errNoServices, libraryQuery: true})
		L.Push(L.NewFunction(func(*lua.LState) int { return 0 }))
		return 1
	}
	ctx, cancel := context.WithCancel(r.ctx)
	countOnly := q.HomeFamily && optBool(opts, "count_only")
	queryEpoch := r.gameEpoch
	cancelled := new(atomic.Bool)
	L.Push(L.NewFunction(func(*lua.LState) int { cancelled.Store(true); cancel(); return 0 }))
	go func() {
		defer cancel()
		games, more, err := r.opts.Services.QueryGames(ctx, q, max)
		// Family tiles only need the number of titles, each edition counted.
		// Leave the rows on this worker, out of Lua and the cache.
		var titleCount *int
		if countOnly {
			count := 0
			for i := range games {
				if games[i].CoreEntryKind == "title" && slices.Contains(q.CoreIDs, games[i].CoreID) {
					count++
					if editions := games[i].VariantCount; editions > 1 {
						count += editions - 1
					}
				}
			}
			titleCount, games = &count, nil
		} else if games == nil && err == nil {
			games = []hostclient.Game{}
		}
		r.deliver(asyncResult{cb: cb, games: games, titleCount: titleCount, err: err, libraryQuery: true, homeFamily: q.HomeFamily,
			cancelled: cancelled, queryEpoch: queryEpoch, transient: transientLibraryError(err), more: more})
	}()
	return 1
}

// library.window({platform or platforms, core_ids, core_systems, core_entry_kind, q, sort, genre, year, region,
// hide_prerelease, hide_hacks, offset, limit, letter, around, favorites_only, played_only,
// by_game, editions, hidden_on, show_hidden},
// function(page, err, transient) end) returns a cancellation function.
func (r *Instance) libraryWindow(L *lua.LState) int {
	opts := L.OptTable(1, nil)
	cb := L.CheckFunction(2)
	limit := optInt(opts, "limit", 24)
	if limit > 60 {
		limit = 60
	}
	offset := int(optInt64(opts, "offset"))
	if offset < 0 {
		offset = 0
	}
	wq := GameWindowQuery{
		Query: hostclient.GameListQuery{
			Platforms:      optPlatforms(opts),
			CoreIDs:        optStrings(opts, "core_ids"),
			CoreSystems:    optStrings(opts, "core_systems"),
			Collection:     optString(opts, "collection"),
			Q:              optString(opts, "q"),
			Sort:           optString(opts, "sort"),
			Genre:          optString(opts, "genre"),
			Year:           optString(opts, "year"),
			Region:         optString(opts, "region"),
			HidePrerelease: optBool(opts, "hide_prerelease"),
			HideHacks:      optBool(opts, "hide_hacks"),
			CoreEntryKind:  optString(opts, "core_entry_kind"),
			Limit:          limit,
		},
		Offset:        offset,
		Limit:         limit,
		Letter:        optString(opts, "letter"),
		Around:        optString(opts, "around"),
		FavoritesOnly: optBool(opts, "favorites_only"),
		PlayedOnly:    optBool(opts, "played_only"),
		ByGame:        optBool(opts, "by_game"),
		Editions:      optBool(opts, "editions"),
		HiddenOn:      optString(opts, "hidden_on"),
		ShowHidden:    optBool(opts, "show_hidden"),
	}
	if r.opts.Services == nil {
		r.deliver(asyncResult{api: "library.window", cb: cb, err: errNoServices})
		L.Push(L.NewFunction(func(*lua.LState) int { return 0 }))
		return 1
	}
	ctx, cancel := context.WithCancel(r.ctx)
	queryEpoch := r.gameEpoch
	cancelled := new(atomic.Bool)
	L.Push(L.NewFunction(func(*lua.LState) int { cancelled.Store(true); cancel(); return 0 }))
	go func() {
		defer cancel()
		var (
			page GameWindowPage
			err  error
		)
		if ws, ok := r.opts.Services.(WindowedServices); ok {
			page, err = ws.QueryWindow(ctx, wq)
		} else if wq.ByGame {
			err = errNoGameGrouping
		} else {
			page, err = fallbackQueryWindow(ctx, r.opts.Services, wq, r.budget.MaxQueryGames)
		}
		if page.Games == nil && err == nil {
			page.Games = []hostclient.Game{}
		}
		if page.LetterOffsets == nil && err == nil {
			page.LetterOffsets = map[string]int{}
		}
		r.deliver(asyncResult{
			api:        "library.window",
			cb:         cb,
			windowPage: &page,
			err:        err,
			cancelled:  cancelled,
			queryEpoch: queryEpoch,
			transient:  transientLibraryError(err),
		})
	}()
	return 1
}

func fallbackQueryWindow(ctx context.Context, svc Services, wq GameWindowQuery, maxFetch int) (GameWindowPage, error) {
	if maxFetch <= 0 {
		maxFetch = 2000
	}
	query := wq.Query
	query.Limit = 0
	games, _, err := svc.QueryGames(ctx, query, maxFetch)
	if err != nil {
		return GameWindowPage{}, err
	}
	if wq.Editions {
		games = editionRows(games)
	}
	needle := strings.ToLower(strings.TrimSpace(wq.Query.Q))
	filtered := make([]hostclient.Game, 0, len(games))
	for _, g := range games {
		if wq.FavoritesOnly && !g.Favorite {
			continue
		}
		if wq.PlayedOnly && !GameHistory(g).Played {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(g.Title), needle) {
			continue
		}
		if wq.Query.Region != "" && !strings.EqualFold(strings.TrimSpace(g.Region), wq.Query.Region) {
			continue
		}
		if wq.Query.Genre != "" && !strings.EqualFold(strings.TrimSpace(g.Genre), wq.Query.Genre) {
			continue
		}
		if wq.Query.Year != "" && strings.TrimSpace(g.Year) != wq.Query.Year {
			continue
		}
		filtered = append(filtered, g)
	}
	slices.SortStableFunc(filtered, func(a, b hostclient.Game) int {
		if c := strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	letterOffsets := make(map[string]int, 27)
	for idx, g := range filtered {
		bucket := letterBucket(g.Title)
		if _, exists := letterOffsets[bucket]; !exists {
			letterOffsets[bucket] = idx
		}
	}
	offset := wq.Offset
	if offset < 0 {
		offset = 0
	}
	if letter := strings.TrimSpace(wq.Letter); letter != "" {
		if idx, ok := letterOffsets[letterBucket(letter)]; ok {
			offset = idx
		} else {
			offset = 0
		}
	}
	if wq.Around != "" && wq.Limit > 0 {
		if i := slices.IndexFunc(filtered, func(g hostclient.Game) bool { return g.ID == wq.Around }); i >= 0 {
			offset = i / wq.Limit * wq.Limit
		}
	}
	total := len(filtered)
	if offset >= total {
		return GameWindowPage{
			Games:         []hostclient.Game{},
			Total:         total,
			Offset:        offset,
			LetterOffsets: letterOffsets,
		}, nil
	}
	end := offset + wq.Limit
	if end > total {
		end = total
	}
	return GameWindowPage{
		Games:         filtered[offset:end],
		Total:         total,
		Offset:        offset,
		LetterOffsets: letterOffsets,
	}, nil
}

// editionRows lists each edition a grouped row carries as a row of its own,
// after the row, once each.
func editionRows(games []hostclient.Game) []hostclient.Game {
	out := make([]hostclient.Game, 0, len(games))
	seen := make(map[string]bool, len(games))
	for _, g := range games {
		variants := g.Variants
		g.Variants = nil
		for _, row := range append([]hostclient.Game{g}, variants...) {
			if row.ID == "" || seen[row.ID] {
				continue
			}
			seen[row.ID] = true
			if row.CoreEntryKind == "" {
				row.CoreEntryKind = g.CoreEntryKind
			}
			out = append(out, row)
		}
	}
	return out
}

func letterBucket(title string) string {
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

func (r *Instance) windowPageTable(page GameWindowPage) *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("games", r.gamesTable(page.Games))
	t.RawSetString("total", lua.LNumber(page.Total))
	t.RawSetString("offset", lua.LNumber(page.Offset))
	letters := L.NewTable()
	for k, v := range page.LetterOffsets {
		letters.RawSetString(k, lua.LNumber(v))
	}
	t.RawSetString("letter_offsets", letters)
	if page.Hidden != nil {
		t.RawSetString("hidden", lua.LNumber(*page.Hidden))
	}
	if len(page.ArcadeSets) != 0 {
		sets := L.NewTable()
		for _, set := range page.ArcadeSets {
			row := L.NewTable()
			row.RawSetString("title", lua.LString(set.Title))
			row.RawSetString("file", lua.LString(set.File))
			sets.Append(row)
		}
		t.RawSetString("arcade_sets", sets)
	}
	return t
}

// Retry transport failures and temporary server responses, not invalid
// requests, authentication failures, decode errors or canceled requests.
func transientLibraryError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var status *hostclient.HTTPStatusError
	if errors.As(err, &status) {
		return retryableLibraryStatus(status.StatusCode)
	}
	var api *protocol.APIError
	if errors.As(err, &api) && api.StatusCode != 0 {
		return retryableLibraryStatus(api.StatusCode)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return !dns.IsNotFound && (dns.IsTimeout || dns.IsTemporary)
	}
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

func retryableLibraryStatus(status int) bool {
	return status == 408 || status == 429 || status == 502 || status == 503 || status == 504
}

func optStrings(t *lua.LTable, key string) []string {
	if t == nil {
		return nil
	}
	values, ok := t.RawGetString(key).(*lua.LTable)
	if !ok {
		return nil
	}
	out := make([]string, 0, values.Len())
	for i := 1; i <= values.Len(); i++ {
		if value, ok := values.RawGetInt(i).(lua.LString); ok {
			if text := strings.TrimSpace(string(value)); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

func (r *Instance) libraryPlatforms(L *lua.LState) int {
	cb := L.CheckFunction(1)
	if r.opts.Services == nil {
		r.deliver(asyncResult{api: "library.platforms", cb: cb, err: errNoServices})
		return 0
	}
	go func() {
		platforms, err := r.opts.Services.Platforms(r.ctx)
		if platforms == nil && err == nil {
			platforms = []hostclient.Platform{}
		}
		r.deliver(asyncResult{api: "library.platforms", cb: cb, platforms: platforms, err: err})
	}()
	return 0
}

func (r *Instance) libraryCollections(L *lua.LState) int {
	cb := L.CheckFunction(1)
	if r.opts.Services == nil {
		r.deliver(asyncResult{api: "library.collections", cb: cb, err: errNoServices})
		return 0
	}
	go func() {
		collections, err := r.opts.Services.Collections(r.ctx)
		if collections == nil && err == nil {
			collections = []hostclient.Collection{}
		}
		r.deliver(asyncResult{api: "library.collections", cb: cb, collections: collections, err: err})
	}()
	return 0
}

func (r *Instance) libraryGame(L *lua.LState) int {
	id := strings.TrimSpace(L.CheckString(1))
	cb := L.CheckFunction(2)
	if id == "" {
		L.ArgError(1, "game id required")
	}
	// {fresh = true} asks the host also for a game the room has read already.
	fresh := false
	if opts, ok := L.Get(3).(*lua.LTable); ok {
		fresh = lua.LVAsBool(opts.RawGetString("fresh"))
	}
	// A list row caches the representative. When variant_count says grouped
	// editions exist and this cache has none, load the detail row.
	if g, ok := r.games[id]; ok && !fresh && (g.VariantCount <= 1 || len(g.Variants) > 0 || len(g.Editions) > 0) {
		r.deliver(asyncResult{api: "library.game", cb: cb, game: &g})
		return 0
	}
	if r.opts.Services == nil {
		r.deliver(asyncResult{api: "library.game", cb: cb, err: errNoServices})
		return 0
	}
	go func() {
		g, err := r.opts.Services.Game(r.ctx, id)
		if err != nil {
			r.deliver(asyncResult{api: "library.game", cb: cb, err: err})
			return
		}
		r.deliver(asyncResult{api: "library.game", cb: cb, game: &g})
	}()
	return 0
}

// libraryReleases answers library.releases(game_key, fn(releases, err)):
// one game's releases across systems, each an ordinary game row.
func (r *Instance) libraryReleases(L *lua.LState) int {
	key := strings.TrimSpace(L.CheckString(1))
	cb := L.CheckFunction(2)
	if key == "" {
		L.ArgError(1, "game key required")
	}
	lister, ok := r.opts.Services.(ReleaseServices)
	if !ok {
		r.deliver(asyncResult{api: "library.releases", cb: cb, err: errNoGameGrouping})
		return 0
	}
	go func() {
		games, err := lister.GameReleases(r.ctx, key)
		if games == nil && err == nil {
			games = []hostclient.Game{}
		}
		res := asyncResult{api: "library.releases", cb: cb, games: games, err: err, transient: transientLibraryError(err)}
		if label := r.opts.ReleaseLabel; label != nil && err == nil {
			res.releaseLabels = make([]string, len(games))
			for i, g := range games {
				res.releaseLabels[i] = label(r.ctx, g)
			}
		}
		r.deliver(res)
	}()
	return 0
}

func (r *Instance) librarySetFavorite(L *lua.LState) int {
	id := strings.TrimSpace(L.CheckString(1))
	on := L.ToBool(2)
	cb := L.OptFunction(3, nil)
	if id == "" {
		L.ArgError(1, "game id required")
	}
	setter, ok := r.opts.Services.(FavoriteServices)
	if !ok {
		r.deliver(asyncResult{api: "library.set_favorite", cb: cb, err: errNoServices})
		return 0
	}
	go func() {
		err := setter.SetFavorite(r.ctx, id, on)
		r.deliver(asyncResult{api: "library.set_favorite", cb: cb, catalogAck: err == nil, err: err})
	}()
	return 0
}

func (r *Instance) librarySetHidden(L *lua.LState) int {
	id, core := strings.TrimSpace(L.CheckString(1)), strings.TrimSpace(L.CheckString(2))
	on := L.ToBool(3)
	cb := L.OptFunction(4, nil)
	if id == "" || core == "" {
		L.ArgError(1, "game id and core id required")
	}
	setter, ok := r.opts.Services.(HiddenServices)
	if !ok {
		r.deliver(asyncResult{api: "library.set_hidden", cb: cb, err: errNoServices})
		return 0
	}
	go func() {
		err := setter.SetHidden(r.ctx, id, core, on)
		r.deliver(asyncResult{api: "library.set_hidden", cb: cb, catalogAck: err == nil, err: err})
	}()
	return 0
}

func (r *Instance) gamesTable(games []hostclient.Game) *lua.LTable {
	return r.labeledGamesTable(games, nil)
}

func (r *Instance) labeledGamesTable(games []hostclient.Game, labels []string) *lua.LTable {
	t := r.L.NewTable()
	for i, g := range games {
		r.cacheGame(g.ID, g)
		row := r.gameTable(g)
		if i < len(labels) && labels[i] != "" {
			row.RawSetString("setup_label", lua.LString(labels[i]))
		}
		t.Append(row)
	}
	return t
}

func (r *Instance) gameTable(g hostclient.Game) *lua.LTable {
	return r.gameRow(g, true)
}

func (r *Instance) gameRow(g hostclient.Game, withVariants bool) *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("id", lua.LString(g.ID))
	if g.Kind != "" {
		t.RawSetString("source_kind", lua.LString(g.Kind))
	}
	t.RawSetString("core_entry_kind", lua.LString(g.CoreEntryKind))
	t.RawSetString("title", lua.LString(g.Title))
	t.RawSetString("system", lua.LString(g.System))
	if g.GameKey != "" {
		t.RawSetString("game_key", lua.LString(g.GameKey))
	}
	if coreID := strings.TrimSpace(g.CoreID); coreID != "" {
		t.RawSetString("core_id", lua.LString(coreID))
	}
	if packageID := strings.TrimSpace(g.PackageID); packageID != "" {
		t.RawSetString("package_id", lua.LString(packageID))
	}
	if len(g.Media) > 0 {
		media := L.NewTable()
		for _, slot := range g.Media {
			entry := L.NewTable()
			entry.RawSetString("unit", lua.LNumber(slot.Unit))
			entry.RawSetString("role", lua.LString(strings.TrimSpace(slot.Role)))
			entry.RawSetString("media_id", lua.LString(strings.TrimSpace(slot.MediaID)))
			if slot.Name != "" {
				entry.RawSetString("name", lua.LString(slot.Name))
			}
			if len(slot.More) > 0 {
				more := L.NewTable()
				for _, m := range slot.More {
					item := L.NewTable()
					item.RawSetString("media_id", lua.LString(m.MediaID))
					item.RawSetString("media_name", lua.LString(m.MediaName))
					more.Append(item)
				}
				entry.RawSetString("more", more)
			}
			media.Append(entry)
		}
		t.RawSetString("media", media)
	}
	t.RawSetString("genre", lua.LString(g.Genre))
	t.RawSetString("year", lua.LString(g.Year))
	t.RawSetString("region", lua.LString(g.Region))
	t.RawSetString("state", lua.LString(g.State))
	t.RawSetString("root_online", lua.LBool(g.RootOnline))
	t.RawSetString("series", lua.LString(g.Series))
	if g.VariantCount > 0 {
		t.RawSetString("variant_count", lua.LNumber(g.VariantCount))
	}
	t.RawSetString("launchable", lua.LBool(g.LaunchEligible()))
	// Keep the catalog platform gate separately: launchable is the final
	// eligibility scripts consume, but a republished row may need its exact
	// missing-content reason after the cached Game is no longer available.
	t.RawSetString("catalog_launchable", lua.LBool(g.Launchable))
	// arcade_core is the core an arcade game's MRA names, "" when unknown.
	t.RawSetString("arcade_core", lua.LString(g.ArcadeCore))
	// kit_cartridge marks a scanned cartridge the kit can play by preparing
	// it for its system's installed core at Play (only on a kit).
	t.RawSetString("kit_cartridge", lua.LBool(r.opts.Local != nil && g.KitHostCartridgeEligible()))
	t.RawSetString("firmware_required", lua.LBool(g.FirmwareRequired))
	t.RawSetString("firmware_ready", lua.LBool(g.FirmwareReady))
	t.RawSetString("rom_required", lua.LBool(g.ROMRequired))
	t.RawSetString("rom_ready", lua.LBool(g.ROMReady))
	t.RawSetString("package_unavailable", lua.LBool(g.PackageUnavailable))
	t.RawSetString("video_required", lua.LBool(g.VideoRequired))
	t.RawSetString("video_ready", lua.LBool(g.VideoReady))
	t.RawSetString("rom_id", lua.LString(g.ROMID))
	t.RawSetString("rom_media_id", lua.LString(g.ROMMediaID))
	t.RawSetString("rom_role", lua.LString(g.ROMRole))
	t.RawSetString("rom_source_size", lua.LNumber(g.ROMSourceSize))
	if exec := strings.TrimSpace(g.Execution); exec != "" {
		t.RawSetString("execution", lua.LString(exec))
	}
	t.RawSetString("favorite", lua.LBool(g.Favorite))
	// favorite_copy is how it stands with the copy of a network share's
	// favourite on the card, "" when there is none. Only a fresh
	// library.game row has it.
	t.RawSetString("favorite_copy", lua.LString(g.FavoriteCopy))
	t.RawSetString("favorite_copy_percent", lua.LNumber(g.FavoriteCopyPercent))
	// hidden_why says why the game doesn't work on a window's hidden_on core,
	// "" for one that may.
	t.RawSetString("hidden_why", lua.LString(g.HiddenWhy))
	t.RawSetString("play_count", lua.LNumber(g.PlayCount))
	t.RawSetString("last_played_at", lua.LNumber(g.LastPlayedAt))
	h := GameHistory(g)
	t.RawSetString("played", lua.LBool(h.Played))
	t.RawSetString("completed", lua.LBool(h.Completed))
	if block := g.LaunchBlock(); block != "" {
		t.RawSetString("launch_block", lua.LString(string(block)))
	}
	if g.ReadyHere != nil {
		t.RawSetString("ready_here", lua.LBool(*g.ReadyHere))
		t.RawSetString("ready_block", lua.LString(g.ReadyBlock))
		t.RawSetString("next_action", lua.LString(g.NextAction))
	}
	if placement := strings.TrimSpace(g.Placement); placement != "" {
		t.RawSetString("placement", lua.LString(placement))
	}
	cols := L.NewTable()
	for _, c := range g.Collections {
		cols.Append(lua.LString(c))
	}
	t.RawSetString("collections", cols)
	if expansionID := strings.TrimSpace(g.ExpansionID); expansionID != "" {
		t.RawSetString("expansion_id", lua.LString(expansionID))
		t.RawSetString("expansion_ready", lua.LBool(g.ExpansionReady))
	}
	if len(g.SlotExpansions) > 0 {
		slots := L.NewTable()
		for _, slot := range g.SlotExpansions {
			row := L.NewTable()
			row.RawSetString("slot", lua.LNumber(slot.Slot))
			row.RawSetString("expansion_id", lua.LString(slot.ExpansionID))
			row.RawSetString("ready", lua.LBool(slot.Ready))
			slots.Append(row)
		}
		t.RawSetString("slot_expansions", slots)
	}
	if withVariants {
		variants := g.Variants
		if len(variants) == 0 {
			variants = g.Editions
		}
		if len(variants) > 0 {
			listed := L.NewTable()
			for _, variant := range variants {
				variant.Variants = nil
				variant.Editions = nil
				listed.Append(r.gameRow(variant, false))
			}
			t.RawSetString("variants", listed)
		}
	}
	return t
}

func (r *Instance) platformsTable(platforms []hostclient.Platform) *lua.LTable {
	L := r.L
	t := L.NewTable()
	for _, p := range platforms {
		row := L.NewTable()
		row.RawSetString("id", lua.LString(p.ID))
		row.RawSetString("label", lua.LString(p.Label))
		row.RawSetString("game_count", lua.LNumber(p.GameCount))
		row.RawSetString("online", lua.LBool(p.Online))
		row.RawSetString("launchable", lua.LBool(p.Launchable))
		tags := L.NewTable()
		for _, tag := range p.Tags {
			tags.Append(lua.LString(tag))
		}
		row.RawSetString("tags", tags)
		t.Append(row)
	}
	return t
}

func (r *Instance) collectionsTable(collections []hostclient.Collection) *lua.LTable {
	L := r.L
	t := L.NewTable()
	for _, c := range collections {
		row := L.NewTable()
		row.RawSetString("id", lua.LString(c.ID))
		row.RawSetString("name", lua.LString(c.Name))
		t.Append(row)
	}
	return t
}
