package main

import (
	"bytes"
	"net"
	"path/filepath"
	"testing"
)

func TestRunPrintsOneStatusLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runtime.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 128)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("{\"protocol\":2,\"ok\":true,\"menu_display\":{\"available\":true}}\n"))
	}()
	var out bytes.Buffer
	if err := run(path, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{\"protocol\":2,\"ok\":true,\"menu_display\":{\"available\":true}}\n" {
		t.Fatalf("status = %q", out.String())
	}
	<-done
}
