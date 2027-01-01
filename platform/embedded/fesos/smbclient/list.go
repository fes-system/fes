// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/hirochachacha/go-smb2"
)

// ListSharesRequest describes an SMB2 share-enumeration request.
type ListSharesRequest struct {
	Address  string
	Username string
	Password string
	Domain   string
}

// ParseServerAddress parses a bare host, host:port, smb://host[:port], or
// \\host[:port] address and returns the normalized host and TCP port.
func ParseServerAddress(raw string) (host string, port uint16, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, invalidConfig("server address is required")
	}
	if hasControlChars(s) {
		return "", 0, invalidConfig("server address contains control characters")
	}
	if strings.HasPrefix(strings.ToLower(s), "smb://") {
		s = s[len("smb://"):]
	}
	s = strings.TrimLeft(s, `\/`)
	s = strings.TrimRight(s, `\/`)
	if s == "" || strings.ContainsAny(s, `/\ 	`) {
		return "", 0, invalidConfig("invalid server address %q", raw)
	}
	port = DefaultPort
	if h, pStr, splitErr := net.SplitHostPort(s); splitErr == nil {
		host = strings.TrimSpace(h)
		pVal, pErr := strconv.Atoi(pStr)
		if pErr != nil || pVal <= 0 || pVal > 65535 {
			return "", 0, invalidConfig("invalid port %q", pStr)
		}
		port = uint16(pVal)
	} else {
		host = strings.Trim(s, "[]")
	}
	if host == "" || strings.ContainsAny(host, " \t") {
		return "", 0, invalidConfig("invalid server address %q", raw)
	}
	return host, port, nil
}

// ListShares connects to an SMB2/SMB3 server and returns its sorted exported
// disk share names without disturbing any mounted /smb0 session.
func (m *Manager) ListShares(ctx context.Context, req ListSharesRequest) ([]string, error) {
	if m == nil {
		return nil, errors.New("smbclient: manager unavailable")
	}
	host, port, err := ParseServerAddress(req.Address)
	if err != nil {
		return nil, err
	}
	user := strings.TrimSpace(req.Username)
	domain := strings.TrimSpace(req.Domain)
	if hasControlChars(user) || hasControlChars(domain) || hasControlChars(req.Password) {
		return nil, invalidConfig("credentials must not contain control characters")
	}
	if len(user) > 128 || len(domain) > 128 || len(req.Password) > 256 {
		return nil, invalidConfig("credential field exceeds maximum length")
	}
	norm := ListSharesRequest{
		Address:  req.Address,
		Username: user,
		Password: req.Password,
		Domain:   domain,
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if m.cfg.ListShares != nil {
		return m.cfg.ListShares(ctx, norm, host, port)
	}
	if m.cfg.DialTCP == nil {
		return nil, errors.New("smbclient: network unavailable")
	}
	dialCtx, cancel := context.WithTimeout(ctx, m.cfg.DialTimeout)
	defer cancel()

	addr, err := m.resolveIPv4(dialCtx, host, port)
	if err != nil {
		return nil, err
	}
	conn, err := m.cfg.DialTCP(dialCtx, addr)
	if err != nil {
		return nil, fmt.Errorf("smbclient: connect %s: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if user == "" {
		user = "guest"
	}
	dialer := &smb2.Dialer{
		Initiator: &smb2.NTLMInitiator{
			User:     user,
			Password: norm.Password,
			Domain:   norm.Domain,
		},
	}
	session, err := dialer.DialContext(ctx, conn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smbclient: SMB login failed: %w", err)
	}
	defer func() {
		// Close transport first so teardown never stalls on an unresponsive NAS.
		_ = conn.Close()
		_ = session.Logoff()
	}()
	names, err := session.WithContext(ctx).ListSharenames()
	if err != nil {
		return nil, fmt.Errorf("smbclient: list shares failed: %w", err)
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" || strings.HasSuffix(n, "$") || !isDiskShare(ctx, session, n) {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

// isDiskShare checks whether name is a folder share by mounting it and statting
// its root; printers and named pipes are excluded while permission-denied
// folders are kept since another account may access them.
func isDiskShare(ctx context.Context, session *smb2.Session, name string) bool {
	share, err := session.WithContext(ctx).Mount(name)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	defer func() { _ = share.Umount() }()
	info, err := share.Stat("")
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	return info.IsDir()
}
