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

// FirmwareFile is the firmware file a user supplies for the core, in words,
// from its recorded catalog entry. Empty when there is no entry or the core
// needs none.
func (s *Store) FirmwareFile(coreID string) string {
	if s == nil {
		return ""
	}
	e, ok, err := s.Get(coreID)
	if err != nil || !ok {
		return ""
	}
	return strings.TrimSpace(e.Core.MediaProfile.FirmwareFile)
}
