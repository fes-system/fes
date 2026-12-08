// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/mdns"
)

const (
	// DefaultTokenPath is the runtime FAT32 path supplying the bearer token for
	// DE25-Nano agentapi builds without embedding secrets in ELF linker flags.
	DefaultTokenPath = "FES/AGENT.TOK"

	minBearerTokenBytes = 16
	maxBearerTokenBytes = 256
	maxTokenFileBytes   = maxBearerTokenBytes + 4
)

// StartupFlags captures raw build-time linker strings for opt-in DE25-Nano
// targethttp / mDNS / OTA startup in cmd/fpgaload.
type StartupFlags struct {
	Port                 string
	TargetID             string
	AllowUnauthenticated string
	MDNS                 string
	MDNSInstance         string
	MDNSHost             string
	OTA                  string
	Packages             string
}

// StartupSpec holds validated build-time startup configuration for agentapi.Service.
type StartupSpec struct {
	Port                 uint16
	TargetID             string
	AllowUnauthenticated bool
	MDNS                 bool
	MDNSInstance         string
	MDNSHost             string
	OTA                  bool
	Packages             bool
}

// ParseStartupFlags validates opt-in build-time linker strings for agentapi
// startup. When all fields are empty or whitespace, enabled=false is returned.
func ParseStartupFlags(flags StartupFlags) (StartupSpec, bool, error) {
	portRaw := strings.TrimSpace(flags.Port)
	targetID := strings.TrimSpace(flags.TargetID)
	allowUnauthRaw := strings.TrimSpace(flags.AllowUnauthenticated)
	mdnsRaw := strings.TrimSpace(flags.MDNS)
	instance := strings.TrimSpace(flags.MDNSInstance)
	host := strings.TrimSpace(flags.MDNSHost)
	otaRaw := strings.TrimSpace(flags.OTA)
	packagesRaw := strings.TrimSpace(flags.Packages)

	if portRaw == "" && targetID == "" && allowUnauthRaw == "" &&
		mdnsRaw == "" && instance == "" && host == "" && otaRaw == "" && packagesRaw == "" {
		return StartupSpec{}, false, nil
	}

	var spec StartupSpec
	var err error
	if spec.AllowUnauthenticated, err = parseBoolFlag("AllowUnauthenticated", allowUnauthRaw); err != nil {
		return StartupSpec{}, false, err
	}
	if spec.MDNS, err = parseBoolFlag("MDNS", mdnsRaw); err != nil {
		return StartupSpec{}, false, err
	}
	if spec.OTA, err = parseBoolFlag("OTA", otaRaw); err != nil {
		return StartupSpec{}, false, err
	}
	if spec.Packages, err = parseBoolFlag("Packages", packagesRaw); err != nil {
		return StartupSpec{}, false, err
	}

	if portRaw == "" {
		return StartupSpec{}, false, fmt.Errorf("%w: agent Port is required when agent flags are set", ErrInvalidConfig)
	}
	p, err := strconv.Atoi(portRaw)
	if err != nil || p < 1 || p > 65535 {
		return StartupSpec{}, false, fmt.Errorf("%w: invalid agent Port %q", ErrInvalidConfig, portRaw)
	}
	spec.Port = uint16(p)

	if targetID != "" {
		if !mdns.ValidID(targetID) {
			return StartupSpec{}, false, fmt.Errorf("%w: invalid agent TargetID %q (want lowercase UUID)", ErrInvalidConfig, targetID)
		}
		spec.TargetID = targetID
	}

	if spec.MDNS && spec.TargetID == "" {
		return StartupSpec{}, false, fmt.Errorf("%w: mDNS advertisement requires TargetID", ErrInvalidConfig)
	}
	if (instance != "" || host != "") && !spec.MDNS {
		return StartupSpec{}, false, fmt.Errorf("%w: MDNSInstance and MDNSHost require MDNS enabled", ErrInvalidConfig)
	}
	if instance != "" {
		if err := validateMDNSName("MDNSInstance", instance, 63); err != nil {
			return StartupSpec{}, false, err
		}
		spec.MDNSInstance = instance
	}
	if host != "" {
		if err := validateMDNSName("MDNSHost", host, 253); err != nil {
			return StartupSpec{}, false, err
		}
		spec.MDNSHost = host
	}

	return spec, true, nil
}

// ReadBearerToken loads a bounded, non-whitespace ASCII bearer token from
// runtime filesystem fsys without logging or echoing secret bytes in errors.
func ReadBearerToken(fsys fs.FS, path string) (string, error) {
	if fsys == nil {
		return "", fmt.Errorf("%w: filesystem required for bearer token", ErrInvalidConfig)
	}
	if !fs.ValidPath(path) || path == "." {
		return "", fmt.Errorf("%w: invalid bearer token path %q", ErrInvalidConfig, path)
	}
	f, err := fsys.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: open bearer token %q: %v", ErrInvalidConfig, path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: stat bearer token %q: %v", ErrInvalidConfig, path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: bearer token %q is not a regular file", ErrInvalidConfig, path)
	}
	if info.Size() <= 0 || info.Size() > maxTokenFileBytes {
		return "", fmt.Errorf("%w: bearer token %q size %d out of bounds (max %d)", ErrInvalidConfig, path, info.Size(), maxTokenFileBytes)
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: read bearer token %q: %v", ErrInvalidConfig, path, err)
	}
	if len(raw) > maxTokenFileBytes {
		return "", fmt.Errorf("%w: bearer token %q exceeds %d bytes", ErrInvalidConfig, path, maxTokenFileBytes)
	}

	tok := strings.TrimRight(string(raw), "\r\n")
	if len(tok) < minBearerTokenBytes || len(tok) > maxBearerTokenBytes {
		return "", fmt.Errorf("%w: bearer token length %d outside [%d,%d]", ErrInvalidConfig, len(tok), minBearerTokenBytes, maxBearerTokenBytes)
	}
	if !isPrintableTokenASCII(tok) {
		return "", fmt.Errorf("%w: bearer token must be printable non-whitespace ASCII", ErrInvalidConfig)
	}
	return tok, nil
}

func parseBoolFlag(name, raw string) (bool, error) {
	switch raw {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%w: invalid %s flag %q", ErrInvalidConfig, name, raw)
	}
}

func validateMDNSName(field, v string, maxLen int) error {
	if len(v) > maxLen {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidConfig, field, maxLen)
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c < 0x21 || c > 0x7e || c == '\'' || c == '"' || c == '\\' {
			return fmt.Errorf("%w: %s must be printable non-whitespace ASCII without quotes or backslashes", ErrInvalidConfig, field)
		}
	}
	return nil
}

func isPrintableTokenASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}
