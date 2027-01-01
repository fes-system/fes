// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultDiscoverWait = 2 * time.Second
	maxDiscoverWait     = 5 * time.Second

	netbiosPort     uint16 = 137
	netbiosQueryID  uint16 = 0x4645
	mdnsPort        uint16 = 5353
	mdnsServiceName        = "_smb._tcp.local"
	maxDNSHops             = 16
)

var (
	limitedBroadcastAddr = netip.AddrFrom4([4]byte{255, 255, 255, 255})
	mdnsMulticastAddr    = netip.AddrFrom4([4]byte{224, 0, 0, 251})
)

// UDPSocket abstracts the minimal IPv4 UDP datagram socket needed for LAN
// SMB server discovery (NetBIOS NBSTAT and legacy-unicast mDNS).
type UDPSocket interface {
	SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error
	ReadFrom(ctx context.Context) (from netip.AddrPort, payload []byte, err error)
	Close() error
}

// DiscoveredServer describes an SMB file server found on the local network.
type DiscoveredServer struct {
	Name    string
	Address string
	Via     []string
}

// DiscoverServers probes the local network for SMB servers using NetBIOS
// NBSTAT broadcasts and mDNS _smb._tcp.local. queries concurrently, merging
// results by IPv4 address.
func (m *Manager) DiscoverServers(ctx context.Context, wait time.Duration) []DiscoveredServer {
	if m == nil || m.cfg.OpenUDP == nil {
		return []DiscoveredServer{}
	}
	if wait <= 0 {
		wait = defaultDiscoverWait
	}
	if wait > maxDiscoverWait {
		wait = maxDiscoverWait
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	var mu sync.Mutex
	found := map[string]*DiscoveredServer{}
	add := func(addr netip.Addr, name, via string) {
		if !addr.IsValid() || !addr.Is4() || addr.IsUnspecified() {
			return
		}
		addrStr := addr.String()
		mu.Lock()
		defer mu.Unlock()
		s := found[addrStr]
		if s == nil {
			s = &DiscoveredServer{Address: addrStr}
			found[addrStr] = s
		}
		if s.Name == "" && name != "" {
			s.Name = name
		}
		for _, v := range s.Via {
			if v == via {
				return
			}
		}
		s.Via = append(s.Via, via)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		m.findNetBIOS(dctx, add)
	}()
	go func() {
		defer wg.Done()
		m.findMDNS(dctx, add)
	}()
	wg.Wait()

	out := make([]DiscoveredServer, 0, len(found))
	for _, s := range found {
		sort.Strings(s.Via)
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Address < out[j].Address
	})
	return out
}

func (m *Manager) findNetBIOS(ctx context.Context, add func(netip.Addr, string, string)) {
	sock, err := m.cfg.OpenUDP(0)
	if err != nil {
		return
	}
	defer func() { _ = sock.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = sock.Close() })
	defer stop()

	query := netbiosNodeStatusQuery(netbiosQueryID)
	sentLimited := false
	if m.cfg.SubnetBroadcast != nil {
		if bcast, ok := m.cfg.SubnetBroadcast(); ok && bcast.Is4() {
			_ = sock.SendTo(ctx, netip.AddrPortFrom(bcast, netbiosPort), query)
			sentLimited = bcast == limitedBroadcastAddr
		}
	}
	if !sentLimited {
		_ = sock.SendTo(ctx, netip.AddrPortFrom(limitedBroadcastAddr, netbiosPort), query)
	}
	for {
		from, payload, err := sock.ReadFrom(ctx)
		if err != nil {
			return
		}
		if name, ok := parseNetBIOSNodeStatus(payload, netbiosQueryID); ok {
			add(from.Addr(), name, "netbios")
		}
	}
}

func (m *Manager) findMDNS(ctx context.Context, add func(netip.Addr, string, string)) {
	sock, err := m.cfg.OpenUDP(0)
	if err != nil {
		return
	}
	defer func() { _ = sock.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = sock.Close() })
	defer stop()

	query := mdnsSMBQuery()
	_ = sock.SendTo(ctx, netip.AddrPortFrom(mdnsMulticastAddr, mdnsPort), query)
	for {
		from, payload, err := sock.ReadFrom(ctx)
		if err != nil {
			return
		}
		for _, srv := range parseMDNSSMBResponse(payload, from.Addr()) {
			add(srv.addr, srv.name, "mdns")
		}
	}
}

// netbiosNodeStatusQuery builds an RFC 1002 §4.2.17 NBSTAT query for "*".
func netbiosNodeStatusQuery(id uint16) []byte {
	q := []byte{byte(id >> 8), byte(id), 0x00, 0x10, 0, 1, 0, 0, 0, 0, 0, 0, 0x20}
	var name [16]byte
	name[0] = '*'
	for _, c := range name {
		q = append(q, 'A'+(c>>4), 'A'+(c&0x0f))
	}
	return append(q, 0x00, 0x00, 0x21, 0x00, 0x01)
}

// parseNetBIOSNodeStatus extracts the unique File Server name (suffix 0x20)
// from a NetBIOS node status response.
func parseNetBIOSNodeStatus(p []byte, id uint16) (string, bool) {
	if len(p) < 12 || p[0] != byte(id>>8) || p[1] != byte(id) || p[2]&0x80 == 0 {
		return "", false
	}
	i := 12
	for i < len(p) {
		l := int(p[i])
		if l == 0 {
			i++
			break
		}
		if l&0xc0 == 0xc0 {
			if i+2 > len(p) {
				return "", false
			}
			i += 2
			break
		}
		i += 1 + l
	}
	// type(2), class(2), ttl(4), rdlength(2), number of names(1)
	if i+11 > len(p) || p[i] != 0x00 || p[i+1] != 0x21 {
		return "", false
	}
	i += 10
	count := int(p[i])
	i++
	for k := 0; k < count && i+18 <= len(p); k, i = k+1, i+18 {
		suffix := p[i+15]
		flags := binary.BigEndian.Uint16(p[i+16 : i+18])
		if suffix == 0x20 && flags&0x8000 == 0 {
			name := strings.TrimRight(string(p[i:i+15]), " \x00")
			if name != "" {
				return name, true
			}
		}
	}
	return "", false
}

// mdnsSMBQuery encodes a legacy-unicast DNS PTR query for _smb._tcp.local.
// with the QU (unicast response requested) bit set.
func mdnsSMBQuery() []byte {
	var q []byte
	q = append(q, 0x00, 0x00) // ID = 0 per RFC 6762 §18.1
	q = append(q, 0x00, 0x00) // Flags = standard query
	q = append(q, 0x00, 0x01) // QDCOUNT = 1
	q = append(q, 0x00, 0x00) // ANCOUNT = 0
	q = append(q, 0x00, 0x00) // NSCOUNT = 0
	q = append(q, 0x00, 0x00) // ARCOUNT = 0
	for _, label := range []string{"_smb", "_tcp", "local"} {
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	q = append(q, 0x00)       // root terminator
	q = append(q, 0x00, 0x0c) // QTYPE = PTR (12)
	q = append(q, 0x80, 0x01) // QCLASS = IN | QU (0x8001)
	return q
}

type mdnsMatch struct {
	addr netip.Addr
	name string
}

func parseMDNSSMBResponse(msg []byte, from netip.Addr) []mdnsMatch {
	if len(msg) < 12 {
		return nil
	}
	flags := binary.BigEndian.Uint16(msg[2:4])
	if flags&0x8000 == 0 { // ignore queries
		return nil
	}
	qdCount := int(binary.BigEndian.Uint16(msg[4:6]))
	anCount := int(binary.BigEndian.Uint16(msg[6:8]))
	nsCount := int(binary.BigEndian.Uint16(msg[8:10]))
	arCount := int(binary.BigEndian.Uint16(msg[10:12]))

	off := 12
	for range qdCount {
		var ok bool
		_, off, ok = decodeDNSName(msg, off)
		if !ok || off+4 > len(msg) {
			return nil
		}
		off += 4
	}

	var instances []string
	srvTargets := map[string]string{}
	aRecords := map[string]netip.Addr{}
	totalRR := anCount + nsCount + arCount
	for range totalRR {
		rrName, next, ok := decodeDNSName(msg, off)
		if !ok || next+10 > len(msg) {
			break
		}
		rrType := binary.BigEndian.Uint16(msg[next : next+2])
		rdLen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
		rdataOff := next + 10
		if rdataOff+rdLen > len(msg) {
			break
		}
		rrKey := strings.ToLower(rrName)
		switch rrType {
		case 12: // PTR
			if rrKey == mdnsServiceName {
				target, _, ok := decodeDNSName(msg, rdataOff)
				if ok && target != "" {
					instances = append(instances, target)
				}
			}
		case 33: // SRV (priority[2] weight[2] port[2] target)
			if rdLen > 6 {
				target, _, ok := decodeDNSName(msg, rdataOff+6)
				if ok && target != "" {
					srvTargets[rrKey] = strings.ToLower(target)
				}
			}
		case 1: // A (IPv4)
			if rdLen == 4 {
				addr := netip.AddrFrom4([4]byte(msg[rdataOff : rdataOff+4]))
				if _, exists := aRecords[rrKey]; !exists && addr.Is4() && !addr.IsUnspecified() {
					aRecords[rrKey] = addr
				}
			}
		}
		off = rdataOff + rdLen
	}

	var out []mdnsMatch
	for _, inst := range instances {
		label, ok := cutSuffixFold(inst, "."+mdnsServiceName)
		if !ok || label == "" {
			continue
		}
		addr := from
		if host, hasSRV := srvTargets[strings.ToLower(inst)]; hasSRV {
			if resolved, hasA := aRecords[host]; hasA {
				addr = resolved
			}
		}
		if addr.IsValid() && addr.Is4() && !addr.IsUnspecified() {
			out = append(out, mdnsMatch{addr: addr, name: unescapeDNSInstance(label)})
		}
	}
	return out
}

func decodeDNSName(msg []byte, off int) (name string, next int, ok bool) {
	if off < 0 || off >= len(msg) {
		return "", 0, false
	}
	var b strings.Builder
	cur := off
	jumped := false
	hops := 0
	for {
		if cur >= len(msg) {
			return "", 0, false
		}
		l := int(msg[cur])
		if l == 0 {
			if !jumped {
				next = cur + 1
			}
			return b.String(), next, true
		}
		if l&0xc0 == 0xc0 {
			if cur+1 >= len(msg) {
				return "", 0, false
			}
			hops++
			if hops > maxDNSHops {
				return "", 0, false
			}
			ptr := int(l&0x3f)<<8 | int(msg[cur+1])
			if ptr >= len(msg) {
				return "", 0, false
			}
			if !jumped {
				next = cur + 2
				jumped = true
			}
			cur = ptr
			continue
		}
		if l&0xc0 != 0 || cur+1+l > len(msg) {
			return "", 0, false
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.Write(msg[cur+1 : cur+1+l])
		cur += 1 + l
	}
}

func cutSuffixFold(s, suffix string) (string, bool) {
	if len(s) < len(suffix) {
		return "", false
	}
	if !strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return "", false
	}
	return s[:len(s)-len(suffix)], true
}

func unescapeDNSInstance(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
