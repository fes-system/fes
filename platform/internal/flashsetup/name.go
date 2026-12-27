package flashsetup

import (
	"encoding/binary"
	"net"
	"strings"
	"time"
)

const (
	typeA    = 1
	typeNSEC = 47
	typeAny  = 255
	classIN  = 1
	// In a question this bit asks for a direct answer. In an answer it says that
	// we are the only owner of the name.
	topBit = 0x8000
	// recordLife is short, because the board's software and address soon change.
	recordLife = 10
)

var nameGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// ServeName answers multicast DNS questions for one name ending in .local with
// this board's IPv4 address, so a browser finds the page by name. It waits for
// the network, announces the name when it comes up or gets another address, and
// withdraws it when stop closes. address returns nil without a network.
func ServeName(stop <-chan struct{}, name string, address func(to net.IP) net.IP, logf func(format string, args ...any)) {
	last := ""
	for {
		if own := address(nameGroup.IP).To4(); own != nil {
			conn, err := listenName()
			if err == nil {
				err = answerName(stop, conn, name, own, address)
				conn.Close()
			}
			if err != nil && err.Error() != last {
				last = err.Error()
				logf("name service: %v", err)
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
		}
	}
}

// answerName returns nil when stop closes or the board's address changes.
func answerName(stop <-chan struct{}, conn *net.UDPConn, name string, own net.IP, address func(to net.IP) net.IP) error {
	buffer := make([]byte, 9000)
	announcements := 2
	next := time.Now()
	for {
		select {
		case <-stop:
			_, _ = conn.WriteToUDP(announcement(name, own, 0), nameGroup)
			return nil
		default:
		}
		if !time.Now().Before(next) {
			if !address(nameGroup.IP).Equal(own) {
				return nil
			}
			if announcements > 0 {
				announcements--
				if _, err := conn.WriteToUDP(announcement(name, own, recordLife), nameGroup); err != nil {
					return err
				}
			}
			next = time.Now().Add(time.Second)
		}
		// Short, so that stop does not wait long.
		if err := conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			return err
		}
		n, from, err := conn.ReadFromUDP(buffer)
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			continue
		}
		if err != nil {
			return err
		}
		to := address(from.IP).To4()
		if to == nil {
			continue
		}
		reply := nameReply(buffer[:n], name, to, from.Port != nameGroup.Port)
		if reply.direct {
			_, _ = conn.WriteToUDP(reply.packet, from)
		}
		if reply.group {
			_, _ = conn.WriteToUDP(reply.packet, nameGroup)
		}
	}
}

// nameAnswer is a packet, and where it goes: to the one who asked, to everyone,
// or both. The zero value is no answer.
type nameAnswer struct {
	packet        []byte
	direct, group bool
}

// nameReply answers one packet. simple is an ordinary DNS resolver, which knows
// nothing of multicast DNS and waits for a direct answer to its one question.
//
// A question that asks for a direct answer must get one: some Wi-Fi networks
// don't pass on what a cabled device sends to everyone. The answer also says
// that the name has no other records, or the one who asks waits for IPv6.
func nameReply(query []byte, name string, address net.IP, simple bool) nameAnswer {
	if len(query) < 12 || query[2]&0x80 != 0 {
		return nameAnswer{}
	}
	var answer nameAnswer
	wantsAddress, end := false, 12
	for questions := binary.BigEndian.Uint16(query[4:]); questions > 0; questions-- {
		asked, next := readName(query, end)
		if next < 0 || len(query)-next < 4 {
			break
		}
		kind, class := binary.BigEndian.Uint16(query[next:]), binary.BigEndian.Uint16(query[next+2:])
		next += 4
		if strings.EqualFold(asked, name) && (class&^topBit == classIN || class&^topBit == typeAny) {
			wantsAddress = wantsAddress || kind == typeA || kind == typeAny
			if simple {
				return nameAnswer{packet: simpleReply(query[:2], name, query[next-4:next], address, wantsAddress), direct: true}
			}
			if class&topBit != 0 {
				answer.direct = true
			} else {
				answer.group = true
			}
		}
		end = next
	}
	if !answer.direct && !answer.group {
		return nameAnswer{}
	}
	first, second := addressRecord(name, address, classIN|topBit, recordLife), onlyAddressRecord(name)
	if !wantsAddress {
		first, second = second, first
	}
	// An authoritative answer: one record, and one more that will be asked for next.
	answer.packet = append(append([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 1}, first...), second...)
	return answer
}

// simpleReply repeats the ID and the question. Without an address in it, it
// says that the name exists but has nothing of the kind.
func simpleReply(id []byte, name string, asked []byte, address net.IP, wantsAddress bool) []byte {
	reply := []byte{id[0], id[1], 0x84, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	reply = append(append(reply, encodeName(name)...), asked...)
	if wantsAddress {
		reply[7] = 1
		reply = append(reply, addressRecord(name, address, classIN, recordLife)...)
	}
	return reply
}

// announcement is an answer that nobody asked for. With no life it withdraws the name.
func announcement(name string, address net.IP, life uint32) []byte {
	return append([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0}, addressRecord(name, address, classIN|topBit, life)...)
}

func addressRecord(name string, address net.IP, class uint16, life uint32) []byte {
	return record(name, typeA, class, life, address.To4())
}

// onlyAddressRecord says that the name has an IPv4 address and nothing else.
func onlyAddressRecord(name string) []byte {
	// The next name is the name itself, then one byte of types in which only A is set.
	return record(name, typeNSEC, classIN|topBit, recordLife, append(encodeName(name), 0, 1, 0x80>>typeA))
}

func record(name string, kind, class uint16, life uint32, data []byte) []byte {
	r := binary.BigEndian.AppendUint16(encodeName(name), kind)
	r = binary.BigEndian.AppendUint16(r, class)
	r = binary.BigEndian.AppendUint32(r, life)
	r = binary.BigEndian.AppendUint16(r, uint16(len(data)))
	return append(r, data...)
}

func encodeName(name string) []byte {
	var encoded []byte
	for _, label := range strings.Split(name, ".") {
		encoded = append(append(encoded, byte(len(label))), label...)
	}
	return append(encoded, 0)
}

// readName returns the name at a place in the packet and the place after it,
// or -1 if it is damaged. A later question often points back to an earlier name.
func readName(packet []byte, at int) (string, int) {
	var labels []string
	after := -1
	for steps := 0; steps < 64 && at < len(packet); steps++ {
		size := int(packet[at])
		switch {
		case size == 0:
			if after < 0 {
				after = at + 1
			}
			return strings.Join(labels, "."), after
		case size >= 0xc0:
			if at+1 >= len(packet) {
				return "", -1
			}
			if after < 0 {
				after = at + 2
			}
			at = (size&0x3f)<<8 | int(packet[at+1])
		case size > 63 || at+1+size > len(packet):
			return "", -1
		default:
			labels = append(labels, string(packet[at+1:at+1+size]))
			at += 1 + size
		}
	}
	return "", -1
}
