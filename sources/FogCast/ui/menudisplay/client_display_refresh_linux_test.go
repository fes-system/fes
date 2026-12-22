//go:build linux

package menudisplay

import (
	"bufio"
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientSetDisplayRefresh(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "runtime.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	replies := []string{
		`{"protocol":2,"ok":true}`,
		`{"protocol":2,"ok":false,"error":{"code":"unsupported_interface","message":"60 Hz only","phase":"menu"}}`,
		`{"protocol":2,"ok":false,"error":{"code":"busy","message":"starting","phase":"menu"}}`,
	}
	lines := make(chan string, len(replies))
	go func() {
		for _, reply := range replies {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			lines <- line
			_, _ = conn.Write([]byte(reply + "\n"))
			_ = conn.Close()
		}
	}()
	c := New(sock)
	if err := c.SetDisplayRefresh(context.Background(), 50); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(<-lines), `{"operation":"display_refresh","protocol":2,"refresh_hz":50}`; got != want {
		t.Fatalf("request = %s, want %s", got, want)
	}
	if err := c.SetDisplayRefresh(context.Background(), 50); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "60 Hz only") {
		t.Fatalf("unsupported reply = %v", err)
	}
	if err := c.SetDisplayRefresh(context.Background(), 50); err == nil || errors.Is(err, ErrUnsupported) {
		t.Fatalf("busy reply = %v", err)
	}
}
