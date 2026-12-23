//go:build linux

package menudisplay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// serveReplies answers one connection with each reply and returns the requests.
func serveReplies(t *testing.T, replies ...string) (*Client, <-chan string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "runtime.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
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
	return New(sock), lines
}

func TestClientSetDisplayRefresh(t *testing.T) {
	c, lines := serveReplies(t,
		`{"protocol":2,"ok":true}`,
		`{"protocol":2,"ok":false,"error":{"code":"unsupported_interface","message":"60 Hz only","phase":"menu"}}`,
		`{"protocol":2,"ok":false,"error":{"code":"busy","message":"starting","phase":"menu"}}`,
	)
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

func TestClientDisplayEDID(t *testing.T) {
	c, lines := serveReplies(t,
		`{"protocol":2,"ok":true,"display_edid":{"result":"complete","edid_hex":"00ff16"}}`,
		`{"protocol":2,"ok":true,"display_edid":{"result":"none"}}`,
		`{"protocol":2,"ok":true,"display_edid":{"result":"reading"}}`,
		`{"protocol":2,"ok":true}`,
		`{"protocol":2,"ok":false,"error":{"code":"unsupported_interface","message":"not now","phase":"menu"}}`,
	)
	raw, err := c.DisplayEDID(context.Background())
	if err != nil || !bytes.Equal(raw, []byte{0x00, 0xff, 0x16}) {
		t.Fatalf("complete = %x, %v", raw, err)
	}
	if got, want := strings.TrimSpace(<-lines), `{"operation":"display_edid","protocol":2}`; got != want {
		t.Fatalf("request = %s, want %s", got, want)
	}
	if raw, err := c.DisplayEDID(context.Background()); raw != nil || err != nil {
		t.Fatalf("no EDID = %x, %v", raw, err)
	}
	if _, err := c.DisplayEDID(context.Background()); err == nil {
		t.Fatal("a reading in progress was reported as an answer")
	}
	if _, err := c.DisplayEDID(context.Background()); err == nil {
		t.Fatal("a reply without the EDID was accepted")
	}
	if _, err := c.DisplayEDID(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported = %v", err)
	}
}
