package catalog

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A game on a network share may have a copy on the kit's card, made for a
// favourite. It stays the same game: the copy only means that it can start
// from the card, also while the share is off. The catalog records the file
// the copy was made from, so a copy of an older file doesn't count.
//
// currentCopySQL is for a query with games as g.
const currentCopySQL = "EXISTS (SELECT 1 FROM local_copies AS c WHERE c.game_id = g.game_id AND c.source_size = g.source_size AND c.modified_ns = g.modified_ns)"

// onlineSQL says whether the files of game g, in library l, can be read.
const onlineSQL = "(l.online = 1 OR " + currentCopySQL + ")"

// LocalCopy is one game's copy on the card. Current is false when the game's
// file has changed since, or is no longer there. The catalog knows only a
// game's own file, so whether its other files (tracks, ZIPs) are the ones
// copied takes a look at them: Files is their GameFilesDigest.
type LocalCopy struct {
	GameID     string
	Bytes      int64
	Current    bool
	SourceSize int64
	ModifiedNS int64
	Files      string
}

// SetLocalCopy records that files, the files of game, were copied.
func (s *Store) SetLocalCopy(ctx context.Context, game Game, files []GameFile) error {
	bytes := int64(0)
	for _, file := range files {
		bytes += file.Size
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO local_copies (game_id, source_size, modified_ns, files, bytes) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (game_id) DO UPDATE SET source_size = excluded.source_size, modified_ns = excluded.modified_ns, files = excluded.files, bytes = excluded.bytes`,
		game.ID, game.Fingerprint.SourceSize, game.Fingerprint.ModifiedNS, GameFilesDigest(files), bytes)
	if err != nil {
		return fmt.Errorf("record local copy of %q: %w", game.ID, err)
	}
	return nil
}

// RemoveLocalCopy forgets a game's copy.
func (s *Store) RemoveLocalCopy(ctx context.Context, gameID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM local_copies WHERE game_id = ?`, gameID); err != nil {
		return fmt.Errorf("forget local copy of %q: %w", gameID, err)
	}
	return nil
}

// LocalCopies lists the copies.
func (s *Store) LocalCopies(ctx context.Context) ([]LocalCopy, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT copies.game_id, copies.bytes, copies.source_size, copies.modified_ns, copies.files, `+currentCopySQL+` AND g.source_state = ?
		FROM local_copies AS copies JOIN games AS g ON g.game_id = copies.game_id ORDER BY copies.game_id`, SourceStateAvailable)
	if err != nil {
		return nil, fmt.Errorf("list local copies: %w", err)
	}
	defer rows.Close()
	var out []LocalCopy
	for rows.Next() {
		var c LocalCopy
		if err := rows.Scan(&c.GameID, &c.Bytes, &c.SourceSize, &c.ModifiedNS, &c.Files, &c.Current); err != nil {
			return nil, fmt.Errorf("list local copies: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GameFile is one of the files a game is made of, by its path in the games
// folder.
type GameFile struct {
	Name       string
	Size       int64
	ModifiedNS int64
}

// GameFilesDigest tells one state of a game's files from another.
func GameFilesDigest(files []GameFile) string {
	digest := sha256.New()
	for _, file := range files {
		fmt.Fprintf(digest, "%q %d %d\n", file.Name, file.Size, file.ModifiedNS)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// GameFiles lists the files game is made of, relative to root: its own first,
// then the tracks of a cue or gdi sheet, the MAME zips of an arcade game, or
// the parent set of a Neo Geo or Model 3 zip. Files that aren't there are
// left out.
func GameFiles(root Root, game Game) ([]GameFile, error) {
	directory, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	own, _, _ := strings.Cut(game.RelativePath, "#") // a merged Model 3 set's clone
	if game.System != protocol.Model3Platform {
		own = game.RelativePath
	}
	info, err := directory.Stat(own)
	if err != nil {
		return nil, err
	}
	files := []GameFile{{own, info.Size(), info.ModTime().UnixNano()}}
	seen := map[string]bool{own: true}
	var unread error
	add := func(name string) {
		name, err := NormalizeRelativePath(name)
		if err != nil || seen[name] {
			return
		}
		seen[name] = true
		info, err := directory.Stat(name)
		if err == nil && info.Mode().IsRegular() {
			files = append(files, GameFile{name, info.Size(), info.ModTime().UnixNano()})
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = err
		}
	}
	folder := path.Dir(own)
	switch game.System {
	case protocol.ArcadePlatform:
		zips := newArcadeZips(directory, folder)
		defer zips.Close()
		mra := []byte(nil)
		if builtin := builtinArcade(own); builtin != nil {
			zips.selected, zips.exactCRC, mra = own, true, builtin.mra
		} else if mra, err = directory.ReadFile(own); err != nil {
			return nil, err
		}
		mra = mraComment.ReplaceAll(mra, nil)
		// The ROMs in none of the zips beside the game, as OpenArcade reads them.
		var missing []uint32
		for _, match := range mraCRCs.FindAllSubmatch(mra, -1) {
			if crc := uint32(cNumber(string(match[1]), 16)); crc != 0 {
				missing = append(missing, crc)
			}
		}
		var names []string
		for _, match := range mraZIPs.FindAllSubmatch(mra, -1) {
			for _, name := range strings.Split(string(match[1]), "|") {
				name = strings.TrimSpace(name)
				if file, info := zips.locate(name); info != nil {
					add(file)
					if reader, err := zips.openFile(file); err == nil {
						missing = slices.DeleteFunc(missing, func(crc uint32) bool {
							return slices.ContainsFunc(reader.File, func(member *zip.File) bool { return member.CRC32 == crc })
						})
					}
				}
				if name = path.Base(name); zips.elsewhereToo(name) && !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
		for _, name := range names {
			missing = slices.DeleteFunc(missing, func(crc uint32) bool {
				file, member := zips.searchLibrary(context.Background(), name, arcadePart{crc: crc})
				if member != nil {
					add(file)
				}
				return member != nil
			})
		}
	case protocol.NeoGeoPlatform:
		if set := neoGeoSetCandidate(game.System, own); set != nil && set.Parent != "" {
			add(path.Join(folder, set.Parent+".zip"))
		}
	case protocol.Model3Platform:
		if _, set := SplitModel3Path(game.RelativePath); set != nil && set.Parent != "" {
			add(path.Join(folder, set.Parent+".zip"))
		}
	default:
		sheet, err := directory.Open(own)
		if err != nil {
			return nil, err
		}
		names, err := ParseReferencedMedia(own, sheet)
		sheet.Close()
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			add(path.Join(folder, name))
		}
	}
	return files, unread
}
