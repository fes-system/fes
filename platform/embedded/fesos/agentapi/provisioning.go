// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/fes-system/fes/platform/embedded/fesos/mdns"
	"github.com/fes-system/fes/sources/software/targethttp"
)

// ProvisioningPath contains the target identity and bearer configured by the
// device owner. A game or install catalog cannot supply this record.
const (
	ProvisioningPath     = "FES/AGENT.JSN"
	LinuxAgentConfigPath = "fogcast/agent.toml"
	LinuxTargetIDPath    = "fogcast/target-id"
	DefaultAgentPort     = uint16(8182)
	MaxProvisioningBytes = 8192
	MaxLinuxConfigBytes  = 8192
)

type Provisioning struct {
	TargetID string
	Token    string
	Port     uint16
}

// ParseProvisioning deliberately returns a value-free error. Decoder errors can
// contain fragments of the bearer and the boot console is visible locally.
func ParseProvisioning(raw []byte) (Provisioning, error) {
	var cfg Provisioning
	if len(raw) > MaxProvisioningBytes {
		return Provisioning{}, ErrInvalidConfig
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return Provisioning{}, ErrInvalidConfig
	}
	seen := make(map[string]bool, 3)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return Provisioning{}, ErrInvalidConfig
		}
		seen[name] = true
		switch name {
		case "target_id":
			err = d.Decode(&cfg.TargetID)
		case "token":
			err = d.Decode(&cfg.Token)
		case "port":
			err = d.Decode(&cfg.Port)
		default:
			return Provisioning{}, ErrInvalidConfig
		}
		if err != nil {
			return Provisioning{}, ErrInvalidConfig
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return Provisioning{}, ErrInvalidConfig
	}
	if _, err := d.Token(); err != io.EOF || !mdns.ValidID(cfg.TargetID) ||
		cfg.Port == 0 || !targethttp.ValidBearerToken(cfg.Token) {
		return Provisioning{}, ErrInvalidConfig
	}
	return cfg, nil
}

// EncodeProvisioning validates cfg and encodes deterministic indented JSON for
// FES/AGENT.JSN, round-trip checked with ParseProvisioning.
func EncodeProvisioning(cfg Provisioning) ([]byte, error) {
	if !mdns.ValidID(cfg.TargetID) || cfg.Port == 0 || !targethttp.ValidBearerToken(cfg.Token) {
		return nil, ErrInvalidConfig
	}
	type wireProvisioning struct {
		TargetID string `json:"target_id"`
		Token    string `json:"token"`
		Port     uint16 `json:"port"`
	}
	raw, err := json.MarshalIndent(wireProvisioning{
		TargetID: cfg.TargetID,
		Token:    cfg.Token,
		Port:     cfg.Port,
	}, "", "  ")
	if err != nil {
		return nil, ErrInvalidConfig
	}
	raw = append(raw, '\n')
	if _, err := ParseProvisioning(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ParseLinuxProvisioning extracts optional target_id and bearer token from
// Linux's fogcast/agent.toml and fogcast/target-id files. Errors are value-free
// so bearer fragments never reach the serial console.
func ParseLinuxProvisioning(agentTOML, targetIDFile []byte) (targetID, token string, err error) {
	if len(agentTOML) > MaxLinuxConfigBytes || len(targetIDFile) > MaxLinuxConfigBytes {
		return "", "", ErrInvalidConfig
	}
	var tomlTargetID string
	for _, rawLine := range strings.Split(string(agentTOML), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key != "token" && key != "target_id" {
			continue
		}
		parsed, ok := parseTOMLStringValue(strings.TrimSpace(val))
		if !ok {
			return "", "", ErrInvalidConfig
		}
		switch key {
		case "token":
			if token != "" {
				return "", "", ErrInvalidConfig
			}
			token = parsed
		case "target_id":
			if tomlTargetID != "" {
				return "", "", ErrInvalidConfig
			}
			tomlTargetID = parsed
		}
	}
	if tomlTargetID != "" {
		targetID = tomlTargetID
	} else if trimmed := strings.TrimSpace(string(targetIDFile)); trimmed != "" {
		targetID = trimmed
	}
	if token != "" && !targethttp.ValidBearerToken(token) {
		return "", "", ErrInvalidConfig
	}
	if targetID != "" && !mdns.ValidID(targetID) {
		return "", "", ErrInvalidConfig
	}
	return targetID, token, nil
}

func parseTOMLStringValue(val string) (string, bool) {
	if len(val) < 2 {
		return "", false
	}
	quote := val[0]
	if quote != '"' && quote != '\'' {
		return "", false
	}
	end := -1
	escaped := false
	for i := 1; i < len(val); i++ {
		ch := val[i]
		if quote == '"' && escaped {
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			escaped = true
			continue
		}
		if ch == quote {
			end = i
			break
		}
	}
	if end < 0 {
		return "", false
	}
	rest := strings.TrimSpace(val[end+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return "", false
	}
	if quote == '\'' {
		return val[1:end], true
	}
	unquoted, err := strconv.Unquote(val[:end+1])
	if err != nil {
		return "", false
	}
	return unquoted, true
}

// GenerateProvisioning builds a complete Provisioning record, preserving any
// valid existingTargetID / existingToken and minting missing values from
// randReader. Always returns DefaultAgentPort (8182).
func GenerateProvisioning(randReader io.Reader, existingTargetID, existingToken string) (Provisioning, error) {
	cfg := Provisioning{
		TargetID: existingTargetID,
		Token:    existingToken,
		Port:     DefaultAgentPort,
	}
	if cfg.TargetID == "" {
		if randReader == nil {
			return Provisioning{}, ErrInvalidConfig
		}
		id, err := uuid.NewRandomFromReader(randReader)
		if err != nil {
			return Provisioning{}, err
		}
		cfg.TargetID = id.String()
	}
	if cfg.Token == "" {
		if randReader == nil {
			return Provisioning{}, ErrInvalidConfig
		}
		secret := make([]byte, 32)
		if _, err := io.ReadFull(randReader, secret); err != nil {
			return Provisioning{}, err
		}
		cfg.Token = hex.EncodeToString(secret)
	}
	if !mdns.ValidID(cfg.TargetID) || !targethttp.ValidBearerToken(cfg.Token) {
		return Provisioning{}, ErrInvalidConfig
	}
	return cfg, nil
}
