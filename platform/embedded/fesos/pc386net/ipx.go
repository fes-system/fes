// SPDX-License-Identifier: GPL-3.0-or-later

package pc386net

import "encoding/binary"

// IpxEncap identifies the Ethernet framing used by the guest IPX driver.
type IpxEncap uint8

const (
	IpxEncapEthernetII IpxEncap = iota
	IpxEncapRaw8023
	IpxEncapLLC8022
)

const (
	IpxHeaderBytes = 30
	IpxRegSocket   = uint16(2)
	IpxMaxPeers    = 16
	IpxPeerTTLMs   = uint64(120000)
)

// IsBroadcastMac reports whether mac is ff:ff:ff:ff:ff:ff.
func IsBroadcastMac(mac MacAddr) bool {
	return mac == MacAddr{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
}

// IsZeroMac reports whether mac is 00:00:00:00:00:00.
func IsZeroMac(mac MacAddr) bool {
	return mac == MacAddr{}
}

// IpxEthernetCodec detects, unwraps, and re-wraps Novell IPX frames across
// Ethernet II (0x8137), raw Novell 802.3 (FF FF), and IEEE 802.2 LLC (E0 E0 03).
type IpxEthernetCodec struct {
	lastEncap IpxEncap
}

// LastEncap returns the framing observed on the most recent successful Unwrap.
func (c *IpxEthernetCodec) LastEncap() IpxEncap { return c.lastEncap }

// Unwrap extracts an IPX packet (>= 30 bytes) from an Ethernet frame and
// rewrites src_node from guestMac (or zero) to assignedNode when non-zero.
func (c *IpxEthernetCodec) Unwrap(frame []byte, guestMac, assignedNode MacAddr) ([]byte, bool) {
	if len(frame) < ethHdrBytes+IpxHeaderBytes {
		return nil, false
	}
	typeOrLen := binary.BigEndian.Uint16(frame[12:14])
	var offset int
	switch {
	case typeOrLen == 0x8137:
		c.lastEncap = IpxEncapEthernetII
		offset = 14
	case typeOrLen <= 1500 && len(frame) >= 14+IpxHeaderBytes:
		if frame[14] == 0xFF && frame[15] == 0xFF {
			c.lastEncap = IpxEncapRaw8023
			offset = 14
		} else if len(frame) >= 17+IpxHeaderBytes && frame[14] == 0xE0 && frame[15] == 0xE0 && frame[16] == 0x03 {
			c.lastEncap = IpxEncapLLC8022
			offset = 17
		} else {
			return nil, false
		}
	default:
		return nil, false
	}
	ipxLen := int(binary.BigEndian.Uint16(frame[offset+2 : offset+4]))
	if ipxLen < IpxHeaderBytes || offset+ipxLen > len(frame) {
		return nil, false
	}
	out := append([]byte(nil), frame[offset:offset+ipxLen]...)
	if !IsZeroMac(assignedNode) {
		var srcNode MacAddr
		copy(srcNode[:], out[22:28])
		if srcNode == guestMac || IsZeroMac(srcNode) {
			copy(out[22:28], assignedNode[:])
		}
	}
	return out, true
}

// Wrap encodes a raw IPX packet (>= 30 bytes) into an Ethernet frame using
// LastEncap, rewriting dst_node from assignedNode to guestMac.
func (c *IpxEthernetCodec) Wrap(ipx []byte, guestMac, assignedNode MacAddr) ([]byte, bool) {
	if len(ipx) < IpxHeaderBytes {
		return nil, false
	}
	hdrLen := 14
	if c.lastEncap == IpxEncapLLC8022 {
		hdrLen = 17
	}
	if hdrLen+len(ipx) > maxEthFrame {
		return nil, false
	}
	total := hdrLen + len(ipx)
	if total < minEthFrame {
		total = minEthFrame
	}
	out := make([]byte, total)

	var dstNode, srcNode MacAddr
	copy(dstNode[:], ipx[10:16])
	copy(srcNode[:], ipx[22:28])

	ethDst := dstNode
	if !IsZeroMac(assignedNode) && dstNode == assignedNode {
		ethDst = guestMac
	} else if IsBroadcastMac(dstNode) {
		ethDst = dstNode
	}
	copy(out[0:6], ethDst[:])
	copy(out[6:12], srcNode[:])

	switch c.lastEncap {
	case IpxEncapEthernetII:
		binary.BigEndian.PutUint16(out[12:14], 0x8137)
	case IpxEncapRaw8023:
		binary.BigEndian.PutUint16(out[12:14], uint16(len(ipx)))
	default:
		binary.BigEndian.PutUint16(out[12:14], uint16(len(ipx)+3))
		out[14], out[15], out[16] = 0xE0, 0xE0, 0x03
	}
	copy(out[hdrLen:], ipx)
	if !IsZeroMac(assignedNode) && dstNode == assignedNode {
		copy(out[hdrLen+10:hdrLen+16], guestMac[:])
	}
	return out, true
}

// IpxEndpoint identifies a remote UDP peer in host byte order.
type IpxEndpoint struct {
	IP   IPv4Addr
	Port uint16
}

// IpxDatagram is one outbound UDP datagram emitted by DosboxIpxHub.
type IpxDatagram struct {
	To      IpxEndpoint
	Payload []byte
}

type ipxPeer struct {
	ep         IpxEndpoint
	node       MacAddr
	lastSeenMs uint64
}

// DosboxIpxHub is a pure-Go DOSBox IPXNET UDP hub/client state machine.
type DosboxIpxHub struct {
	localNode MacAddr
	hasLocal  bool
	peers     []ipxPeer
}

// NewDosboxIpxHub returns a hub with default local node 7f:00:00:01:00:01.
func NewDosboxIpxHub() DosboxIpxHub {
	return DosboxIpxHub{
		localNode: MacAddr{0x7F, 0x00, 0x00, 0x01, 0x00, 0x01},
	}
}

// NodeFromEndpoint encodes IPv4 + port as a 6-byte DOSBox IPX node address.
func NodeFromEndpoint(ep IpxEndpoint) MacAddr {
	return MacAddr{ep.IP[0], ep.IP[1], ep.IP[2], ep.IP[3], byte(ep.Port >> 8), byte(ep.Port)}
}

// BuildIpxRegistrationRequest builds a 30-byte DOSBox IPXNET registration packet.
func BuildIpxRegistrationRequest() []byte {
	p := make([]byte, IpxHeaderBytes)
	p[0], p[1] = 0xFF, 0xFF
	binary.BigEndian.PutUint16(p[2:4], IpxHeaderBytes)
	binary.BigEndian.PutUint16(p[16:18], IpxRegSocket)
	binary.BigEndian.PutUint16(p[28:30], IpxRegSocket)
	return p
}

// IsIpxRegistrationPacket reports whether data is a DOSBox registration request.
func IsIpxRegistrationPacket(data []byte) bool {
	if len(data) != IpxHeaderBytes {
		return false
	}
	if binary.BigEndian.Uint16(data[2:4]) != IpxHeaderBytes {
		return false
	}
	if binary.BigEndian.Uint16(data[16:18]) != IpxRegSocket || binary.BigEndian.Uint16(data[28:30]) != IpxRegSocket {
		return false
	}
	for i := 0; i < 6; i++ {
		if data[10+i] != 0 || data[22+i] != 0 {
			return false
		}
	}
	return true
}

// ParseIpxRegistrationReply extracts the assigned 6-byte node address.
func ParseIpxRegistrationReply(data []byte) (MacAddr, bool) {
	if len(data) < IpxHeaderBytes {
		return MacAddr{}, false
	}
	if binary.BigEndian.Uint16(data[16:18]) != IpxRegSocket || binary.BigEndian.Uint16(data[28:30]) != IpxRegSocket {
		return MacAddr{}, false
	}
	var node MacAddr
	copy(node[:], data[10:16])
	if IsZeroMac(node) {
		return MacAddr{}, false
	}
	return node, true
}

// SetLocalNode registers the local virtual guest node (for ipx_server mode).
func (h *DosboxIpxHub) SetLocalNode(node MacAddr) {
	h.localNode = node
	h.hasLocal = true
}

// LocalNode returns the configured local virtual node address.
func (h *DosboxIpxHub) LocalNode() MacAddr { return h.localNode }

// PeerCount returns the number of active registered remote peers.
func (h *DosboxIpxHub) PeerCount() int { return len(h.peers) }

func (h *DosboxIpxHub) findOrAddPeer(ep IpxEndpoint, nowMs uint64) *ipxPeer {
	for i := range h.peers {
		if h.peers[i].ep == ep {
			h.peers[i].lastSeenMs = nowMs
			return &h.peers[i]
		}
	}
	h.ExpirePeers(nowMs)
	if len(h.peers) >= IpxMaxPeers {
		return nil
	}
	h.peers = append(h.peers, ipxPeer{
		ep:         ep,
		node:       NodeFromEndpoint(ep),
		lastSeenMs: nowMs,
	})
	return &h.peers[len(h.peers)-1]
}

// ExpirePeers drops peers inactive for more than IpxPeerTTLMs.
func (h *DosboxIpxHub) ExpirePeers(nowMs uint64) {
	kept := h.peers[:0]
	for _, p := range h.peers {
		if nowMs >= p.lastSeenMs && nowMs-p.lastSeenMs > IpxPeerTTLMs {
			continue
		}
		kept = append(kept, p)
	}
	h.peers = kept
}

// OnUdpDatagram handles a datagram received from a remote peer endpoint.
func (h *DosboxIpxHub) OnUdpDatagram(from IpxEndpoint, data []byte, nowMs uint64) (udpOut []IpxDatagram, localIPX []byte) {
	if len(data) < IpxHeaderBytes {
		return nil, nil
	}
	if IsIpxRegistrationPacket(data) {
		peer := h.findOrAddPeer(from, nowMs)
		if peer != nil {
			reply := make([]byte, IpxHeaderBytes)
			reply[0], reply[1] = 0xFF, 0xFF
			binary.BigEndian.PutUint16(reply[2:4], IpxHeaderBytes)
			copy(reply[10:16], peer.node[:])
			binary.BigEndian.PutUint16(reply[16:18], IpxRegSocket)
			binary.BigEndian.PutUint16(reply[28:30], IpxRegSocket)
			udpOut = append(udpOut, IpxDatagram{To: from, Payload: reply})
		}
		return udpOut, nil
	}
	if h.findOrAddPeer(from, nowMs) == nil {
		return nil, nil
	}
	var dstNode MacAddr
	copy(dstNode[:], data[10:16])
	bcast := IsBroadcastMac(dstNode)

	for _, peer := range h.peers {
		if peer.ep == from {
			continue
		}
		if bcast || peer.node == dstNode {
			udpOut = append(udpOut, IpxDatagram{To: peer.ep, Payload: append([]byte(nil), data...)})
		}
	}
	if h.hasLocal && (bcast || dstNode == h.localNode) {
		localIPX = append([]byte(nil), data...)
	}
	return udpOut, localIPX
}

// OnLocalIpx forwards an IPX packet emitted by the local guest on an ipx_server hub.
func (h *DosboxIpxHub) OnLocalIpx(ipx []byte, nowMs uint64) []IpxDatagram {
	if len(ipx) < IpxHeaderBytes {
		return nil
	}
	h.ExpirePeers(nowMs)
	var dstNode MacAddr
	copy(dstNode[:], ipx[10:16])
	bcast := IsBroadcastMac(dstNode)
	var out []IpxDatagram
	for _, peer := range h.peers {
		if bcast || peer.node == dstNode {
			out = append(out, IpxDatagram{To: peer.ep, Payload: append([]byte(nil), ipx...)})
		}
	}
	return out
}
