package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestActivationHostHealthDuringMaintenance(t *testing.T) {
	for _, body := range []string{
		`{"host":{"revision":"head"},"ready":false,"target":{"ready":false}}`,
		`{"host":{"revision":"head"},"ready":true,"target":{"ready":true}}`,
	} {
		if err := validateActivationHostHealth(strings.NewReader(body), "head"); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range []string{`{}`, `{"host":{"revision":"other"}}`, `{"host":{"revision":"head"}} {}`, `broken`} {
		if err := validateActivationHostHealth(strings.NewReader(body), "head"); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

func TestActivationHostProbeRefusesNonServingHostAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"host":{"revision":"head"},"ready":false}`)
	}))
	defer server.Close()
	if err := probeActivationHost(context.Background(), server.Client(), server.URL, "head"); err != nil {
		t.Fatal(err)
	}
	if err := probeActivationHost(context.Background(), server.Client(), server.URL+"/failed", "head"); err == nil {
		t.Fatal("accepted non-serving host")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := probeActivationHost(ctx, server.Client(), server.URL, "head"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe: %v", err)
	}
}

func TestActivationHostRefusesMissingPreparedChild(t *testing.T) {
	c := &ProcessController{}
	if err := c.ActivationReady(context.Background(), "head"); err == nil {
		t.Fatal("accepted absent host")
	}
}

func TestActivationReadyDoesNotBlockSoftwareStatus(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join("testdata", "trial-storage-factory-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Provenance map[string]string `json:"provenance"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	revision := manifest.Provenance["fogcast"]
	if revision == "" {
		t.Fatal("fixture manifest missing fogcast provenance")
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	execPath := filepath.Join(binDir, "fogcast-kit")
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	sleepBytes, err := os.ReadFile(sleepBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(execPath, sleepBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(execPath, "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})

	entries, err := releaseIdentities(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	hostChild := &child{cmd: cmd, done: done, path: execPath, role: roleHost}
	c := &ProcessController{
		active:   "head",
		prepared: &preparedRelease{id: "head", root: root, entries: entries},
		host:     hostChild,
		hostPlan: &hostPlan{path: execPath},
	}
	api := &Server{Controller: c}

	statusErr := make(chan error, 1)
	probeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := httptest.NewRequest(http.MethodGet, "http://software/v1/kit/software", nil)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			statusErr <- fmt.Errorf("status route returned HTTP %d: %s", rec.Code, rec.Body.String())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body struct {
			ActiveBundle string `json:"active_bundle"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			statusErr <- err
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if body.ActiveBundle != "head" {
			statusErr <- fmt.Errorf("active_bundle = %q, want head", body.ActiveBundle)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		statusErr <- nil
		fmt.Fprintf(w, `{"host":{"revision":%q},"ready":true}`, revision)
	}))
	defer probeServer.Close()

	c.activationHostURL = probeServer.URL
	c.activationHostClient = probeServer.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.ActivationReady(ctx, "head"); err != nil {
		t.Fatalf("ActivationReady failed: %v", err)
	}
	if err := <-statusErr; err != nil {
		t.Fatal(err)
	}
}
