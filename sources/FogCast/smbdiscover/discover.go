// Package smbdiscover finds file servers on the local network, so a person
// can pick a network share for their games instead of typing its address.
//
// Find asks two ways at once and merges the answers by address: mDNS for
// "_smb._tcp" (Macs, Linux Samba with Avahi, most NAS boxes) and a NetBIOS
// node status broadcast (Windows with NetBIOS over TCP/IP, Samba's nmbd).
// Shares lists a server's disk shares.
package smbdiscover

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/mdns"
	"github.com/hirochachacha/go-smb2"
)

// A Server is a file server that answered. Address is its IPv4 address;
// Name is the name it gave, or "" when it gave none.
type Server struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Via     []string `json:"via"`
}

// Find asks the network for file servers for up to wait and returns those
// that answered, by name. A way that can't ask (no multicast route, say)
// adds nothing.
func Find(ctx context.Context, wait time.Duration) []Server {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var mu sync.Mutex
	found := map[string]*Server{}
	add := func(address, name, via string) {
		if net.ParseIP(address).To4() == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		s := found[address]
		if s == nil {
			s = &Server{Address: address}
			found[address] = s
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
	go func() { defer wg.Done(); findMDNS(ctx, wait, add) }()
	go func() { defer wg.Done(); findNetBIOS(ctx, add) }()
	wg.Wait()
	out := make([]Server, 0, len(found))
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

func findMDNS(ctx context.Context, wait time.Duration, add func(address, name, via string)) {
	entries := make(chan *mdns.ServiceEntry, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range entries {
			// The client hands over every record it hears, not only
			// answers for SMB: printers and AirPlay receivers too.
			name, ok := strings.CutSuffix(e.Name, "._smb._tcp.local.")
			if ok && name != "" && e.AddrV4 != nil {
				add(e.AddrV4.String(), unescapeInstance(name), "mdns")
			}
		}
	}()
	params := mdns.DefaultParams("_smb._tcp")
	params.Entries = entries
	params.Timeout = wait
	params.DisableIPv6 = true
	params.Logger = log.New(io.Discard, "", 0)
	_ = mdns.QueryContext(ctx, params)
	close(entries)
	<-done
}

// unescapeInstance undoes DNS-SD escaping ("Deano\'s\ Mac" -> "Deano's Mac").
func unescapeInstance(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func findNetBIOS(ctx context.Context, add func(address, name, via string)) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	query := nodeStatusQuery(0x4645)
	for _, b := range broadcastAddresses() {
		_, _ = conn.WriteToUDP(query, &net.UDPAddr{IP: b, Port: 137})
	}
	buf := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if name, ok := parseNodeStatus(buf[:n], 0x4645); ok {
			add(from.IP.String(), name, "netbios")
		}
	}
}

// broadcastAddresses are the IPv4 broadcast addresses of the up, non-loopback
// interfaces.
func broadcastAddresses() []net.IP {
	var out []net.IP
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || len(ipnet.Mask) != net.IPv4len {
				continue
			}
			b := make(net.IP, net.IPv4len)
			for i := range b {
				b[i] = ip4[i] | ^ipnet.Mask[i]
			}
			out = append(out, b)
		}
	}
	return out
}

// nodeStatusQuery is a NetBIOS NBSTAT query for the wildcard name "*", sent
// as a broadcast (RFC 1002 4.2.17).
func nodeStatusQuery(id uint16) []byte {
	q := []byte{byte(id >> 8), byte(id), 0x00, 0x10, 0, 1, 0, 0, 0, 0, 0, 0, 0x20}
	name := [16]byte{'*'}
	for _, c := range name {
		q = append(q, 'A'+c>>4, 'A'+c&0x0f)
	}
	return append(q, 0x00, 0x00, 0x21, 0x00, 0x01)
}

// parseNodeStatus reads a node status answer and returns the unique name
// the server offers its file service under (suffix 0x20).
func parseNodeStatus(p []byte, id uint16) (string, bool) {
	if len(p) < 12 || p[0] != byte(id>>8) || p[1] != byte(id) || p[2]&0x80 == 0 {
		return "", false
	}
	i := 12
	// The answer's name: labels, or a pointer.
	for i < len(p) {
		l := int(p[i])
		if l == 0 {
			i++
			break
		}
		if l&0xc0 == 0xc0 {
			i += 2
			break
		}
		i += 1 + l
	}
	// type, class, ttl, rdlength, number of names
	if i+11 > len(p) || p[i] != 0x00 || p[i+1] != 0x21 {
		return "", false
	}
	i += 10
	count := int(p[i])
	i++
	for k := 0; k < count && i+18 <= len(p); k, i = k+1, i+18 {
		suffix, flags := p[i+15], uint16(p[i+16])<<8|uint16(p[i+17])
		if suffix == 0x20 && flags&0x8000 == 0 {
			return strings.TrimRight(string(p[i:i+15]), " \x00"), true
		}
	}
	return "", false
}

// ErrShares is a server that would not list its shares for that account.
var ErrShares = errors.New("that server did not list its shares for this name and password")

// Shares lists a server's disk shares (not IPC$, printers or the hidden
// admin shares ending in $). An empty user is the guest account.
func Shares(ctx context.Context, address, user, password, domain string) ([]string, error) {
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(strings.Trim(address, "[]"), "445")
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, errors.New("that server is not answering")
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	if user == "" {
		user = "guest"
	}
	session, err := (&smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: user, Password: password, Domain: domain}}).DialContext(ctx, conn)
	if err != nil {
		return nil, ErrShares
	}
	defer session.Logoff()
	names, err := session.WithContext(ctx).ListSharenames()
	if err != nil {
		return nil, ErrShares
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" || strings.HasSuffix(n, "$") || !diskShare(ctx, session, n) {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

// diskShare reports whether name is a folder share. The share list carries
// each share's type but go-smb2 drops it, so this opens the share and asks
// for its root: a printer or a named pipe has no folder. A folder this
// account may not read still counts, since another account may.
func diskShare(ctx context.Context, session *smb2.Session, name string) bool {
	share, err := session.WithContext(ctx).Mount(name)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	defer share.Umount()
	info, err := share.Stat("")
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	return info.IsDir()
}
