package flashsetup

import (
	"net"
	"syscall"
	"time"
)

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

// listenName opens the multicast DNS port. Its answers need a hop limit of 255:
// some receivers drop others, as not from their own network.
func listenName() (*net.UDPConn, error) {
	conn, err := net.ListenMulticastUDP("udp4", nil, nameGroup)
	if err != nil {
		return nil, err
	}
	raw, err := conn.SyscallConn()
	if err == nil {
		failed := raw.Control(func(fd uintptr) {
			for _, option := range []int{syscall.IP_MULTICAST_TTL, syscall.IP_TTL} {
				if err == nil {
					err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, option, 255)
				}
			}
		})
		if err == nil {
			err = failed
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
