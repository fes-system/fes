// SPDX-License-Identifier: GPL-3.0-or-later

// Package smbclient mounts a single SMB2/SMB3 NAS share at /smb0 over FesOS's
// lneto TCP stack and exposes it as a shell.FS.
package smbclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"strconv"
	"strings"
)

const (
	// ConfigPath stores optional saved SMB share settings on the boot FAT volume.
	ConfigPath = "FES/SMB.JSON"
	// MaxConfigBytes bounds FES/SMB.JSON reads.
	MaxConfigBytes = 2048
	// DefaultPort is the standard SMB2/SMB3 TCP port.
	DefaultPort uint16 = 445
)

// ErrInvalidConfig indicates malformed or unsafe SMB share configuration.
var ErrInvalidConfig = errors.New("smbclient: invalid config")

// ShareConfig describes one SMB2/SMB3 share connection and optional persistence flags.
type ShareConfig struct {
	Share     string `json:"share"`
	Username  string `json:"username,omitempty"`
	Domain    string `json:"domain,omitempty"`
	Password  string `json:"password,omitempty"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	AutoMount bool   `json:"auto_mount,omitempty"`
}

func invalidConfig(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ParseShareURL parses //host[:port]/share, smb://host[:port]/share, or
// \\host[:port]\share and returns host, port, share name, and canonical URL.
func ParseShareURL(raw string) (host string, port uint16, share string, canonical string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, "", "", invalidConfig("share URL is required")
	}
	if hasControlChars(s) {
		return "", 0, "", "", invalidConfig("share URL contains control characters")
	}
	switch {
	case strings.HasPrefix(strings.ToLower(s), "smb://"):
		s = s[len("smb://"):]
	case strings.HasPrefix(s, "//"):
		s = s[2:]
	case strings.HasPrefix(s, `\\`):
		s = s[2:]
	default:
		return "", 0, "", "", invalidConfig("share must start with //, smb://, or \\\\")
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	parts := strings.Split(s, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", 0, "", "", invalidConfig("share must be //host[:port]/share with no subpath")
	}
	hostPort := strings.TrimSpace(parts[0])
	share = strings.TrimSpace(parts[1])
	if share == "." || share == ".." || strings.ContainsAny(share, `\/:`) {
		return "", 0, "", "", invalidConfig("invalid share name %q", share)
	}

	port = DefaultPort
	if h, pStr, splitErr := net.SplitHostPort(hostPort); splitErr == nil {
		host = strings.TrimSpace(h)
		pVal, pErr := strconv.Atoi(pStr)
		if pErr != nil || pVal <= 0 || pVal > 65535 {
			return "", 0, "", "", invalidConfig("invalid port %q", pStr)
		}
		port = uint16(pVal)
	} else {
		host = strings.Trim(hostPort, "[]")
	}
	if host == "" || strings.ContainsAny(host, " \t") {
		return "", 0, "", "", invalidConfig("invalid host %q", hostPort)
	}

	if port == DefaultPort {
		canonical = fmt.Sprintf("//%s/%s", host, share)
	} else {
		canonical = fmt.Sprintf("//%s:%d/%s", host, port, share)
	}
	return host, port, share, canonical, nil
}

// ValidateConfig normalizes and validates cfg.
func ValidateConfig(cfg ShareConfig) (ShareConfig, error) {
	_, _, _, canonical, err := ParseShareURL(cfg.Share)
	if err != nil {
		return ShareConfig{}, err
	}
	user := strings.TrimSpace(cfg.Username)
	domain := strings.TrimSpace(cfg.Domain)
	if hasControlChars(user) || hasControlChars(domain) || hasControlChars(cfg.Password) {
		return ShareConfig{}, invalidConfig("credentials must not contain control characters")
	}
	if len(user) > 128 || len(domain) > 128 || len(cfg.Password) > 256 {
		return ShareConfig{}, invalidConfig("credential field exceeds maximum length")
	}
	return ShareConfig{
		Share:     canonical,
		Username:  user,
		Domain:    domain,
		Password:  cfg.Password,
		ReadOnly:  cfg.ReadOnly,
		AutoMount: cfg.AutoMount,
	}, nil
}

// EncodeConfig validates and encodes cfg as indented JSON for FES/SMB.JSON.
func EncodeConfig(cfg ShareConfig) ([]byte, error) {
	norm, err := ValidateConfig(cfg)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > MaxConfigBytes {
		return nil, invalidConfig("config exceeds %d bytes", MaxConfigBytes)
	}
	return data, nil
}

// LoadConfig reads and validates FES/SMB.JSON from fsys.
// When the file does not exist, it returns (zero, false, nil).
func LoadConfig(fsys fs.FS) (ShareConfig, bool, error) {
	if fsys == nil {
		return ShareConfig{}, false, nil
	}
	f, err := fsys.Open(ConfigPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ShareConfig{}, false, nil
		}
		return ShareConfig{}, false, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, MaxConfigBytes+1))
	if err != nil {
		return ShareConfig{}, false, err
	}
	if len(raw) > MaxConfigBytes {
		return ShareConfig{}, false, invalidConfig("%s exceeds %d bytes", ConfigPath, MaxConfigBytes)
	}
	var cfg ShareConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return ShareConfig{}, false, invalidConfig("%s: %v", ConfigPath, err)
	}
	norm, err := ValidateConfig(cfg)
	if err != nil {
		return ShareConfig{}, false, err
	}
	return norm, true, nil
}
