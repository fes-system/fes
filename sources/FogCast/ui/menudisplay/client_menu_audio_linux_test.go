//go:build linux

package menudisplay

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
)

func TestClientPlayMenuAudioRoundTrip(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "runtime.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	type req struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
		PCMB64    string `json:"pcm_b64"`
	}
	gotCh := make(chan req, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 3; i++ {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, err := bufio.NewReader(conn).ReadBytes('\n')
			if err == nil {
				var r req
				if json.Unmarshal(line, &r) == nil {
					gotCh <- r
				}
			}
			if i == 2 {
				_, _ = conn.Write([]byte(`{"protocol":2,"ok":false,"error":{"code":"unsupported_interface","message":"no fifo","phase":"menu"}}` + "\n"))
			} else {
				_, _ = conn.Write([]byte(`{"protocol":2,"ok":true}` + "\n"))
			}
			_ = conn.Close()
		}
	}()

	c := New(sock)
	if err := c.PlayMenuAudio(context.Background(), []int16{123}); err != nil {
		t.Fatalf("short slice should no-op: %v", err)
	}

	pcm := []int16{-32768, 32767, -1, 0, 1234, -5678, 99}
	if err := c.PlayMenuAudio(context.Background(), pcm); err != nil {
		t.Fatalf("PlayMenuAudio: %v", err)
	}
	r1 := <-gotCh
	if r1.Protocol != 2 || r1.Operation != "menu_audio" {
		t.Fatalf("unexpected request: %+v", r1)
	}
	raw, err := base64.StdEncoding.DecodeString(r1.PCMB64)
	if err != nil {
		t.Fatalf("decode pcm_b64: %v", err)
	}
	want := []int16{-32768, 32767, -1, 0, 1234, -5678}
	if len(raw) != len(want)*2 {
		t.Fatalf("decoded len=%d, want %d", len(raw), len(want)*2)
	}
	for i, w := range want {
		got := int16(binary.LittleEndian.Uint16(raw[i*2:]))
		if got != w {
			t.Fatalf("sample[%d]=%d, want %d", i, got, w)
		}
	}

	big := make([]int16, (MaxMenuAudioFrames+100)*2)
	if err := c.PlayMenuAudio(context.Background(), big); err != nil {
		t.Fatalf("PlayMenuAudio big: %v", err)
	}
	r2 := <-gotCh
	rawBig, err := base64.StdEncoding.DecodeString(r2.PCMB64)
	if err != nil {
		t.Fatalf("decode big pcm_b64: %v", err)
	}
	if len(rawBig) != MaxMenuAudioFrames*4 {
		t.Fatalf("capped len=%d, want %d", len(rawBig), MaxMenuAudioFrames*4)
	}

	if err := c.PlayMenuAudio(context.Background(), []int16{1, 2}); err == nil {
		t.Fatal("expected error when runtime rejects menu_audio")
	}
	<-done
}
