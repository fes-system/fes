package coreinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// maxIconBytes bounds an icon read back from the store; the catalog caps
// icon blobs at the same size.
const maxIconBytes = 4 << 20

// IconPath is where an installed core's catalog icon is kept, beside its
// entry. The catalog manager downloads the icon blob there.
func (s *Store) IconPath(coreID string) (string, error) {
	p, err := s.path(coreID)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(p, ".json") + ".icon", nil
}

// Icon returns the stored icon bytes for coreID when its recorded entry
// names an icon and the file matches that entry's digest. A nil store, a
// core with no icon, or a stale or missing file returns false.
func (s *Store) Icon(coreID string) ([]byte, bool) {
	if s == nil || s.dir == "" {
		return nil, false
	}
	e, ok, err := s.Get(coreID)
	if err != nil || !ok || e.Core.Icon == nil {
		return nil, false
	}
	p, err := s.IconPath(coreID)
	if err != nil {
		return nil, false
	}
	info, err := os.Stat(p)
	if err != nil || info.Size() != e.Core.Icon.Size || info.Size() > maxIconBytes {
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), e.Core.Icon.SHA256) {
		return nil, false
	}
	return data, true
}
