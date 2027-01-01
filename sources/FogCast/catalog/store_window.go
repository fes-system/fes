package catalog

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const (
	DefaultWindowLimit = 30
	MaxWindowLimit     = 100
)

// WindowQuery asks for a random-access slice plus total count and A–Z index
// offsets without streaming the full catalog table.
type WindowQuery struct {
	Query
	Offset int
	Letter string
	// Around is a game ID. When the query lists that game, the slice is the
	// Limit-sized page that holds it, in place of Offset and Letter.
	Around string
}

// PageAround is the offset of the limit-sized page that holds row index.
func PageAround(index, limit int) int { return index / limit * limit }

// WindowPage is a bounded slice of games along with total count and the
// 0-based index of the first item in each A–Z (or "#") bucket.
type WindowPage struct {
	Games         []Game
	Total         int
	Offset        int
	LetterOffsets map[string]int
}

// LetterBucket classifies title into "#", or "A".."Z".
func LetterBucket(title string) string {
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

// QueryWindow returns one window of games (default 30, max 100), the total
// matching count, and the starting offset for every present A–Z / "#" bucket.
func (s *Store) QueryWindow(ctx context.Context, wq WindowQuery) (WindowPage, error) {
	if wq.Limit <= 0 {
		wq.Limit = DefaultWindowLimit
	}
	if wq.Limit > MaxWindowLimit {
		wq.Limit = MaxWindowLimit
	}
	normalized, err := NormalizeQuery(wq.Query)
	if err != nil {
		return WindowPage{}, err
	}
	if normalized.Limit > MaxWindowLimit {
		normalized.Limit = MaxWindowLimit
	}
	if normalized.Restrict && len(normalized.RestrictIDs) == 0 {
		return WindowPage{Games: []Game{}, LetterOffsets: map[string]int{}}, nil
	}

	// One pass ranks and orders the games, then the page alone is read in full.
	var query string
	var args []any
	if normalized.Grouped {
		ranked, rankedArgs := rankedGamesSQL(normalized)
		query, args = `SELECT COALESCE(NULLIF(g.canonical_title, ''), g.title), g.game_id, ranked.variant_count`+ranked+groupedOrderSQL(normalized), rankedArgs
	} else {
		filters, filterArgs := gameFilterSQL(normalized, "g")
		query, args = `SELECT g.title, g.game_id, 1 FROM games AS g JOIN libraries AS l ON l.id = g.library_id`+filters+fileOrderSQL(normalized.Sort), filterArgs
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return WindowPage{}, fmt.Errorf("query catalog window index: %w", err)
	}
	type indexRow struct {
		id       string
		variants int
	}
	var index []indexRow
	letterOffsets := make(map[string]int, 27)
	for rows.Next() {
		var title string
		var row indexRow
		if err := rows.Scan(&title, &row.id, &row.variants); err != nil {
			_ = rows.Close()
			return WindowPage{}, fmt.Errorf("scan catalog window index: %w", err)
		}
		bucket := LetterBucket(title)
		if _, exists := letterOffsets[bucket]; !exists {
			letterOffsets[bucket] = len(index)
		}
		index = append(index, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return WindowPage{}, fmt.Errorf("iterate catalog window index: %w", err)
	}
	_ = rows.Close()

	total := len(index)
	around := -1
	if wq.Around != "" {
		around = slices.IndexFunc(index, func(row indexRow) bool { return row.id == wq.Around })
	}
	offset := max(wq.Offset, 0)
	if letter := strings.TrimSpace(wq.Letter); letter != "" {
		if idx, ok := letterOffsets[LetterBucket(letter)]; ok {
			offset = idx
		} else {
			offset = 0
		}
	}
	if around >= 0 {
		offset = PageAround(around, normalized.Limit)
	}
	if total == 0 {
		return WindowPage{Games: []Game{}, Total: 0, Offset: 0, LetterOffsets: letterOffsets}, nil
	}

	page := index[min(offset, total):]
	page = page[:min(normalized.Limit, len(page))]
	ids := make([]string, len(page))
	variants := make(map[string]int, len(page))
	for i, row := range page {
		ids[i], variants[row.id] = row.id, row.variants
	}
	games, err := s.GamesByIDs(ctx, ids)
	if err != nil {
		return WindowPage{}, err
	}
	for i := range games {
		games[i].VariantCount = variants[games[i].ID]
	}
	return WindowPage{
		Games:         games,
		Total:         total,
		Offset:        offset,
		LetterOffsets: letterOffsets,
	}, nil
}
