package hostclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestPrepareLocalCoreEntry(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/library/local-core-entry" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var req struct {
			PackageIDs []string `json:"package_ids"`
			GameID     string   `json:"game_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PackageIDs[0] != pkg || req.GameID != "sms-game" {
			t.Errorf("request=%+v err=%v", req, err)
		}
		_ = json.NewEncoder(w).Encode(CoreEntry{GameID: "fpga-game", PackageID: pkg, CoreID: "fes.sms"})
	}))
	defer server.Close()
	entry, err := NewClient(server.URL, server.Client()).PrepareLocalCoreEntry(context.Background(), []string{pkg}, "sms-game", false, protocol.KitHostModel{})
	if err != nil || entry.GameID != "fpga-game" {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
}

func TestPrepareLocalCoreEntryNeedsAPackage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	if _, err := NewClient(server.URL, server.Client()).PrepareLocalCoreEntry(context.Background(), nil, "sms-game", false, protocol.KitHostModel{}); err == nil {
		t.Fatal("asked the host for a cartridge entry without a package")
	}
}

func TestPrepareLocalCoreEntryRefusesAnotherPackage(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CoreEntry{GameID: "fpga-game", PackageID: strings.Repeat("b", 64), CoreID: "mister.nes"})
	}))
	defer server.Close()
	if _, err := NewClient(server.URL, server.Client()).PrepareLocalCoreEntry(context.Background(), []string{pkg}, "nes-game", false, protocol.KitHostModel{}); err == nil {
		t.Fatal("accepted an entry for another package")
	}
}
