package coreinfo

import "strings"

// Name is the core's display name: its recorded catalog label, else the
// package's own name (fallback), else the core id.
func (s *Store) Name(coreID, fallback string) string {
	if label := s.label(coreID); label != "" {
		return label
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback
	}
	return coreID
}

func (s *Store) label(coreID string) string {
	if s == nil {
		return ""
	}
	e, ok, err := s.Get(coreID)
	if err != nil || !ok {
		return ""
	}
	return strings.TrimSpace(e.Core.Label)
}
