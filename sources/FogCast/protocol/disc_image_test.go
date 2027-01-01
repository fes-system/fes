package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestDiscHashLeavesOutBootROMs(t *testing.T) {
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	const prefix = "FESBOOT1\x02\x00\x00\x00" + "\x06\x00\x00\x00\x03\x00\x00\x00" + "\x06\x00\x00\x00\x02\x00\x00\x00" + "abcde"
	for stream, disc := range map[string]string{
		prefix + "FESMCD1\x00disc":         "FESMCD1\x00disc",
		"FESPSX1\x00disc":                  "FESPSX1\x00disc",
		"FES":                              "FES",
		"":                                 "",
		"FESBOOT1\xff\xff\xff\xffrest":     "FESBOOT1\xff\xff\xff\xffrest",
		"FESBOOT1\x01\x00\x00\x00\x00\x00": "FESBOOT1\x01\x00\x00\x00\x00\x00",
	} {
		for _, step := range []int{1, 7, len(stream) + 1} {
			h := NewDiscHash()
			for rest := []byte(stream); len(rest) != 0; {
				n, err := h.Write(rest[:min(step, len(rest))])
				if err != nil {
					t.Fatal(err)
				}
				rest = rest[n:]
			}
			if got := h.Digest(); got != sum(disc) {
				t.Errorf("%q in steps of %d: %s", stream, step, got)
			}
		}
	}
}
