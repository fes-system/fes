package fogcast

import (
	"github.com/fes-system/fes/sources/software/protocol"
)

// SerialSettings returns the current host-level DE25 pc386 COM1 serial setting.
func (s *Service) SerialSettings() protocol.SerialSettings {
	s.serialMu.Lock()
	defer s.serialMu.Unlock()
	if s.serial.Mode == "" {
		return protocol.SerialSettings{Mode: "off"}
	}
	return s.serial
}

// SetSerialSettings validates and updates the host-level DE25 pc386 COM1 serial setting
// for subsequent pc386 launches.
func (s *Service) SetSerialSettings(req protocol.SerialSettings) (protocol.SerialSettings, error) {
	norm, err := req.Normalized()
	if err != nil {
		return protocol.SerialSettings{}, err
	}
	s.serialMu.Lock()
	defer s.serialMu.Unlock()
	s.serial = norm
	return norm, nil
}

func (s *Service) prepareLaunchSerial(binding *protocol.LibraryMachineBinding) {
	cfg := s.SerialSettings()
	if cfg.Mode == "off" {
		binding.Serial = nil
		return
	}
	copied := cfg
	binding.Serial = &copied
}
