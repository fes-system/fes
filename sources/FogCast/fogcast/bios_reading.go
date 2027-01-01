package fogcast

// ReadingSharedBIOS reports whether the BIOS folders on network shares are
// being read at this moment. A caller that just asked for a system's BIOS
// files and got none can then say "still looking" and not "missing".
func (s *Service) ReadingSharedBIOS() bool {
	s.shareBIOSFolders.mu.Lock()
	defer s.shareBIOSFolders.mu.Unlock()
	return s.shareBIOSFolders.reading != nil
}
