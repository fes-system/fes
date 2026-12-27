// SPDX-License-Identifier: GPL-3.0-or-later
package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/launcherconfig"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSTouchCoordinates(t *testing.T) {
	for y := 0; y < 192; y++ {
		for x := 0; x < 256; x++ {
			e := ndsPen(image.Pt(x, y), true)
			if !remoteinput.ValidNDSTouch(e) || e.Code != 1 || (int(e.Value&65535)-400)*256/480 != x || (int(e.Value>>16)-360)*192/360 != y {
				t.Fatalf("%d,%d: %+v", x, y, e)
			}
		}
	}
	for _, args := range []string{"", "file", "file 0 tap 1 1", "file 01 tap 1 1", "file ab tap 256 0", "file ab tap 0 192", "file ab tap -1 0", "file ab tap 1.5 0", "file ab drag 0 1", "file ab drag 1 2 3", "file ab drag 1 2 3 4 5 6 7 8 9 10 11 12", "file ab&receipts=0 tap 1 1"} {
		if validCommand(strings.Fields("nds-touch " + args)) {
			t.Fatal(args)
		}
	}
}

func TestNDSTouchOnlyPairedTarget(t *testing.T) {
	const target = "1a8da251-0011-4242-a999-909090909090"
	token := strings.Repeat("x", 40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/session" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-FogCast-Target-ID") != target {
			t.Error("unexpected request")
			http.Error(w, "bad request", 400)
			return
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "launcher.json")
	data, _ := json.Marshal(launcherconfig.Config{API: server.URL, Token: token, TargetID: target})
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"--api", server.URL}, {"--config", file}} {
		var out bytes.Buffer
		code := Run(context.Background(), append(args, "nds-touch", file, "status"), &out, &out, nil)
		if code != 1 || strings.Contains(out.String(), token) || strings.Contains(out.String(), server.URL) {
			t.Fatalf("exit %d %q", code, out.String())
		}
	}
}

func TestNDSTouchNeverReplaysAndLiftsOnCancel(t *testing.T) {
	for _, mode := range []string{"stale", "missing-receipts", "wrong-sequence", "unconfirmed", "missing-release", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var events []remoteinput.Event
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != "POST" || r.URL.Path != "/api/v1/launcher/input" || r.URL.Query().Get("receipts") != "1" || r.URL.Query().Get("session_id") != "ab" {
					t.Error("wrong route")
				}
				control := http.NewResponseController(w)
				if err := control.EnableFullDuplex(); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Connection", "close")
				id := "ab"
				if mode == "stale" {
					id = "cd"
				}
				fmt.Fprintf(w, "{\"ready\":true,\"session_id\":%q,\"receipts\":%t}\n", id, mode != "missing-receipts")
				control.Flush()
				decoder := json.NewDecoder(r.Body)
				for {
					var msg struct {
						Sequence int
						Event    remoteinput.Event
					}
					if decoder.Decode(&msg) != nil {
						return
					}
					events = append(events, msg.Event)
					if msg.Sequence != len(events) {
						t.Error("sequence")
					}
					status := "accepted"
					switch mode {
					case "wrong-sequence":
						msg.Sequence++
					case "unconfirmed":
						status = "unconfirmed"
					case "missing-release":
						if msg.Event.Code == 0 {
							return
						}
					case "cancel":
						cancel()
					}
					fmt.Fprintf(w, "{\"sequence\":%d,\"status\":%q}\n", msg.Sequence, status)
					control.Flush()
				}
			}))
			err := sendNDSTouch(ctx, launcherconfig.Config{API: server.URL}, "ab", []image.Point{{1, 2}, {3, 4}})
			server.Close()
			count := map[string]int{"stale": 0, "missing-receipts": 0, "wrong-sequence": 1, "unconfirmed": 1, "missing-release": 3, "cancel": 2}[mode]
			if requests != 1 || err == nil || len(events) != count {
				t.Fatalf("requests=%d events=%v error=%v", requests, events, err)
			}
			if count >= 2 && events[count-1] != ndsPen(image.Point{}, false) {
				t.Fatal(events)
			}
		})
	}
}
