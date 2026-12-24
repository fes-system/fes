package flashsetup

import (
	"encoding/binary"
	"net"
	"strings"
)

// AnswerName answers multicast DNS questions for one name ending in .local
// with this board's IPv4 address, so a browser finds the page by name.
// It returns when the connection closes.
func AnswerName(conn *net.UDPConn, name string, address func(to net.IP) net.IP) error {
	buffer := make([]byte, 1500)
	for {
		n, from, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return err
		}
		own := address(from.IP)
		if own = own.To4(); own == nil {
			continue
		}
		reply := nameReply(buffer[:n], name, own, from.Port != 5353)
		if reply == nil {
			continue
		}
		to := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
		if from.Port != 5353 {
			to = from // a simple resolver, which waits for a direct answer
		}
		_, _ = conn.WriteToUDP(reply, to)
	}
}

// nameReply returns the answer to one packet, or nil if it does not ask for name.
func nameReply(query []byte, name string, address net.IP, simple bool) []byte {
	if len(query) < 12 || query[2]&0x80 != 0 {
		return nil
	}
	questions := int(binary.BigEndian.Uint16(query[4:]))
	rest := query[12:]
	for ; questions > 0; questions-- {
		var labels []string
		for {
			if len(rest) == 0 {
				return nil
			}
			size := int(rest[0])
			rest = rest[1:]
			if size == 0 {
				break
			}
			// No compression: our name can't have been sent before a question.
			if size > 63 || size > len(rest) {
				return nil
			}
			labels = append(labels, string(rest[:size]))
			rest = rest[size:]
		}
		if len(rest) < 4 {
			return nil
		}
		kind, class := binary.BigEndian.Uint16(rest), binary.BigEndian.Uint16(rest[2:])&0x7fff
		asked := rest[:4]
		rest = rest[4:]
		if !strings.EqualFold(strings.Join(labels, "."), name) || kind != 1 && kind != 255 || class != 1 && class != 255 {
			continue
		}
		var encoded []byte
		for _, label := range strings.Split(name, ".") {
			encoded = append(append(encoded, byte(len(label))), label...)
		}
		encoded = append(encoded, 0)
		reply := []byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0}
		classOut := []byte{0x80, 1} // the only owner of this name
		if simple {
			copy(reply, query[:2])
			reply[5] = 1
			reply = append(append(reply, encoded...), asked...)
			classOut = []byte{0, 1}
		}
		reply = append(append(reply, encoded...), 0, 1)
		reply = append(append(reply, classOut...), 0, 0, 0, 10, 0, 4)
		return append(reply, address...)
	}
	return nil
}
