package protocol

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// DE25 pc386 COM1 serial bridge (fes.fabric.pc386-serial) launch headers and settings.
const (
	Pc386SerialInterfaceID = "fes.fabric.pc386-serial"

	SerialModeHeader       = "X-FogCast-Serial-Mode"
	SerialRemoteHeader     = "X-FogCast-Serial-Remote"
	SerialListenPortHeader = "X-FogCast-Serial-Listen-Port"
	SerialTurboBaudHeader  = "X-FogCast-Serial-Turbo-Baud"
)

// DeclaresPc386Serial reports a descriptor declaring optional fes.fabric.pc386-serial 1.x.
func DeclaresPc386Serial(descriptor corepackage.Descriptor) bool {
	return slices.ContainsFunc(descriptor.Interfaces, func(i corepackage.Interface) bool {
		return i.ID == Pc386SerialInterfaceID && i.Major == 1
	})
}

// SerialSettings carries the host-level DE25 pc386 COM1 serial bridge setting.
// Mode is one of "off", "modem", "tcp_client", or "tcp_listen".
type SerialSettings struct {
	Mode       string `json:"mode"`
	Remote     string `json:"remote,omitempty"`
	ListenPort uint16 `json:"listen_port,omitempty"`
	TurboBaud  bool   `json:"turbo_baud,omitempty"`
}

// Normalized trims fields, defaults empty Mode to "off", and validates the settings.
func (s SerialSettings) Normalized() (SerialSettings, error) {
	out := SerialSettings{
		Mode:       strings.TrimSpace(s.Mode),
		Remote:     strings.TrimSpace(s.Remote),
		ListenPort: s.ListenPort,
		TurboBaud:  s.TurboBaud,
	}
	if out.Mode == "" {
		out.Mode = "off"
	}
	switch out.Mode {
	case "off":
		if out.Remote != "" || out.ListenPort != 0 || out.TurboBaud {
			return SerialSettings{}, fmt.Errorf("serial mode 'off' cannot set remote, listen_port, or turbo_baud")
		}
	case "modem":
		if out.Remote != "" {
			return SerialSettings{}, fmt.Errorf("serial mode 'modem' cannot set remote")
		}
	case "tcp_client":
		if out.ListenPort != 0 {
			return SerialSettings{}, fmt.Errorf("serial mode 'tcp_client' cannot set listen_port")
		}
		if !validSerialHostPort(out.Remote) {
			return SerialSettings{}, fmt.Errorf("serial mode 'tcp_client' requires valid remote host:port")
		}
	case "tcp_listen":
		if out.Remote != "" {
			return SerialSettings{}, fmt.Errorf("serial mode 'tcp_listen' cannot set remote")
		}
		if out.ListenPort == 0 {
			return SerialSettings{}, fmt.Errorf("serial mode 'tcp_listen' requires listen_port >= 1")
		}
	default:
		return SerialSettings{}, fmt.Errorf("serial mode must be one of: off, modem, tcp_client, tcp_listen")
	}
	return out, nil
}

// Valid reports whether s is a valid SerialSettings value.
func (s SerialSettings) Valid() bool {
	if s.Mode == "" {
		return false
	}
	n, err := s.Normalized()
	return err == nil && n == s
}

func validSerialHostPort(input string) bool {
	if input == "" {
		return false
	}
	for i := 0; i < len(input); i++ {
		if input[i] <= 0x20 || input[i] >= 0x7f {
			return false
		}
	}
	var host, portStr string
	if strings.HasPrefix(input, "[") {
		closeIdx := strings.IndexByte(input, ']')
		if closeIdx <= 1 || closeIdx+2 >= len(input) || input[closeIdx+1] != ':' {
			return false
		}
		host = input[1:closeIdx]
		if strings.ContainsAny(host, "[]") {
			return false
		}
		portStr = input[closeIdx+2:]
	} else {
		colon := strings.LastIndexByte(input, ':')
		if colon <= 0 || colon+1 >= len(input) || strings.IndexByte(input, ':') != colon {
			return false
		}
		host = input[:colon]
		portStr = input[colon+1:]
	}
	if host == "" || portStr == "" || len(portStr) > 5 || (len(portStr) > 1 && portStr[0] == '0') {
		return false
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	return err == nil && port >= 1 && port <= 65535
}

func setSerialHeaders(h http.Header, s *SerialSettings) {
	if s == nil {
		return
	}
	h.Set(SerialModeHeader, s.Mode)
	if s.Remote != "" {
		h.Set(SerialRemoteHeader, s.Remote)
	}
	if s.ListenPort != 0 {
		h.Set(SerialListenPortHeader, strconv.FormatUint(uint64(s.ListenPort), 10))
	}
	if s.TurboBaud {
		h.Set(SerialTurboBaudHeader, "true")
	}
}

func hasSerialHeaders(h http.Header) bool {
	return len(h.Values(SerialModeHeader))+
		len(h.Values(SerialRemoteHeader))+
		len(h.Values(SerialListenPortHeader))+
		len(h.Values(SerialTurboBaudHeader)) > 0
}

func parseSerialHeaders(h http.Header) (*SerialSettings, bool) {
	modes := h.Values(SerialModeHeader)
	remotes := h.Values(SerialRemoteHeader)
	ports := h.Values(SerialListenPortHeader)
	turbos := h.Values(SerialTurboBaudHeader)
	if len(modes)+len(remotes)+len(ports)+len(turbos) == 0 {
		return nil, true
	}
	if len(modes) != 1 || len(remotes) > 1 || len(ports) > 1 || len(turbos) > 1 {
		return nil, false
	}
	out := SerialSettings{Mode: modes[0]}
	if len(remotes) == 1 {
		out.Remote = remotes[0]
	}
	if len(ports) == 1 {
		p, err := strconv.ParseUint(ports[0], 10, 16)
		if err != nil || p == 0 {
			return nil, false
		}
		out.ListenPort = uint16(p)
	}
	if len(turbos) == 1 {
		switch turbos[0] {
		case "true":
			out.TurboBaud = true
		case "false":
			out.TurboBaud = false
		default:
			return nil, false
		}
	}
	if !out.Valid() {
		return nil, false
	}
	return &out, true
}
