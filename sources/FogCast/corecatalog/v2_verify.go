package corecatalog

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const indexV2SignatureDomain = "FES-CATALOG-V2\n"

// ErrSignatureInvalid indicates a missing, malformed, or failing Ed25519 signature.
var ErrSignatureInvalid = errors.New("catalog v2: signature verification failed")

// SignIndexV2 validates and canonicalizes a Catalog v2 JSON document and signs
// it under the FES-CATALOG-V2 domain with priv, returning base64.
func SignIndexV2(rawIndex []byte, priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("catalog v2: invalid ed25519 private key")
	}
	if _, err := DecodeIndexV2(rawIndex); err != nil {
		return "", err
	}
	canonical, err := CanonicalizeIndexV2(rawIndex)
	if err != nil {
		return "", err
	}
	msg := make([]byte, len(indexV2SignatureDomain)+len(canonical))
	copy(msg, indexV2SignatureDomain)
	copy(msg[len(indexV2SignatureDomain):], canonical)
	sig := ed25519.Sign(priv, msg)
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyIndexV2 checks the detached base64 Ed25519 signature over the canonical
// form of rawIndex and returns the strictly validated IndexV2.
func VerifyIndexV2(rawIndex []byte, sigBase64 string, pub ed25519.PublicKey) (IndexV2, error) {
	if len(pub) != ed25519.PublicKeySize {
		return IndexV2{}, errors.New("catalog v2: invalid ed25519 public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigBase64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return IndexV2{}, fmt.Errorf("%w: invalid signature encoding", ErrSignatureInvalid)
	}
	idx, err := DecodeIndexV2(rawIndex)
	if err != nil {
		return IndexV2{}, err
	}
	canonical, err := CanonicalizeIndexV2(rawIndex)
	if err != nil {
		return IndexV2{}, err
	}
	msg := make([]byte, len(indexV2SignatureDomain)+len(canonical))
	copy(msg, indexV2SignatureDomain)
	copy(msg[len(indexV2SignatureDomain):], canonical)
	if !ed25519.Verify(pub, msg, sig) {
		return IndexV2{}, ErrSignatureInvalid
	}
	return idx, nil
}
