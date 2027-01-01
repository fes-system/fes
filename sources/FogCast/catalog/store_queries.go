package catalog

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
)

const selectGames = `
	SELECT g.game_id, g.title, g.library_id, g.relative_path, g.reason, g.system,
	       g.source_kind, g.source_state, ` + onlineSQL + `,
	       g.source_size, g.modified_ns, g.zip_member, g.zip_size, g.zip_crc32, g.zip_entry_count,
	       g.content_sha256, g.content_size, g.content_extension,
	       g.canonical_title, g.region, g.revision, g.dump_flags, g.group_key, g.game_key,
	       g.first_seen_ns, g.genre, g.year, g.search_aliases, 1
	FROM games AS g JOIN libraries AS l ON l.id = g.library_id
	  AND (g.source_kind <> 'core_package' OR EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = g.game_id))`

// A core-package parent without a core entry is retained solely for saved
// media. It is not a library title until the entry is explicitly recreated.
// A ZIP with no file its system reads (a manual, a game for a hard disk) is no
// title either: the scan keeps its row so as not to open it again.
func visibleGameSQL(alias string) string {
	return alias + ".reason <> '" + reasonZIPNoROM + "' AND (" + alias + ".source_kind <> 'core_package' OR EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = " + alias + ".game_id))"
}

const selectGameColumns = `g.game_id, g.title, g.library_id, g.relative_path, g.reason, g.system,
	       g.source_kind, g.source_state, ` + onlineSQL + `,
	       g.source_size, g.modified_ns, g.zip_member, g.zip_size, g.zip_crc32, g.zip_entry_count,
	       g.content_sha256, g.content_size, g.content_extension,
	       g.canonical_title, g.region, g.revision, g.dump_flags, g.group_key, g.game_key,
	       g.first_seen_ns, g.genre, g.year, g.search_aliases`

func (s *Store) Games(ctx context.Context) ([]Game, error) {
	return s.queryGames(ctx, selectGames+" WHERE NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id) ORDER BY lower(g.title), g.game_id")
}

// ShelfCounts says how many games are listed, how many of them come from the
// player's folders, and how many of those are in a folder that is there.
type ShelfCounts struct{ Total, User, Online int }

// ShelfCounts counts the library's titles without reading them.
func (s *Store) ShelfCounts(ctx context.Context) (ShelfCounts, error) {
	var c ShelfCounts
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(user), 0), COALESCE(SUM(user AND online = 1), 0) FROM (
			SELECT g.library_id <> ? AND g.source_kind <> ? AS user, `+onlineSQL+` AS online
			FROM games AS g JOIN libraries AS l ON l.id = g.library_id
			WHERE NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id) AND `+visibleGameSQL("g")+`)`,
		BuiltinLibraryID, SourceKindBuiltin).Scan(&c.Total, &c.User, &c.Online)
	if err != nil {
		return ShelfCounts{}, fmt.Errorf("count catalog games: %w", err)
	}
	return c, nil
}

func (s *Store) Search(ctx context.Context, query string) ([]Game, error) {
	foldedQuery := foldSearchText(query)
	if foldedQuery == "" {
		return s.Games(ctx)
	}
	return s.queryGames(ctx, selectGames+` WHERE NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id) AND g.search_text LIKE '%' || ? || '%' ESCAPE '\' ORDER BY lower(g.title), g.game_id`, escapeLIKE(foldedQuery))
}

// searchIdentitySQL is the part of a row's search_text that names its ID and
// system (dumpSearchDocument).
func searchIdentitySQL(gameAlias string) string {
	return "(' ' || lower(" + gameAlias + ".game_id) || ' ' || lower(" + gameAlias + ".system))"
}

// searchTitlesSQL is the rest of search_text: the titles and aliases a player
// searches. An ID ends in hex digits, so a search for "1943" or "ace" would
// find unrelated games by it.
func searchTitlesSQL(gameAlias string) string {
	return "replace(" + gameAlias + ".search_text, " + searchIdentitySQL(gameAlias) + ", ' ')"
}

// hasWordsSQL names the SQL function hasWords. It is registered with the
// driver, so every connection has it.
const hasWordsSQL = "fes_has_words"

func init() {
	sqlite.MustRegisterDeterministicScalarFunction(hasWordsSQL, 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		text, _ := args[0].(string)
		query, _ := args[1].(string)
		return hasWords(text, query), nil
	})
}

// hasWords reports whether text holds every word of query. Both are folded;
// accents are ignored, as they are in games_fts.
func hasWords(text, query string) bool {
	text = stripAccents(text)
	for _, token := range searchTokens(query) {
		if !strings.Contains(text, stripAccents(token)) {
			return false
		}
	}
	return true
}

func stripAccents(value string) string {
	if isASCII(value) {
		return value
	}
	return strings.Map(func(character rune) rune {
		if unicode.Is(unicode.Mn, character) {
			return -1
		}
		return character
	}, norm.NFD.String(value))
}

func isASCII(value string) bool {
	for index := 0; index < len(value); index++ {
		if value[index] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func foldSearchText(value string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(value)))
}

func (s *Store) Game(ctx context.Context, id string) (Game, error) {
	game, err := scanGame(s.db.QueryRowContext(ctx, selectGames+" WHERE g.game_id = ?", id))
	if err != nil {
		return Game{}, fmt.Errorf("read catalog game %q: %w", id, err)
	}
	return game, nil
}

// Platforms counts the games of each system. Arcade folders can hold Model 3
// games too, so the count goes by the game, not by its folder.
func (s *Store) Platforms(ctx context.Context) ([]PlatformInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT system, SUM(games), MAX(online) FROM (
		  SELECT system, 0 AS games, online FROM libraries
		  UNION ALL
		  SELECT g.system, 1, `+onlineSQL+`
		  FROM libraries AS l JOIN games AS g ON g.library_id = l.id
		  WHERE NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id)
		    AND `+visibleGameSQL("g")+`
		)
		GROUP BY system
		ORDER BY lower(system)`)
	if err != nil {
		return nil, fmt.Errorf("query catalog platforms: %w", err)
	}
	defer rows.Close()
	platforms := make([]PlatformInfo, 0)
	for rows.Next() {
		var info PlatformInfo
		var online int
		if err := rows.Scan(&info.ID, &info.GameCount, &online); err != nil {
			return nil, fmt.Errorf("scan catalog platform: %w", err)
		}
		info.Label = PlatformLabel(info.ID)
		info.Online = online != 0
		info.Launchable = Launchable(info.ID)
		info.Tags = PlatformTags(info.ID)
		platforms = append(platforms, info)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate catalog platforms: %w", err)
	}
	return platforms, nil
}

func (s *Store) QueryGames(ctx context.Context, query Query) (Page, error) {
	normalized, err := NormalizeQuery(query)
	if err != nil {
		return Page{}, err
	}
	if normalized.Restrict && len(normalized.RestrictIDs) == 0 {
		return Page{}, nil
	}
	args := make([]any, 0, 24)
	var builder strings.Builder
	if normalized.Grouped {
		ranked, rankedArgs := rankedGamesSQL(normalized)
		builder.WriteString(`SELECT ` + selectGameColumns + `, ranked.variant_count` + ranked)
		args = append(args, rankedArgs...)
		if normalized.Cursor != "" {
			cursorSQL, cursorArgs, err := groupedCursorSQL(normalized)
			if err != nil {
				return Page{}, err
			}
			builder.WriteString(cursorSQL)
			args = append(args, cursorArgs...)
		}
		builder.WriteString(groupedOrderSQL(normalized))
	} else {
		filters, filterArgs := gameFilterSQL(normalized, "g")
		builder.WriteString(`SELECT ` + selectGameColumns + `, 1 FROM games AS g JOIN libraries AS l ON l.id = g.library_id` + filters)
		args = append(args, filterArgs...)
		if normalized.Cursor != "" {
			cursorSQL, cursorArgs, err := fileCursorSQL(normalized)
			if err != nil {
				return Page{}, err
			}
			builder.WriteString(cursorSQL)
			args = append(args, cursorArgs...)
		}
		builder.WriteString(fileOrderSQL(normalized.Sort))
	}
	builder.WriteString(" LIMIT ?")
	args = append(args, normalized.Limit+1)
	games, err := s.queryGames(ctx, builder.String(), args...)
	if err != nil {
		return Page{}, err
	}
	page := Page{Games: games}
	if len(page.Games) > normalized.Limit {
		page.Games = page.Games[:normalized.Limit]
		page.NextCursor = queryCursor(page.Games[len(page.Games)-1], normalized)
	}
	return page, nil
}

// rankedGamesSQL is the FROM part of a grouped query: the best release of
// each group as g, its library as l, and ranked.variant_count. The ranking
// sorts every game that matches, so it carries only their ids.
func rankedGamesSQL(query Query) (string, []any) {
	filters, filterArgs := gameFilterSQL(query, "g")
	rankSQL, args := regionCaseSQL(query.PreferredRegions, "g.region")
	column := groupColumn(query)
	return ` FROM (SELECT g.game_id, ROW_NUMBER() OVER (PARTITION BY ` + column + ` ORDER BY ` + playableFirstSQL + `, ` + rankSQL + `, ` + dumpPenaltySQL("g.dump_flags") + `, g.revision DESC, ` + nearFirstSQL + `, g.game_id) AS rn,
		COUNT(*) OVER (PARTITION BY ` + column + `) AS variant_count
		FROM games AS g JOIN libraries AS l ON l.id = g.library_id` + filters + `) AS ranked
		JOIN games AS g ON g.game_id = ranked.game_id JOIN libraries AS l ON l.id = g.library_id WHERE ranked.rn = 1`, append(append([]any{}, args...), filterArgs...)
}

// coreSystemsSQL keeps the games of the query's CoreSystems.
func coreSystemsSQL(query Query, gameAlias string) (string, []any) {
	systems := make([]string, len(query.CoreSystems))
	for i, system := range query.CoreSystems {
		systems[i] = string(system)
	}
	return idListSQL(gameAlias+".system", systems, false)
}

func gameFilterSQL(query Query, gameAlias string) (string, []any) {
	var builder strings.Builder
	builder.WriteString(" WHERE NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = " + gameAlias + ".game_id)")
	builder.WriteString(" AND " + visibleGameSQL(gameAlias))
	args := make([]any, 0, 16)
	if len(query.Platforms) > 0 {
		platforms := make([]string, len(query.Platforms))
		for i, platform := range query.Platforms {
			platforms[i] = string(platform)
		}
		clause, platformArgs := idListSQL(gameAlias+".system", platforms, false)
		builder.WriteString(clause)
		args = append(args, platformArgs...)
	}
	if len(query.CoreIDs) > 0 {
		clause, coreArgs := idListSQL("core_id", query.CoreIDs, false)
		builder.WriteString(" AND (" + gameAlias + ".game_id IN (SELECT game_id FROM core_entries WHERE 1 = 1")
		builder.WriteString(clause)
		builder.WriteString(")")
		args = append(args, coreArgs...)
		if len(query.CoreGameIDs) > 0 {
			clause, gameArgs := idListSQL(gameAlias+".game_id", query.CoreGameIDs, false)
			builder.WriteString(" OR (1 = 1" + clause + ")")
			args = append(args, gameArgs...)
		}
		if len(query.CoreSystems) > 0 {
			clause, systemArgs := coreSystemsSQL(query, gameAlias)
			builder.WriteString(" OR (1 = 1" + clause + ")")
			args = append(args, systemArgs...)
		}
		builder.WriteString(")")
	}
	if query.CoreEntryKind != "" {
		// Imported remote titles may not have cached media yet; their origin
		// distinguishes them from an empty machine entry.
		machine := "NOT EXISTS (SELECT 1 FROM core_entry_media em WHERE em.game_id = e.game_id) AND NOT EXISTS (SELECT 1 FROM remote_core_entries r WHERE r.game_id = e.game_id)"
		if query.CoreEntryKind == "title" {
			// A disk made on a shelf is not one of the family's games: it
			// is listed on its shelf only.
			machine = "NOT (" + machine + ") AND NOT EXISTS (SELECT 1 FROM shelf_disks d WHERE d.game_id = e.game_id)"
		}
		builder.WriteString(" AND (EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = " + gameAlias + ".game_id AND " + machine + ")")
		if query.CoreEntryKind == "title" && len(query.CoreIDs) > 0 && len(query.CoreSystems) > 0 {
			// A folder game has no core entry and is always a title.
			clause, systemArgs := coreSystemsSQL(query, gameAlias)
			builder.WriteString(" OR (1 = 1" + clause + ")")
			args = append(args, systemArgs...)
		}
		builder.WriteString(")")
	}
	if query.Region == "other" {
		builder.WriteString(" AND (" + gameAlias + ".region = '' OR " + gameAlias + ".region = 'other')")
	} else if query.Region != "" {
		builder.WriteString(" AND " + gameAlias + ".region = ?")
		args = append(args, query.Region)
	}
	if query.Genre != "" {
		builder.WriteString(" AND " + gameAlias + ".genre = ?")
		args = append(args, query.Genre)
	}
	if query.Year != "" {
		builder.WriteString(" AND " + gameAlias + ".year = ?")
		args = append(args, query.Year)
	}
	if query.HidePrerelease {
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,beta,%'")
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,proto,%'")
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,sample,%'")
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,demo,%'")
	}
	if query.HideHacks {
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,hack,%'")
		builder.WriteString(" AND (',' || " + gameAlias + ".dump_flags || ',') NOT LIKE '%,unl,%'")
	}
	if query.Hidden != nil {
		clause, hiddenArgs := hiddenGameSQL(*query.Hidden, gameAlias)
		builder.WriteString(" AND NOT " + clause)
		args = append(args, hiddenArgs...)
	}
	switch query.Availability {
	case AvailabilityReady:
		builder.WriteString(" AND " + gameAlias + ".source_state = ? AND " + onlineSQL)
		args = append(args, SourceStateAvailable)
	case AvailabilityOffline:
		builder.WriteString(" AND ((" + gameAlias + ".source_state = ?) OR (NOT " + onlineSQL + " AND " + gameAlias + ".source_state = ?))")
		args = append(args, SourceStateMissing, SourceStateAvailable)
	}
	if query.Restrict {
		clause, listArgs := idListSQL(gameAlias+".game_id", query.RestrictIDs, false)
		builder.WriteString(clause)
		args = append(args, listArgs...)
	}
	if len(query.ExcludeIDs) > 0 {
		clause, listArgs := idListSQL(gameAlias+".game_id", query.ExcludeIDs, true)
		builder.WriteString(clause)
		args = append(args, listArgs...)
	}
	if folded := foldSearchText(query.Text); folded != "" {
		like := escapeLIKE(folded)
		seedClause := ""
		if folded == foldSearchText(SeededActRaiserAlias) {
			seedClause = " OR lower(" + gameAlias + ".canonical_title) = 'actraiser'"
		}
		titles := searchTitlesSQL(gameAlias)
		builder.WriteString(" AND (" + titles + " LIKE '%' || ? || '%' ESCAPE '\\'" + seedClause)
		args = append(args, like)
		if tokens := searchTokens(folded); len(tokens) > 0 {
			// The index finds words in any order and without their accents. It
			// also holds the ID and system, so the titles must have each word.
			builder.WriteString(" OR (" + gameAlias + ".rowid IN (SELECT rowid FROM games_fts WHERE games_fts MATCH ?) AND " + hasWordsSQL + "(" + titles + ", ?)")
			args = append(args, ftsMatchQuery(tokens), folded)
			builder.WriteString(")")
		}
		builder.WriteString(")")
	}
	return builder.String(), args
}

func fileOrderSQL(sort Sort) string {
	switch sort {
	case SortPlatform:
		return " ORDER BY g.system, lower(g.title), g.game_id"
	case SortYear:
		return " ORDER BY CASE WHEN g.year = '' THEN 1 ELSE 0 END, g.year DESC, lower(g.title), g.game_id"
	case SortAdded:
		return " ORDER BY g.first_seen_ns DESC, g.game_id"
	default:
		return " ORDER BY lower(g.title), g.game_id"
	}
}

// groupColumn is the column grouped queries collapse rows by: one release
// per system (group_key) or one game across systems (game_key).
func groupColumn(query Query) string {
	if query.ByGame {
		return "g.game_key"
	}
	return "g.group_key"
}

func groupedOrderSQL(query Query) string {
	key := groupColumn(query)
	switch query.Sort {
	case SortPlatform:
		return " ORDER BY g.system, lower(g.canonical_title), " + key
	case SortYear:
		return " ORDER BY CASE WHEN g.year = '' THEN 1 ELSE 0 END, g.year DESC, lower(g.canonical_title), " + key
	case SortAdded:
		return " ORDER BY g.first_seen_ns DESC, " + key
	default:
		return " ORDER BY lower(g.canonical_title), " + key
	}
}

func fileCursorSQL(query Query) (string, []any, error) {
	key, err := decodeCursor(query.Cursor)
	if err != nil {
		return "", nil, err
	}
	switch query.Sort {
	case SortPlatform:
		return " AND (g.system > ? OR (g.system = ? AND (lower(g.title) > ? OR (lower(g.title) = ? AND g.game_id > ?))))",
			[]any{key.platform, key.platform, key.title, key.title, key.id}, nil
	case SortYear:
		return " AND ((CASE WHEN g.year = '' THEN 1 ELSE 0 END) > (CASE WHEN ? = '' THEN 1 ELSE 0 END) OR ((CASE WHEN g.year = '' THEN 1 ELSE 0 END) = (CASE WHEN ? = '' THEN 1 ELSE 0 END) AND (g.year < ? OR (g.year = ? AND (lower(g.title) > ? OR (lower(g.title) = ? AND g.game_id > ?))))))",
			[]any{key.extra, key.extra, key.extra, key.extra, key.title, key.title, key.id}, nil
	case SortAdded:
		return " AND (g.first_seen_ns < ? OR (g.first_seen_ns = ? AND g.game_id > ?))",
			[]any{key.extra, key.extra, key.id}, nil
	default:
		return " AND (lower(g.title) > ? OR (lower(g.title) = ? AND g.game_id > ?))",
			[]any{key.title, key.title, key.id}, nil
	}
}

func groupedCursorSQL(query Query) (string, []any, error) {
	key, err := decodeCursor(query.Cursor)
	if err != nil {
		return "", nil, err
	}
	column := groupColumn(query)
	switch query.Sort {
	case SortPlatform:
		return " AND (g.system > ? OR (g.system = ? AND (lower(g.canonical_title) > ? OR (lower(g.canonical_title) = ? AND " + column + " > ?))))",
			[]any{key.platform, key.platform, key.title, key.title, key.id}, nil
	case SortYear:
		return " AND ((CASE WHEN g.year = '' THEN 1 ELSE 0 END) > (CASE WHEN ? = '' THEN 1 ELSE 0 END) OR ((CASE WHEN g.year = '' THEN 1 ELSE 0 END) = (CASE WHEN ? = '' THEN 1 ELSE 0 END) AND (g.year < ? OR (g.year = ? AND (lower(g.canonical_title) > ? OR (lower(g.canonical_title) = ? AND " + column + " > ?))))))",
			[]any{key.extra, key.extra, key.extra, key.extra, key.title, key.title, key.id}, nil
	case SortAdded:
		return " AND (g.first_seen_ns < ? OR (g.first_seen_ns = ? AND " + column + " > ?))",
			[]any{key.extra, key.extra, key.id}, nil
	default:
		return " AND (lower(g.canonical_title) > ? OR (lower(g.canonical_title) = ? AND " + column + " > ?))",
			[]any{key.title, key.title, key.id}, nil
	}
}

func (s *Store) GamesByIDs(ctx context.Context, ids []string) ([]Game, error) {
	if len(ids) == 0 {
		return []Game{}, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	games, err := s.queryGames(ctx, selectGames+" WHERE g.game_id IN (SELECT value FROM json_each(?))", string(raw))
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Game, len(games))
	for _, game := range games {
		byID[game.ID] = game
	}
	ordered := make([]Game, 0, len(ids))
	for _, id := range ids {
		if game, ok := byID[id]; ok {
			ordered = append(ordered, game)
		}
	}
	return ordered, nil
}

func idListSQL(column string, ids []string, exclude bool) (string, []any) {
	if ids == nil {
		ids = []string{}
	}
	raw, _ := json.Marshal(ids)
	op := " IN "
	if exclude {
		op = " NOT IN "
	}
	return " AND " + column + op + "(SELECT value FROM json_each(?))", []any{string(raw)}
}

func (s *Store) queryGames(ctx context.Context, query string, args ...any) ([]Game, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query catalog games: %w", err)
	}
	defer rows.Close()
	games := make([]Game, 0)
	for rows.Next() {
		game, err := scanGame(rows)
		if err != nil {
			return nil, fmt.Errorf("scan catalog game: %w", err)
		}
		games = append(games, game)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate catalog games: %w", err)
	}
	return games, nil
}

func (s *Store) GamesInGroup(ctx context.Context, groupKey string, limit int) ([]Game, error) {
	groupKey = strings.TrimSpace(groupKey)
	if groupKey == "" {
		return []Game{}, nil
	}
	query := `SELECT ` + selectGameColumns + `, 1` + `
		FROM games AS g JOIN libraries AS l ON l.id = g.library_id
		WHERE g.group_key = ? AND NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id)
		AND (g.source_kind <> 'core_package' OR EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = g.game_id))
		ORDER BY g.region, g.revision DESC, ` + nearFirstSQL + `, g.game_id`
	if limit == UnboundedVariantLimit {
		return s.queryGames(ctx, query, groupKey)
	}
	if limit <= 0 || limit > MaxVariantLimit {
		limit = MaxVariantLimit
	}
	return s.queryGames(ctx, query+` LIMIT ?`, groupKey, limit)
}

// releaseSQL is what GameReleases lists one release of: a system's games
// folders. Their files with one game_key are copies of one game, also when
// their names give them different group keys ("3D_Pool.adf" and
// "3D Pool (Europe).zip"). A core entry is one machine's, an arcade set names
// its own core and a DS card is set up by file, so those keep their group_key.
const releaseSQL = `CASE WHEN g.source_kind IN ('raw', 'zip') AND g.system NOT IN ('arcade', 'nds') THEN g.system ELSE g.group_key END`

// GameReleases lists one game's releases across systems: the preferred
// variant of each release (releaseSQL) sharing gameKey, with its group's
// variant count.
// Bare-machine core entries are omitted when title releases exist for gameKey,
// and returned only when gameKey matches no non-machine releases (matching
// ProgramBackend).
func (s *Store) GameReleases(ctx context.Context, gameKey string, preferredRegions []string) ([]Game, error) {
	gameKey = strings.TrimSpace(gameKey)
	if gameKey == "" {
		return []Game{}, nil
	}
	const bareMachine = `EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = g.game_id
		  AND NOT EXISTS (SELECT 1 FROM core_entry_media em WHERE em.game_id = e.game_id)
		  AND NOT EXISTS (SELECT 1 FROM remote_core_entries r WHERE r.game_id = e.game_id))`
	games, err := s.gameReleasesByPredicate(ctx, gameKey, preferredRegions, "NOT "+bareMachine)
	if err != nil || len(games) > 0 {
		return games, err
	}
	return s.gameReleasesByPredicate(ctx, gameKey, preferredRegions, bareMachine)
}

func (s *Store) gameReleasesByPredicate(ctx context.Context, gameKey string, preferredRegions []string, entryFilter string) ([]Game, error) {
	rankSQL, rankArgs := regionCaseSQL(preferredRegions, "g.region")
	query := `SELECT ` + selectGameColumns + `, ranked.variant_count FROM (SELECT g.game_id,
		ROW_NUMBER() OVER (PARTITION BY ` + releaseSQL + ` ORDER BY ` + playableFirstSQL + `, ` + rankSQL + `, ` + dumpPenaltySQL("g.dump_flags") + `, g.revision DESC, ` + nearFirstSQL + `, g.game_id) AS rn,
		COUNT(*) OVER (PARTITION BY g.group_key) AS variant_count
		FROM games AS g JOIN libraries AS l ON l.id = g.library_id
		WHERE g.game_key = ? AND NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = g.game_id)
		AND ` + visibleGameSQL("g") + `
		AND ` + entryFilter + `
	) AS ranked JOIN games AS g ON g.game_id = ranked.game_id JOIN libraries AS l ON l.id = g.library_id
	WHERE ranked.rn = 1
	ORDER BY g.system, lower(g.canonical_title), g.group_key
	LIMIT ?`
	args := append(append([]any{}, rankArgs...), gameKey, MaxVariantLimit)
	return s.queryGames(ctx, query, args...)
}

// GameCopies lists the files of one system's games folders that hold the game
// gameKey and can start now, in the order GameReleases prefers them.
func (s *Store) GameCopies(ctx context.Context, system protocol.System, gameKey string, preferredRegions []string) ([]Game, error) {
	rankSQL, args := regionCaseSQL(preferredRegions, "g.region")
	query := `SELECT ` + selectGameColumns + `, 1
		FROM games AS g JOIN libraries AS l ON l.id = g.library_id
		WHERE g.game_key = ? AND g.system = ? AND g.source_kind IN ('raw', 'zip')
		AND g.source_state = ? AND ` + onlineSQL + `
		ORDER BY ` + rankSQL + `, ` + dumpPenaltySQL("g.dump_flags") + `, g.revision DESC, ` + nearFirstSQL + `, g.game_id
		LIMIT ?`
	args = append(append([]any{gameKey, system, SourceStateAvailable}, args...), MaxVariantLimit)
	return s.queryGames(ctx, query, args...)
}

func (s *Store) SetFacets(ctx context.Context, id, genre, year, aliases string) error {
	if err := protocol.ValidateGameID(id); err != nil {
		return err
	}
	game, err := s.Game(ctx, id)
	if err != nil {
		return err
	}
	genre = strings.TrimSpace(genre)
	year = strings.TrimSpace(year)
	aliases = strings.TrimSpace(aliases)
	if genre == "" {
		genre = game.Genre
	}
	if year == "" {
		year = game.Year
	}
	if aliases == "" {
		aliases = game.SearchAliases
	}
	aliases = SeededSearchAliases(game.CanonicalTitle, game.Title, aliases)
	search := dumpSearchDocument(game.ID, game.Title, game.CanonicalTitle, aliases, game.System)
	_, err = s.db.ExecContext(ctx, `
		UPDATE games SET genre = ?, year = ?, search_aliases = ?, search_text = ?
		WHERE game_id = ?`, genre, year, aliases, search, id)
	if err != nil {
		return fmt.Errorf("update catalog facets for %q: %w", id, err)
	}
	return nil
}

func (s *Store) Facets(ctx context.Context) (FacetValues, error) {
	genres, err := s.distinctColumn(ctx, `SELECT DISTINCT genre FROM games WHERE genre <> '' AND NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = games.game_id) AND (games.source_kind <> 'core_package' OR EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = games.game_id)) ORDER BY lower(genre) LIMIT 200`)
	if err != nil {
		return FacetValues{}, err
	}
	years, err := s.distinctColumn(ctx, `SELECT DISTINCT year FROM games WHERE year <> '' AND NOT EXISTS (SELECT 1 FROM kit_host_entries k WHERE k.game_id = games.game_id) AND (games.source_kind <> 'core_package' OR EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = games.game_id)) ORDER BY year DESC LIMIT 64`)
	if err != nil {
		return FacetValues{}, err
	}
	return FacetValues{Genres: genres, Years: years}, nil
}

func (s *Store) distinctColumn(ctx context.Context, query string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query catalog facets: %w", err)
	}
	defer rows.Close()
	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

type rowScanner interface {
	Scan(...any) error
}

func scanGame(row rowScanner) (Game, error) {
	var game Game
	var online int
	var contentSHA256, contentExtension sql.NullString
	var contentSize sql.NullInt64
	if err := row.Scan(
		&game.ID, &game.Title, &game.LibraryID, &game.RelativePath, &game.Reason, &game.System,
		&game.Kind, &game.State, &online,
		&game.Fingerprint.SourceSize, &game.Fingerprint.ModifiedNS, &game.Fingerprint.ZIPMember,
		&game.Fingerprint.ZIPSize, &game.Fingerprint.ZIPCRC32, &game.Fingerprint.ZIPEntryCount,
		&contentSHA256, &contentSize, &contentExtension,
		&game.CanonicalTitle, &game.Region, &game.Revision, &game.DumpFlags, &game.GroupKey, &game.GameKey,
		&game.FirstSeenNS, &game.Genre, &game.Year, &game.SearchAliases, &game.VariantCount,
	); err != nil {
		return Game{}, err
	}
	if game.VariantCount <= 0 {
		game.VariantCount = 1
	}
	game.RootOnline = online != 0
	validContentFields := 0
	if contentSHA256.Valid {
		validContentFields++
	}
	if contentSize.Valid {
		validContentFields++
	}
	if contentExtension.Valid {
		validContentFields++
	}
	switch validContentFields {
	case 0:
	case 3:
		game.Content = &Content{SHA256: contentSHA256.String, Size: contentSize.Int64, Extension: contentExtension.String}
	default:
		return Game{}, fmt.Errorf("game %q has invalid partial content tuple", game.ID)
	}
	return game, nil
}
