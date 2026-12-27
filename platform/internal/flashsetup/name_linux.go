package flashsetup

import (
	"net"
	"syscall"
)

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
