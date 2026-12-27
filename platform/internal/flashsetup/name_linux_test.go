package flashsetup

import (
	"net"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestNameServiceOnTheNetwork(t *testing.T) {
	route := func(to net.IP) net.IP {
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: to, Port: 9})
		if err != nil {
			return nil
		}
		defer conn.Close()
		return conn.LocalAddr().(*net.UDPAddr).IP
	}
	if route(nameGroup.IP) == nil {
		t.Skip("no network")
	}
	conn, err := listenName()
	if err != nil {
		t.Skip("no multicast here: ", err)
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Control(func(fd uintptr) {
		for _, option := range []int{syscall.IP_MULTICAST_TTL, syscall.IP_TTL} {
			if limit, err := syscall.GetsockoptInt(int(fd), syscall.IPPROTO_IP, option); err != nil || limit != 255 {
				t.Error(option, limit, err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	// A test must not claim a name on a real network, so the board has no address.
	var mu sync.Mutex
	asked := 0
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		ServeName(stop, setupName, func(net.IP) net.IP {
			mu.Lock()
			defer mu.Unlock()
			asked++
			return nil
		}, t.Logf)
		close(ended)
	}()
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("does not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if asked < 2 {
		t.Fatal("does not wait for the network")
	}
}
