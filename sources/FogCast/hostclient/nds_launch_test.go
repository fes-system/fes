// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func ndsReply(t *testing.T, status int, value any) (*http.Response, error) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header)}, nil
}

func ndsBudget(t *testing.T, req *http.Request, want time.Duration) {
	t.Helper()
	end, ok := req.Context().Deadline()
	if got := time.Until(end); !ok || got > want || got < want-time.Second {
		t.Fatalf("%s budget %s, want %s", req.URL.Path, got, want)
	}
}

func TestNDSLaunchOptions(t *testing.T) {
	sha := strings.Repeat("a", 64)
	card := map[string]any{"id": "ds-beacon", "kind": "raw", "system": "nds", "state": "available", "root_online": true,
		"nds_card_sha256": sha, "launchable": false, "variants": []any{map[string]any{"id": "other", "launchable": true}}}
	d := corepackage.Descriptor{Format: 2, Core: corepackage.Core{ID: protocol.NDSCore, Version: "v1"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.NDSProfile},
		ABI:    corepackage.Contract{ID: protocol.ComputerABIID, Major: 1}}
	abi := protocol.RuntimeABI{ID: protocol.ComputerABIID, Major: 1, Minor: 1}
	for _, id := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.gamepad.ports"} {
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: id, Major: 1, Required: true})
		abi.Interfaces = append(abi.Interfaces, protocol.RuntimeInterface{ID: id, Major: 1})
	}
	good := corepackage.Inspection{PackageID: strings.Repeat("b", 64), Descriptor: d}
	good.Descriptor.Interfaces = append(good.Descriptor.Interfaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1})
	missingCapture := corepackage.Inspection{PackageID: strings.Repeat("c", 64), Descriptor: d}
	second := good
	second.PackageID, second.Descriptor.Core.Version, second.Descriptor.ABI.Minor = strings.Repeat("d", 64), "v2", 1
	other := corepackage.Inspection{PackageID: strings.Repeat("e", 64)}
	other.Descriptor.Core.ID = "fes.pcxt"
	pkgs := []corepackage.Inspection{good, missingCapture, other, second}
	caps := protocol.TargetCapabilities{Platform: "de25_nano", ProgrammingProfiles: []string{protocol.NDSProfile}, ABIs: []protocol.RuntimeABI{abi}}
	// Only the target capability route varies between paired transports.
	client := func(live protocol.TargetCapabilities) *Client {
		return NewClient("http://host", &http.Client{Timeout: 15 * time.Second, Transport: sessionStopTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				t.Fatal(r.Method)
			}
			switch r.URL.RequestURI() {
			case "/api/v1/games/ds-beacon?nds_card=1":
				ndsBudget(t, r, 5*time.Minute)
				return ndsReply(t, 200, card)
			case "/api/v1/target/capabilities":
				ndsBudget(t, r, 15*time.Second)
				return ndsReply(t, 200, live)
			case "/api/v1/library/core-entries":
				return ndsReply(t, 200, map[string]any{"entries": []CoreEntry{{CoreID: protocol.NDSCore, PackageID: other.PackageID}}})
			case "/api/v1/core-packages":
				return ndsReply(t, 200, map[string]any{"packages": pkgs})
			case "/api/v1/core-packages/" + good.PackageID:
				return ndsReply(t, 200, good)
			case "/api/v1/core-packages/" + missingCapture.PackageID:
				return ndsReply(t, 200, missingCapture)
			case "/api/v1/core-packages/" + pkgs[3].PackageID:
				return ndsReply(t, 200, second)
			}
			t.Fatalf("unexpected lookup %s", r.URL)
			return nil, nil
		})})
	}
	ctx := t.Context()
	a := client(caps)
	older := caps
	older.ABIs = []protocol.RuntimeABI{abi}
	older.ABIs[0].Minor = 0
	b := client(older)
	want := []NDSPackage{{good.PackageID, "v1"}, {second.PackageID, "v2"}}
	for _, tc := range []struct {
		c    *Client
		want []NDSPackage
	}{{a, want}, {b, want[:1]}, {a, want}} {
		got, err := tc.c.NDSLaunchOptions(ctx, "ds-beacon")
		if err != nil || got.GameID != "ds-beacon" || got.CardSHA256 != sha || !slices.Equal(got.Packages, tc.want) {
			t.Fatalf("options %+v %v", got, err)
		}
	}
	for _, edit := range []func(*protocol.TargetCapabilities){
		func(c *protocol.TargetCapabilities) { c.Platform = "de10_nano" },
		func(c *protocol.TargetCapabilities) { c.ProgrammingProfiles = []string{"de25-hps-first-v1"} },
		func(c *protocol.TargetCapabilities) { c.ABIs[0].Major = 2 },
		func(c *protocol.TargetCapabilities) { c.ABIs[0].Interfaces[3].Minor++ },
		func(c *protocol.TargetCapabilities) {
			c.ABIs[0].Interfaces = c.ABIs[0].Interfaces[1:]
			c.ABIs = append(c.ABIs, protocol.RuntimeABI{ID: "fes.application", Major: 1, Interfaces: abi.Interfaces})
		},
	} {
		live := caps
		live.ABIs = []protocol.RuntimeABI{abi}
		live.ABIs[0].Interfaces = slices.Clone(abi.Interfaces)
		edit(&live)
		if got, err := client(live).NDSLaunchOptions(ctx, "ds-beacon"); err != nil || len(got.Packages) != 0 {
			t.Fatalf("incompatible target %+v %v", got, err)
		}
	}
	second.PackageID = other.PackageID
	if got, err := a.NDSLaunchOptions(ctx, "ds-beacon"); err == nil || len(got.Packages) != 0 {
		t.Fatal("package changed, partial options returned", got)
	}
}

func TestNDSRejectOtherCard(t *testing.T) {
	sha := strings.Repeat("a", 64)
	for key, value := range map[string]any{"id": "other", "kind": "zip", "system": "gba", "state": "missing", "root_online": false, "nds_card_sha256": strings.ToUpper(sha)} {
		row := map[string]any{"id": "ds-beacon", "kind": "raw", "system": "nds", "state": "available", "root_online": true, "nds_card_sha256": sha}
		row[key] = value
		c := NewClient("http://host", &http.Client{Transport: sessionStopTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.RequestURI() != "/api/v1/games/ds-beacon?nds_card=1" {
				t.Fatal(r.URL)
			}
			return ndsReply(t, 200, row)
		})})
		if _, err := c.NDSLaunchOptions(t.Context(), "ds-beacon"); err == nil {
			t.Fatal("accepted", key)
		}
	}
}

func TestLaunchNDSStamped(t *testing.T) {
	pkg, sha := strings.Repeat("b", 64), strings.Repeat("c", 64)
	sel := protocol.NDSSelection{PackageID: pkg, NDSCard: protocol.NDSCard{SHA256: sha, SaveBytes: 65536}}
	stamp := ClientStamp{TsUTC: "2026-12-20T01:00:00Z", MonoMS: 321, FlightID: "flight"}
	want := `{"game_id":"ds-beacon","nds":{"package_id":"` + pkg + `","card_sha256":"` + sha + `","save_bytes":65536}}`
	status, budget, posts := 200, 5*time.Minute, 0
	active := map[string]any{"state": "active", "target": "kit", "target_id": "paired", "game_id": "ds-beacon", "core_package": map[string]any{"core_id": "fes.nds", "package_id": pkg, "generation": 7}}
	c := NewClient("http://host", &http.Client{Timeout: time.Second, Transport: sessionStopTransport(func(r *http.Request) (*http.Response, error) {
		posts++
		ndsBudget(t, r, budget)
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/session/launch" || string(data) != want ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-FogCast-Client-Mono-Ms") != "321" ||
			r.Header.Get("X-FogCast-Client-Ts-Utc") != stamp.TsUTC || r.Header.Get("X-FogCast-Flight-Id") != "flight" {
			t.Fatalf("request %v %s", r, data)
		}
		if status != 200 {
			return ndsReply(t, status, map[string]any{"error": map[string]any{"code": "DIGEST_MISMATCH"}})
		}
		return ndsReply(t, status, active)
	})})
	ctx := t.Context()
	got, err := c.LaunchNDSStamped(ctx, "ds-beacon", sel, stamp)
	if err != nil || got.GameID != "ds-beacon" || got.TargetID != "paired" || got.CorePackage == nil || got.CorePackage.Generation != 7 {
		t.Fatalf("session %+v %v", got, err)
	}
	active["game_id"] = "other"
	if _, err := c.LaunchNDSStamped(ctx, "ds-beacon", sel, stamp); err == nil {
		t.Fatal("accepted different game")
	}
	active["game_id"] = "ds-beacon"
	active["core_package"] = map[string]any{"core_id": "fes.nds", "package_id": sha}
	if _, err := c.LaunchNDSStamped(ctx, "ds-beacon", sel, stamp); err == nil {
		t.Fatal("accepted different package")
	}
	status = 409
	budget = 10 * time.Second
	short, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	got, err = c.LaunchNDSStamped(short, "ds-beacon", sel, stamp)
	if err != nil || got.ErrorCode != "DIGEST_MISMATCH" || posts != 4 {
		t.Fatalf("API failure %+v %v", got, err)
	}
	status, budget, want = 200, time.Minute, `{"game_id":"ds-beacon"}`
	if _, err = c.LaunchStamped(ctx, " ds-beacon ", stamp); err != nil {
		t.Fatal(err)
	}
}

func TestNDSLaunchRejectsInvalidSelection(t *testing.T) {
	c := NewClient("http://host", &http.Client{Transport: sessionStopTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent invalid request")
		return nil, nil
	})})
	sha := strings.Repeat("c", 64)
	sel := protocol.NDSSelection{PackageID: sha, NDSCard: protocol.NDSCard{SHA256: sha, SaveBytes: 512}}
	for _, id := range []string{"", "..", "ds-beacon?nds_card=0", " ds-beacon", "ds/beacon", strings.Repeat("a", 257)} {
		if _, err := c.NDSLaunchOptions(t.Context(), id); err == nil {
			t.Fatal("accepted lookup", id)
		}
		if _, err := c.LaunchNDSStamped(t.Context(), id, sel, ClientStamp{}); err == nil {
			t.Fatal("accepted launch", id)
		}
	}
	for _, edit := range []func(*protocol.NDSSelection){
		func(s *protocol.NDSSelection) { s.SHA256 = "invalid" },
		func(s *protocol.NDSSelection) { s.PackageID = "" },
		func(s *protocol.NDSSelection) { s.SaveBytes = 0 },
		func(s *protocol.NDSSelection) { s.SaveBytes = 1024 },
		func(s *protocol.NDSSelection) { s.System = protocol.NDSSystem{BIOS7: sha, BIOS9: sha, Firmware: sha} },
	} {
		bad := sel
		edit(&bad)
		if _, err := c.LaunchNDSStamped(t.Context(), "ds-beacon", bad, ClientStamp{}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
