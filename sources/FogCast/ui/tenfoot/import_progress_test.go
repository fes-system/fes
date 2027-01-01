// SPDX-License-Identifier: GPL-3.0-or-later

package tenfoot

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSetupMediaImportShowsHowFarItIs(t *testing.T) {
	id := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"media_id":"`+id+`","size":200}`)
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	line := func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.coreLibrary.Status
	}
	a.coreLibrary.Status = "Choose a file from this launcher or a saved media drive."
	var lines []string
	// Each read of the file sees the line that the read before it left.
	file := io.MultiReader(
		bytes.NewReader(make([]byte, 50)),
		readerFunc(func([]byte) (int, error) { lines = append(lines, line()); return 0, io.EOF }),
		bytes.NewReader(make([]byte, 150)),
		readerFunc(func([]byte) (int, error) { lines = append(lines, line()); return 0, io.EOF }),
	)
	if _, err := a.importSetupMedia(context.Background(), "blob", "work.hdf", 200, file); err != nil {
		t.Fatal(err)
	}
	// The client may stop at the declared size, before the last reader.
	if len(lines) == 0 || lines[0] != "Copying 25%: work.hdf" {
		t.Fatalf("lines during the copy = %q", lines)
	}
	if got := line(); got != "Checking work.hdf…" {
		t.Fatalf("line after the copy = %q", got)
	}

	closed, cancel := context.WithCancel(context.Background())
	cancel()
	a.setImportStatus(closed, "Copying 50%: work.hdf")
	if got := line(); got != "Checking work.hdf…" {
		t.Fatalf("a closed page's import changed the line to %q", got)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
