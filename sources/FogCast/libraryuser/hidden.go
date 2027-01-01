package libraryuser

import (
	"context"
	"fmt"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SetHidden keeps the player's word on a game for one core: hidden in its
// lists, or listed although FES knows that it doesn't work there.
func (m *GameMutation) SetHidden(ctx context.Context, coreID, gameID string, hidden bool) error {
	if err := protocol.ValidateGameID(gameID); err != nil {
		return err
	}
	if coreID == "" || len(coreID) > 128 {
		return ErrInvalid
	}
	_, err := m.conn.ExecContext(ctx, `
		INSERT INTO hidden_game(core_id, game_id, hidden) VALUES(?, ?, ?)
		ON CONFLICT(core_id, game_id) DO UPDATE SET hidden = excluded.hidden`, coreID, gameID, hidden)
	return err
}

// HiddenGames is what SetHidden was told for a core, by game ID.
func (s *Store) HiddenGames(ctx context.Context, coreID string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT game_id, hidden FROM hidden_game WHERE core_id = ?`, coreID)
	if err != nil {
		return nil, fmt.Errorf("read hidden games: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var hidden bool
		if err := rows.Scan(&id, &hidden); err != nil {
			return nil, fmt.Errorf("read hidden game: %w", err)
		}
		out[id] = hidden
	}
	return out, rows.Err()
}
