package flashsetup

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

const setupName = "fes-setup.local"

var boardAddress = net.IPv4(192, 168, 1, 9).To4()

type asked struct {
	name        string
	kind, class uint16
}

func question(questions ...asked) []byte {
	q := []byte{7, 9, 0, 0, 0, byte(len(questions)), 0, 0, 0, 0, 0, 0}
	for _, one := range questions {
		q = append(q, encodeName(one.name)...)
		q = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(q, one.kind), one.class)
	}
	return q
}

type parsed struct {
	kind, class uint16
	life        uint32
	data        []byte
}

// records reads a whole reply, checks each record's name and that nothing follows.
func records(t *testing.T, packet []byte) (questions int, answers, additional []parsed) {
	t.Helper()
	count := func(at int) int { return int(binary.BigEndian.Uint16(packet[at:])) }
	at := 12
	for range count(4) {
		_, next := readName(packet, at)
		at = next + 4
	}
	for i := range count(6) + count(8) + count(10) {
		name, next := readName(packet, at)
		if name != setupName {
			t.Fatalf("record %d is for %q", i, name)
		}
		size := count(next + 8)
		one := parsed{binary.BigEndian.Uint16(packet[next:]), binary.BigEndian.Uint16(packet[next+2:]),
			binary.BigEndian.Uint32(packet[next+4:]), packet[next+10 : next+10+size]}
		at = next + 10 + size
		if i < count(6) {
			answers = append(answers, one)
		} else {
			additional = append(additional, one)
		}
	}
	if at != len(packet) {
		t.Fatal("something follows the last record")
	}
	return count(4), answers, additional
}

func isAddress(r []parsed) bool {
	return len(r) == 1 && r[0].kind == 1 && r[0].class == 0x8001 && r[0].life == recordLife && bytes.Equal(r[0].data, boardAddress)
}

func isOnlyAddress(r []parsed) bool {
	return len(r) == 1 && r[0].kind == 47 && r[0].class == 0x8001 && r[0].life == recordLife &&
		string(r[0].data) == "\x09fes-setup\x05local\x00\x00\x01\x40"
}

func TestNameReply(t *testing.T) {
	const a, aaaa, https, direct = 1, 28, 65, 0x8001
	for name, c := range map[string]struct {
		questions     []asked
		direct, group bool
		address       bool // the address answers, or else that there is only an address
	}{
		"address, direct":        {[]asked{{setupName, a, direct}}, true, false, true},
		"address, to everyone":   {[]asked{{setupName, a, 1}}, false, true, true},
		"other capitals":         {[]asked{{"FES-Setup.LOCAL", a, 1}}, false, true, true},
		"any record":             {[]asked{{setupName, 255, 255}}, false, true, true},
		"IPv6 only, direct":      {[]asked{{setupName, aaaa, direct}}, true, false, false},
		"IPv6 only, to everyone": {[]asked{{setupName, aaaa, 1}}, false, true, false},
		"another kind":           {[]asked{{setupName, https, direct}}, true, false, false},
		"both, one of each way":  {[]asked{{setupName, aaaa, 1}, {setupName, a, direct}}, true, true, true},
		"another name's wish":    {[]asked{{"other.local", a, direct}, {setupName, a, 1}}, false, true, true},
		"other name":             {[]asked{{"other.local", a, direct}}, false, false, false},
		"longer name":            {[]asked{{"x." + setupName, a, direct}}, false, false, false},
		"other class":            {[]asked{{setupName, a, 3}}, false, false, false},
		"none":                   {nil, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			reply := nameReply(question(c.questions...), setupName, boardAddress, false)
			if reply.direct != c.direct || reply.group != c.group {
				t.Fatal("direct", reply.direct, "group", reply.group)
			}
			if !c.direct && !c.group {
				if reply.packet != nil {
					t.Fatal("answered")
				}
				return
			}
			questions, answers, additional := records(t, reply.packet)
			if !c.address {
				answers, additional = additional, answers
			}
			if !bytes.Equal(reply.packet[:4], []byte{0, 0, 0x84, 0}) || questions != 0 || !isAddress(answers) || !isOnlyAddress(additional) {
				t.Fatalf("%x", reply.packet)
			}
		})
	}
}

// A Mac asks for several kinds in one packet and points back to the first name.
func TestNameReplyToShortenedQuestion(t *testing.T) {
	q := question(asked{"other.local", 1, 1}, asked{setupName, 28, 0x8001})
	q[5] = 3
	place := bytes.Index(q, []byte("\x09fes-setup"))
	q = append(q, 0xc0, byte(place), 0, 1, 0x80, 1)
	reply := nameReply(q, setupName, boardAddress, false)
	if !reply.direct || reply.group {
		t.Fatal(reply)
	}
	if _, answers, additional := records(t, reply.packet); !isAddress(answers) || !isOnlyAddress(additional) {
		t.Fatalf("%x", reply.packet)
	}
}

func TestNameReplyToDamagedPackets(t *testing.T) {
	good := question(asked{setupName, 1, 0x8001})
	loop := append(append([]byte{}, good[:12]...), 0xc0, 12, 0, 1, 0, 1)
	answer := bytes.Clone(good)
	answer[2] = 0x84
	for name, packet := range map[string][]byte{"empty": nil, "cut": good[:len(good)-1], "points to itself": loop, "an answer": answer} {
		if reply := nameReply(packet, setupName, boardAddress, false); reply.packet != nil || reply.direct || reply.group {
			t.Fatal(name, reply)
		}
	}
}

// An ordinary resolver gets its own ID and question back, and no mDNS bits.
func TestNameReplyToSimpleResolver(t *testing.T) {
	reply := nameReply(question(asked{setupName, 1, 1}), setupName, boardAddress, true)
	questions, answers, additional := records(t, reply.packet)
	if !reply.direct || reply.group || reply.packet[0] != 7 || reply.packet[1] != 9 || questions != 1 || len(answers) != 1 || len(additional) != 0 {
		t.Fatalf("%x", reply.packet)
	}
	if answers[0].kind != 1 || answers[0].class != 1 || !bytes.Equal(answers[0].data, boardAddress) {
		t.Fatal(answers)
	}
	reply = nameReply(question(asked{setupName, 28, 1}), setupName, boardAddress, true)
	questions, answers, additional = records(t, reply.packet)
	if !reply.direct || reply.group || questions != 1 || len(answers) != 0 || len(additional) != 0 {
		t.Fatalf("%x", reply.packet)
	}
}

func TestAnnouncement(t *testing.T) {
	if _, answers, _ := records(t, announcement(setupName, boardAddress, recordLife)); !isAddress(answers) {
		t.Fatal(answers)
	}
	if _, answers, _ := records(t, announcement(setupName, boardAddress, 0)); len(answers) != 1 || answers[0].life != 0 {
		t.Fatal(answers)
	}
}

func FuzzNameReply(f *testing.F) {
	f.Add(question(asked{setupName, 1, 1}), true)
	f.Add(question(asked{setupName, 28, 0x8001}, asked{setupName, 1, 0x8001}), false)
	f.Add([]byte{0, 0, 0, 0, 255, 255, 0, 0, 0, 0, 0, 0, 63}, false)
	f.Fuzz(func(t *testing.T, query []byte, simple bool) {
		reply := nameReply(query, setupName, boardAddress, simple)
		if (reply.packet != nil) != (reply.direct || reply.group) || len(reply.packet) > 200 {
			t.Fatal(reply)
		}
	})
}
