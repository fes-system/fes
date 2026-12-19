// SPDX-License-Identifier: GPL-3.0-or-later

package sshd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/fes-system/fes/platform/embedded/tamago/psci"
	"github.com/fes-system/fes/platform/embedded/tamago/shell"
)

const (
	// DefaultPort is the standard SSH port.
	DefaultPort uint16 = 22
	// DefaultUsername is used when Provisioning or Config omits Username.
	DefaultUsername = "fes"
	// DefaultMaxSessions caps concurrent SSH connections so lneto's 8-conn pool is never starved.
	DefaultMaxSessions = 4
	// DefaultAuthTimeout bounds the SSH handshake and authentication phase.
	DefaultAuthTimeout = 30 * time.Second
	// DefaultIdleTimeout closes inactive connections after this duration.
	DefaultIdleTimeout = 15 * time.Minute
	// DefaultFailureDelay slows brute-force password guesses.
	DefaultFailureDelay = 250 * time.Millisecond
	// DefaultHostKeyPath stores the persisted Ed25519 host key on writable FAT32 storage.
	DefaultHostKeyPath = "FES/SSH_HOST.KEY"
	// ProvisioningPath is the optional owner configuration file read at boot.
	ProvisioningPath = "FES/SSH.JSON"
	// MaxProvisioningBytes bounds the size of FES/SSH.JSON.
	MaxProvisioningBytes = 8192
)

var (
	// ErrInvalidConfig indicates an invalid SSH configuration or provisioning file.
	ErrInvalidConfig = errors.New("sshd: invalid configuration")
	// ErrNoAuthConfigured is returned when neither password nor authorized keys are supplied.
	ErrNoAuthConfigured = errors.New("sshd: no authentication credentials configured")
	// ErrHardwareEntropyRequired is returned when hardware RNG is required but unavailable.
	ErrHardwareEntropyRequired = errors.New("sshd: hardware entropy required")
	// ErrServerRunning is returned when Start is called on an already running server.
	ErrServerRunning = errors.New("sshd: server already running")
	// ErrServerClosed is returned when operating on a stopped server.
	ErrServerClosed = errors.New("sshd: server closed")
)

// Provisioning is the owner-supplied SSH configuration loaded from FES/SSH.JSON.
type Provisioning struct {
	Port           uint16
	Username       string
	Password       string
	AuthorizedKeys []string
}

// ParseProvisioning parses FES/SSH.JSON strictly and returns value-free errors
// so secrets never appear in serial console logs.
func ParseProvisioning(raw []byte) (Provisioning, error) {
	if len(raw) == 0 || len(raw) > MaxProvisioningBytes {
		return Provisioning{}, ErrInvalidConfig
	}
	var cfg Provisioning
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return Provisioning{}, ErrInvalidConfig
	}
	seen := make(map[string]bool, 4)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return Provisioning{}, ErrInvalidConfig
		}
		seen[name] = true
		switch name {
		case "port":
			err = d.Decode(&cfg.Port)
		case "username":
			err = d.Decode(&cfg.Username)
		case "password":
			err = d.Decode(&cfg.Password)
		case "authorized_keys":
			err = d.Decode(&cfg.AuthorizedKeys)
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
	if _, err := d.Token(); err != io.EOF {
		return Provisioning{}, ErrInvalidConfig
	}
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	cfg.Username = strings.TrimSpace(cfg.Username)
	if cfg.Username == "" {
		cfg.Username = DefaultUsername
	}
	if strings.ContainsAny(cfg.Username, " \t\r\n:\x00") || len(cfg.Username) > 64 {
		return Provisioning{}, ErrInvalidConfig
	}
	if cfg.Password == "" && len(cfg.AuthorizedKeys) == 0 {
		return Provisioning{}, ErrNoAuthConfigured
	}
	for _, k := range cfg.AuthorizedKeys {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" {
			return Provisioning{}, ErrInvalidConfig
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed)); err != nil {
			return Provisioning{}, ErrInvalidConfig
		}
	}
	return cfg, nil
}

// EncodeProvisioning validates cfg and encodes it as FES/SSH.JSON bytes.
func EncodeProvisioning(cfg Provisioning) ([]byte, error) {
	type wireProvisioning struct {
		Port           uint16   `json:"port,omitempty"`
		Username       string   `json:"username,omitempty"`
		Password       string   `json:"password,omitempty"`
		AuthorizedKeys []string `json:"authorized_keys,omitempty"`
	}
	raw, err := json.MarshalIndent(wireProvisioning{
		Port:           cfg.Port,
		Username:       strings.TrimSpace(cfg.Username),
		Password:       cfg.Password,
		AuthorizedKeys: cfg.AuthorizedKeys,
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

// Config configures an SSH Server.
type Config struct {
	Port                 uint16
	Username             string
	Password             string
	AuthorizedKeys       []string
	HostSigner           ssh.Signer
	HostKeyPath          string
	Shell                shell.Config
	EntropySource        func() psci.EntropySource
	AllowFallbackEntropy bool
	MaxSessions          int
	AuthTimeout          time.Duration
	IdleTimeout          time.Duration
	FailureDelay         time.Duration
	OnError              func(error)
}
