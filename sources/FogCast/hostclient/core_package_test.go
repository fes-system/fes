package hostclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestCorePackageReadsExactInstalledIdentity(t *testing.T) {
	id := strings.Repeat("a", 64)
	result := corepackage.Inspection{PackageID: id, Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.ts1000"}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/core-packages/"+id {
			t.Errorf("unexpected lookup: %s %s", r.Method, r.URL.Path)
		}
		json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	got, err := client.CorePackage(t.Context(), id)
	if err != nil || got.PackageID != id || got.Descriptor.Core.ID != "fes.ts1000" {
		t.Fatalf("package %+v err=%v", got, err)
	}
	result.PackageID = strings.Repeat("b", 64)
	if _, err := client.CorePackage(context.Background(), id); err == nil {
		t.Fatal("accepted another installed package")
	}
	if _, err := client.CorePackage(context.Background(), "fes.ts1000"); err == nil {
		t.Fatal("accepted a core name as package identity")
	}
}

func TestImportCorePackageUploadsArchiveAndValidatesResponse(t *testing.T) {
	id := strings.Repeat("c", 64)
	payload := []byte("synthetic-core-package-bytes")
	statusCode := http.StatusCreated
	respID := id
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/core-packages" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Fatalf("Content-Type = %q", ct)
		}
		if r.ContentLength != int64(len(payload)) {
			t.Fatalf("ContentLength = %d, want %d", r.ContentLength, len(payload))
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != string(payload) {
			t.Fatalf("uploaded body = %q", body)
		}
		w.WriteHeader(statusCode)
		json.NewEncoder(w).Encode(corepackage.Inspection{
			PackageID:  respID,
			Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.pong"}},
		})
	}))
	defer server.Close()

	client := NewClient(server.URL, server.Client())
	got, err := client.ImportCorePackage(context.Background(), payload)
	if err != nil || got.PackageID != id || got.Descriptor.Core.ID != "fes.pong" {
		t.Fatalf("ImportCorePackage = %+v, err=%v", got, err)
	}
	statusCode = http.StatusOK
	if _, err := client.ImportCorePackage(context.Background(), payload); err != nil {
		t.Fatalf("ImportCorePackage 200 OK = %v", err)
	}
	respID = "invalid-digest"
	if _, err := client.ImportCorePackage(context.Background(), payload); err == nil {
		t.Fatal("accepted invalid package_id digest")
	}
	if _, err := client.ImportCorePackage(context.Background(), nil); err == nil {
		t.Fatal("accepted empty archive")
	}
}
