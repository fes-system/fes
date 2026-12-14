package catalog

import (
	"context"
	"fmt"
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
}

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

	filters, filterArgs := gameFilterSQL(normalized, "g", "l")
	rankSQL, rankArgs := regionCaseSQL(normalized.PreferredRegions, "g.region")
	from := ` FROM games AS g JOIN libraries AS l ON l.id = g.library_id` + filters

	var indexSQL strings.Builder
	var indexArgs []any
	if normalized.Grouped {
		indexSQL.WriteString(`SELECT COALESCE(NULLIF(g.canonical_title, ''), g.title) FROM (SELECT `)
		indexSQL.WriteString(selectGameColumns)
		indexSQL.WriteString(`, ROW_NUMBER() OVER (PARTITION BY ` + groupColumn(normalized) + ` ORDER BY `)
		indexSQL.WriteString(rankSQL)
		indexSQL.WriteString(`, `)
		indexSQL.WriteString(dumpPenaltySQL("g.dump_flags"))
		indexSQL.WriteString(`, g.revision DESC, g.game_id) AS rn`)
		indexSQL.WriteString(from)
		indexSQL.WriteString(`) AS ranked JOIN games AS g ON g.game_id = ranked.game_id JOIN libraries AS l ON l.id = g.library_id WHERE ranked.rn = 1`)
		indexSQL.WriteString(groupedOrderSQL(normalized))
		indexArgs = append(append([]any{}, rankArgs...), filterArgs...)
	} else {
		indexSQL.WriteString(`SELECT g.title`)
		indexSQL.WriteString(from)
		indexSQL.WriteString(fileOrderSQL(normalized.Sort))
		indexArgs = append([]any{}, filterArgs...)
	}

	rows, err := s.db.QueryContext(ctx, indexSQL.String(), indexArgs...)
	if err != nil {
		return WindowPage{}, fmt.Errorf("query catalog window index: %w", err)
	}
	letterOffsets := make(map[string]int, 27)
	total := 0
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			_ = rows.Close()
			return WindowPage{}, fmt.Errorf("scan catalog window index: %w", err)
		}
		bucket := LetterBucket(title)
		if _, exists := letterOffsets[bucket]; !exists {
			letterOffsets[bucket] = total
		}
		total++
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return WindowPage{}, fmt.Errorf("iterate catalog window index: %w", err)
	}
	_ = rows.Close()

	offset := wq.Offset
	if offset < 0 {
		offset = 0
	}
	if letter := strings.TrimSpace(wq.Letter); letter != "" {
		if idx, ok := letterOffsets[LetterBucket(letter)]; ok {
			offset = idx
		} else {
			offset = 0
		}
	}
	if total == 0 {
		return WindowPage{Games: []Game{}, Total: 0, Offset: 0, LetterOffsets: letterOffsets}, nil
	}

	var builder strings.Builder
	var args []any
	if normalized.Grouped {
		builder.WriteString(`SELECT `)
		builder.WriteString(selectGameColumns)
		builder.WriteString(`, ranked.variant_count FROM (SELECT `)
		builder.WriteString(selectGameColumns)
		builder.WriteString(`, ROW_NUMBER() OVER (PARTITION BY ` + groupColumn(normalized) + ` ORDER BY `)
		builder.WriteString(rankSQL)
		builder.WriteString(`, `)
		builder.WriteString(dumpPenaltySQL("g.dump_flags"))
		builder.WriteString(`, g.revision DESC, g.game_id) AS rn, COUNT(*) OVER (PARTITION BY ` + groupColumn(normalized) + `) AS variant_count`)
		builder.WriteString(from)
		builder.WriteString(`) AS ranked JOIN games AS g ON g.game_id = ranked.game_id JOIN libraries AS l ON l.id = g.library_id WHERE ranked.rn = 1`)
		builder.WriteString(groupedOrderSQL(normalized))
		args = append(append([]any{}, rankArgs...), filterArgs...)
	} else {
		builder.WriteString(`SELECT `)
		builder.WriteString(selectGameColumns)
		builder.WriteString(`, 1`)
		builder.WriteString(from)
		builder.WriteString(fileOrderSQL(normalized.Sort))
		args = append([]any{}, filterArgs...)
	}
	builder.WriteString(" LIMIT ? OFFSET ?")
	args = append(args, normalized.Limit, offset)

	games, err := s.queryGames(ctx, builder.String(), args...)
	if err != nil {
		return WindowPage{}, err
	}
	return WindowPage{
		Games:         games,
		Total:         total,
		Offset:        offset,
		LetterOffsets: letterOffsets,
	}, nil
}
