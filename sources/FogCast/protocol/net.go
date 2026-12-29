package protocol

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// DE25 pc386 paravirt Ethernet frame ring (fes.fabric.pc386-net) launch headers and settings.
const (
	Pc386NetInterfaceID = "fes.fabric.pc386-net"

	NetModeHeader       = "X-FogCast-Net-Mode"
	NetRemoteHeader     = "X-FogCast-Net-Remote"
	NetListenPortHeader = "X-FogCast-Net-Listen-Port"
	NetMacHeader        = "X-FogCast-Net-Mac"
)

// DeclaresPc386Net reports a descriptor declaring optional fes.fabric.pc386-net 1.x.
func DeclaresPc386Net(descriptor corepackage.Descriptor) bool {
	return slices.ContainsFunc(descriptor.Interfaces, func(i corepackage.Interface) bool {
		return i.ID == Pc386NetInterfaceID && i.Major == 1
	})
}

// NetSettings carries the host-level DE25 pc386 paravirt Ethernet setting.
// Mode is one of "off", "nat", "ipx_client", "ipx_server", or "udp_l2".
type NetSettings struct {
	Mode       string `json:"mode"`
	Remote     string `json:"remote,omitempty"`
	ListenPort uint16 `json:"listen_port,omitempty"`
	Mac        string `json:"mac,omitempty"`
}

// Normalized trims fields, defaults empty Mode to "off", lowercases Mac, and validates the settings.
func (n NetSettings) Normalized() (NetSettings, error) {
	out := NetSettings{
		Mode:       strings.TrimSpace(n.Mode),
		Remote:     strings.TrimSpace(n.Remote),
		ListenPort: n.ListenPort,
		Mac:        strings.ToLower(strings.TrimSpace(n.Mac)),
	}
	if out.Mode == "" {
		out.Mode = "off"
	}
	if out.Mac != "" && !validUnicastMac(out.Mac) {
		return NetSettings{}, fmt.Errorf("net mac must be a valid unicast xx:xx:xx:xx:xx:xx address")
	}
	switch out.Mode {
	case "off":
		if out.Remote != "" || out.ListenPort != 0 || out.Mac != "" {
			return NetSettings{}, fmt.Errorf("net mode 'off' cannot set remote, listen_port, or mac")
		}
	case "nat":
		if out.Remote != "" || out.ListenPort != 0 {
			return NetSettings{}, fmt.Errorf("net mode 'nat' cannot set remote or listen_port")
		}
	case "ipx_client":
		if out.ListenPort != 0 {
			return NetSettings{}, fmt.Errorf("net mode 'ipx_client' cannot set listen_port")
		}
		if !validNetHostPort(out.Remote) {
			return NetSettings{}, fmt.Errorf("net mode 'ipx_client' requires valid remote host:port")
		}
	case "ipx_server":
		if out.Remote != "" {
			return NetSettings{}, fmt.Errorf("net mode 'ipx_server' cannot set remote")
		}
		if out.ListenPort == 0 {
			return NetSettings{}, fmt.Errorf("net mode 'ipx_server' requires listen_port >= 1")
		}
	case "udp_l2":
		if out.ListenPort == 0 {
			return NetSettings{}, fmt.Errorf("net mode 'udp_l2' requires listen_port >= 1")
		}
		if !validNetHostPort(out.Remote) {
			return NetSettings{}, fmt.Errorf("net mode 'udp_l2' requires valid remote host:port")
		}
	default:
		return NetSettings{}, fmt.Errorf("net mode must be one of: off, nat, ipx_client, ipx_server, udp_l2")
	}
	return out, nil
}

// Valid reports whether n is a valid normalized NetSettings value.
func (n NetSettings) Valid() bool {
	if n.Mode == "" {
		return false
	}
	norm, err := n.Normalized()
	return err == nil && norm == n
}

func validUnicastMac(s string) bool {
	if len(s) != 17 {
		return false
	}
	var b [6]byte
	for i := 0; i < 6; i++ {
		hi := hexNibble(s[i*3])
		lo := hexNibble(s[i*3+1])
		if hi < 0 || lo < 0 {
			return false
		}
		if i < 5 && s[i*3+2] != ':' {
			return false
		}
		b[i] = byte((hi << 4) | lo)
	}
	if b[0]&1 != 0 {
		return false
	}
	return b != [6]byte{}
}

func hexNibble(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return 10 + int(c-'a')
	case c >= 'A' && c <= 'F':
		return 10 + int(c-'A')
	default:
		return -1
	}
}

func validNetHostPort(input string) bool {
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

func setNetHeaders(h http.Header, n *NetSettings) {
	if n == nil {
		return
	}
	h.Set(NetModeHeader, n.Mode)
	if n.Remote != "" {
		h.Set(NetRemoteHeader, n.Remote)
	}
	if n.ListenPort != 0 {
		h.Set(NetListenPortHeader, strconv.FormatUint(uint64(n.ListenPort), 10))
	}
	if n.Mac != "" {
		h.Set(NetMacHeader, n.Mac)
	}
}

func hasNetHeaders(h http.Header) bool {
	return len(h.Values(NetModeHeader))+
		len(h.Values(NetRemoteHeader))+
		len(h.Values(NetListenPortHeader))+
		len(h.Values(NetMacHeader)) > 0
}

func parseNetHeaders(h http.Header) (*NetSettings, bool) {
	modes := h.Values(NetModeHeader)
	remotes := h.Values(NetRemoteHeader)
	ports := h.Values(NetListenPortHeader)
	macs := h.Values(NetMacHeader)
	if len(modes)+len(remotes)+len(ports)+len(macs) == 0 {
		return nil, true
	}
	if len(modes) != 1 || len(remotes) > 1 || len(ports) > 1 || len(macs) > 1 {
		return nil, false
	}
	out := NetSettings{Mode: modes[0]}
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
	if len(macs) == 1 {
		out.Mac = macs[0]
	}
	if !out.Valid() {
		return nil, false
	}
	return &out, true
}
