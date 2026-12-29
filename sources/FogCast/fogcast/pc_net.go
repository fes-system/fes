package fogcast

import (
	"github.com/fes-system/fes/sources/software/protocol"
)

// NetSettings returns the current host-level DE25 pc386 paravirt Ethernet setting.
func (s *Service) NetSettings() protocol.NetSettings {
	s.netMu.Lock()
	defer s.netMu.Unlock()
	if s.net.Mode == "" {
		return protocol.NetSettings{Mode: "off"}
	}
	return s.net
}

// SetNetSettings validates and updates the host-level DE25 pc386 paravirt Ethernet
// setting for subsequent pc386 launches.
func (s *Service) SetNetSettings(req protocol.NetSettings) (protocol.NetSettings, error) {
	norm, err := req.Normalized()
	if err != nil {
		return protocol.NetSettings{}, err
	}
	s.netMu.Lock()
	defer s.netMu.Unlock()
	s.net = norm
	return norm, nil
}

func (s *Service) prepareLaunchNet(binding *protocol.LibraryMachineBinding) {
	cfg := s.NetSettings()
	if cfg.Mode == "off" {
		binding.Net = nil
		return
	}
	copied := cfg
	binding.Net = &copied
}
