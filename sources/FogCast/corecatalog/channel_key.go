package corecatalog

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// A channel key certificate lets a source's pinned root key delegate one
// channel to a separate online signing key (ADR 0010: the farm signs nightly
// with its own key, and kits accept that key for nightly only). The
// certificate and its detached signature sit beside the channel's index.
const (
	ChannelKeyFile       = "channel-key.json"
	ChannelKeySigFile    = "channel-key.json.sig"
	ChannelKeyFormat     = "fes-catalog-channel-key"
	maxChannelKeyBytes   = 4096
	channelKeySigDomain  = "FES-CATALOG-CHANNEL-KEY-V1\n"
	channelKeyFormatVers = 1
)

// ChannelKeyV1 is a root-signed statement that PublicKeyHex signs SourceID's
// Channel index. A higher Serial replaces a lower one; kits refuse a serial
// below the highest they have accepted, so rotation retires the old key.
type ChannelKeyV1 struct {
	Format       string `json:"format"`
	Version      int    `json:"version"`
	SourceID     string `json:"source_id"`
	Channel      string `json:"channel"`
	Serial       int64  `json:"serial"`
	PublicKeyHex string `json:"public_key_hex"`
	IssuedAt     string `json:"issued_at"`
}

// PublicKey returns the delegated Ed25519 key.
func (c ChannelKeyV1) PublicKey() ed25519.PublicKey {
	raw, _ := hex.DecodeString(c.PublicKeyHex)
	return ed25519.PublicKey(raw)
}

// DecodeChannelKey strictly decodes and validates a channel key certificate.
func DecodeChannelKey(raw []byte) (ChannelKeyV1, error) {
	if len(raw) == 0 || len(raw) > maxChannelKeyBytes || !utf8.Valid(raw) {
		return ChannelKeyV1{}, errors.New("catalog v2: channel key must be bounded valid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var c ChannelKeyV1
	if err := d.Decode(&c); err != nil {
		return ChannelKeyV1{}, fmt.Errorf("catalog v2: channel key: %w", err)
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return ChannelKeyV1{}, errors.New("catalog v2: trailing channel key data")
	}
	if c.Format != ChannelKeyFormat || c.Version != channelKeyFormatVers {
		return ChannelKeyV1{}, errors.New("catalog v2: unsupported channel key format")
	}
	if !name.MatchString(c.SourceID) {
		return ChannelKeyV1{}, errors.New("catalog v2: invalid channel key source id")
	}
	switch c.Channel {
	case "stable", "experimental", "nightly":
	default:
		return ChannelKeyV1{}, fmt.Errorf("catalog v2: invalid channel key channel %q", c.Channel)
	}
	if c.Serial < 1 {
		return ChannelKeyV1{}, errors.New("catalog v2: channel key serial must be positive")
	}
	key, err := hex.DecodeString(c.PublicKeyHex)
	if err != nil || len(key) != ed25519.PublicKeySize || c.PublicKeyHex != strings.ToLower(c.PublicKeyHex) {
		return ChannelKeyV1{}, errors.New("catalog v2: invalid channel key public key")
	}
	if _, err := time.Parse(time.RFC3339, c.IssuedAt); err != nil {
		return ChannelKeyV1{}, errors.New("catalog v2: invalid channel key issued_at")
	}
	return c, nil
}

// SignChannelKey validates raw and signs its exact bytes with the root key.
func SignChannelKey(raw []byte, root ed25519.PrivateKey) (string, error) {
	if len(root) != ed25519.PrivateKeySize {
		return "", errors.New("catalog v2: invalid ed25519 private key")
	}
	if _, err := DecodeChannelKey(raw); err != nil {
		return "", err
	}
	sig := ed25519.Sign(root, channelKeyMessage(raw))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyChannelKey checks the root signature over raw and that the
// certificate names sourceID and channel.
func VerifyChannelKey(raw []byte, sigBase64 string, root ed25519.PublicKey, sourceID, channel string) (ChannelKeyV1, error) {
	if len(root) != ed25519.PublicKeySize {
		return ChannelKeyV1{}, errors.New("catalog v2: invalid ed25519 public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigBase64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ChannelKeyV1{}, fmt.Errorf("%w: invalid channel key signature encoding", ErrSignatureInvalid)
	}
	c, err := DecodeChannelKey(raw)
	if err != nil {
		return ChannelKeyV1{}, err
	}
	if !ed25519.Verify(root, channelKeyMessage(raw), sig) {
		return ChannelKeyV1{}, fmt.Errorf("%w: channel key", ErrSignatureInvalid)
	}
	if c.SourceID != sourceID || c.Channel != channel {
		return ChannelKeyV1{}, fmt.Errorf("catalog v2: channel key is for %s/%s, not %s/%s", c.SourceID, c.Channel, sourceID, channel)
	}
	if bytes.Equal(c.PublicKey(), root) {
		return ChannelKeyV1{}, errors.New("catalog v2: channel key must differ from the root key")
	}
	return c, nil
}

func channelKeyMessage(raw []byte) []byte {
	msg := make([]byte, 0, len(channelKeySigDomain)+len(raw))
	msg = append(msg, channelKeySigDomain...)
	return append(msg, raw...)
}
