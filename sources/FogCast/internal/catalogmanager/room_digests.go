package catalogmanager

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const roomCatalogDigestsFile = "catalog-digests.json"

// recordInstalledRoomDigest persists the catalog SHA-256 associated with a
// newly installed room revision so Snapshot can detect remote updates.
func (m *Manager) recordInstalledRoomDigest(roomID, revision, sha256Hex string) error {
	if m == nil || strings.TrimSpace(m.roomsDir) == "" {
		return nil
	}
	roomID = strings.TrimSpace(roomID)
	revision = strings.TrimSpace(revision)
	sha256Hex = strings.ToLower(strings.TrimSpace(sha256Hex))
	if roomID == "" || revision == "" || sha256Hex == "" {
		return nil
	}

	m.roomDigestMu.Lock()
	defer m.roomDigestMu.Unlock()

	dir := filepath.Join(m.roomsDir, ".installed")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	digests := loadInstalledRoomDigests(m.roomsDir)
	byRev := digests[roomID]
	if byRev == nil {
		byRev = make(map[string]string)
		digests[roomID] = byRev
	}
	byRev[revision] = sha256Hex

	raw, err := json.MarshalIndent(digests, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(dir, ".catalog-digests-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, roomCatalogDigestsFile)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func loadInstalledRoomDigests(roomsDir string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	roomsDir = strings.TrimSpace(roomsDir)
	if roomsDir == "" {
		return out
	}
	path := filepath.Join(roomsDir, ".installed", roomCatalogDigestsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return out
		}
		return out
	}
	var parsed map[string]map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
		return out
	}
	return parsed
}
