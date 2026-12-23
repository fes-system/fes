package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
)

func TestMonitorListenerServesAndShutsDown(t *testing.T) {
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := port.Addr().String()
	port.Close()

	configPath := filepath.Join(t.TempDir(), "host.toml")
	if err := os.WriteFile(configPath, []byte("base_url = \"http://127.0.0.1:8182\"\ntoken = \"test\"\nrequest_timeout_seconds = 12\nupload_timeout_seconds = 60\n"), 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- runWithComposer(ctx, []string{"--config", configPath, "--listen", "127.0.0.1:0", "--monitor-listen", address}, io.Discard, io.Discard,
			func(context.Context, fogcast.Paths) (service, error) { return &compositionService{}, nil },
			func(service, fogcast.Config, bridgeStarterFactory) (http.Handler, func() error, error) {
				return http.NewServeMux(), func() error { return nil }, nil
			})
	}()

	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + address + "/monitor")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "FogCast Live Monitor") {
				t.Fatalf("monitor response %d: %s", resp.StatusCode, body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("monitor listener did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, path := range []string{"/monitor/assets/monitor.js", "/api/v1/targets"} {
		resp, err := client.Get("http://" + address + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, resp.StatusCode)
		}
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit=%d", code)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("monitor listener did not stop")
	}
	if resp, err := client.Get("http://" + address + "/monitor"); err == nil {
		resp.Body.Close()
		t.Fatal("monitor listener remained open")
	}
}

func TestMonitorListenerRejectsInvalidAddress(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "host.toml")
	if err := os.WriteFile(configPath, []byte("base_url = \"http://127.0.0.1:8182\"\ntoken = \"test\"\nrequest_timeout_seconds = 12\nupload_timeout_seconds = 60\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opened := false
	code := runWithComposer(context.Background(), []string{"--config", configPath, "--listen", "127.0.0.1:0", "--monitor-listen", "not-a-hostport"}, io.Discard, io.Discard,
		func(context.Context, fogcast.Paths) (service, error) { opened = true; return &compositionService{}, nil },
		func(service, fogcast.Config, bridgeStarterFactory) (http.Handler, func() error, error) {
			return http.NewServeMux(), func() error { return nil }, nil
		})
	if code != 2 || opened {
		t.Fatalf("invalid monitor-listen: exit=%d service_opened=%v", code, opened)
	}
}
