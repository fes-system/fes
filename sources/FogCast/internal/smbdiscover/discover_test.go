package smbdiscover

import (
	"bytes"
	"testing"
)

func TestNodeStatusQueryAsksForTheWildcardName(t *testing.T) {
	q := nodeStatusQuery(0x1234)
	if len(q) != 12+34+4 || q[0] != 0x12 || q[1] != 0x34 || q[3]&0x10 == 0 {
		t.Fatalf("query header % x", q[:12])
	}
	// "*" then fifteen NULs, first-level encoded.
	if want := append([]byte{0x20, 'C', 'K'}, bytes.Repeat([]byte("AA"), 15)...); !bytes.Equal(q[12:45], want) {
		t.Fatalf("encoded name %q", q[12:45])
	}
	if !bytes.Equal(q[45:], []byte{0x00, 0x00, 0x21, 0x00, 0x01}) {
		t.Fatalf("question tail % x", q[45:])
	}
}

func TestParseNodeStatusPicksTheFileServerName(t *testing.T) {
	name := func(s string, suffix byte, flags uint16) []byte {
		b := make([]byte, 18)
		copy(b, s+"               ")
		b[15], b[16], b[17] = suffix, byte(flags>>8), byte(flags)
		return b
	}
	p := []byte{0x12, 0x34, 0x84, 0x00, 0, 0, 0, 1, 0, 0, 0, 0}
	p = append(p, nodeStatusQuery(0)[12:46]...) // answer name
	p = append(p, 0x00, 0x21, 0x00, 0x01, 0, 0, 0, 0, 0, 0x41, 3)
	p = append(p, name("WORKGROUP", 0x00, 0x8400)...)
	p = append(p, name("DEANO-CLAWZ", 0x00, 0x0400)...)
	p = append(p, name("DEANO-CLAWZ", 0x20, 0x0400)...)
	got, ok := parseNodeStatus(p, 0x1234)
	if !ok || got != "DEANO-CLAWZ" {
		t.Fatalf("name = %q, %v", got, ok)
	}
	if _, ok := parseNodeStatus(p, 0x9999); ok {
		t.Fatal("answer to another query accepted")
	}
	if _, ok := parseNodeStatus(p[:20], 0x1234); ok {
		t.Fatal("short answer accepted")
	}
	noServer := append([]byte(nil), p[:len(p)-18]...)
	noServer[len(noServer)-37] = 2
	if _, ok := parseNodeStatus(noServer, 0x1234); ok {
		t.Fatal("a machine with no file service named")
	}
}

func TestUnescapeInstance(t *testing.T) {
	if got := unescapeInstance(`Deano\'s\ Mac`); got != "Deano's Mac" {
		t.Fatalf("got %q", got)
	}
}
