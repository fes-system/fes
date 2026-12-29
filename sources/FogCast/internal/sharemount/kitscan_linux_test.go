//go:build linux

package sharemount

// Kit check of fes PR 1685 (not committed): a second host on a spare port,
// its own state, reading a synthetic share that answers each stat in 10 ms.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type info struct {
	name string
	size int64
	dir  bool
}

func (i info) Name() string { return i.name }
func (i info) Size() int64  { return i.size }
func (i info) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (i info) ModTime() time.Time { return time.Unix(1700000000, 0) }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

type slowTree struct{ dirs map[string][]fs.FileInfo }

func (t *slowTree) add(dir, ext string, n int) {
	for i := range n {
		t.dirs[dir] = append(t.dirs[dir], info{name: fmt.Sprintf("Game %05d%s", i, ext), size: 24592})
	}
}
func (t *slowTree) Stat(_ context.Context, p string) (fs.FileInfo, error) {
	time.Sleep(10 * time.Millisecond)
	if _, ok := t.dirs[p]; ok {
		return info{name: filepath.Base(p), dir: true}, nil
	}
	for _, e := range t.dirs[filepath.Dir(p)] {
		if e.Name() == filepath.Base(p) {
			return e, nil
		}
	}
	return nil, fs.ErrNotExist
}
func (t *slowTree) ReadDir(_ context.Context, p string) ([]fs.FileInfo, error) {
	time.Sleep(10 * time.Millisecond)
	if filepath.Dir(p) == "Big/NES" {
		time.Sleep(500 * time.Millisecond)
	}
	return t.dirs[p], nil
}

type rom struct{ path string }

func (r rom) ReadAt(b []byte, off int64) (int, error) {
	data := make([]byte, 24592)
	copy(data, "NES\x1a\x01\x01")
	copy(data[100:], r.path)
	if off >= int64(len(data)) {
		return 0, io.EOF
	}
	n := copy(b, data[off:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}
func (rom) Close() error                                                 { return nil }
func (t *slowTree) Open(_ context.Context, p string) (remoteFile, error) { return rom{p}, nil }
func (t *slowTree) Close() error                                         { return nil }

func TestKitScan(t *testing.T) {
	host := os.Getenv("KITSCAN_HOST")
	if host == "" {
		t.Skip()
	}
	work := t.TempDir()
	tree := &slowTree{dirs: map[string][]fs.FileInfo{"": {info{name: "MAME", dir: true}, info{name: "NES", dir: true}, info{name: "C64", dir: true}}}}
	tree.add("MAME", ".zip", 3000)
	tree.add("NES", ".nes", 1700)
	tree.add("C64", ".prg", 40)
	tree.dirs[""] = append(tree.dirs[""], info{name: "Big", dir: true})
	tree.dirs["Big"] = []fs.FileInfo{info{name: "NES", dir: true}}
	for i := range 100 {
		sub := fmt.Sprintf("Set %03d", i)
		tree.dirs["Big/NES"] = append(tree.dirs["Big/NES"], info{name: sub, dir: true})
		tree.add("Big/NES/"+sub, ".nes", 17)
	}
	m, err := mountTree(context.Background(), tree, "//slow/games", filepath.Join(work, "share"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	share := filepath.Join(work, "share")
	cfg := filepath.Join(work, "config.toml")
	os.Mkdir(filepath.Join(work, "state"), 0o700)
	os.Mkdir(filepath.Join(work, "staging"), 0o700)
	os.WriteFile(cfg, fmt.Appendf(nil, "base_url = \"http://127.0.0.1:1\"\ntoken = \"x\"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 60\nstate = %q\nstaging = %q\n[library]\nfolder_watch_seconds = 0\n[[libraries]]\nid = \"arcade-main\"\nsystem = \"arcade\"\nroot = %q\n", work+"/state", work+"/staging", share+"/MAME"), 0o600)
	log, _ := os.Create(filepath.Join(work, "host.log"))
	cmd := exec.Command(host, "-config", cfg, "-listen", "127.0.0.1:8799", "-headless")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		b, _ := os.ReadFile(log.Name())
		t.Logf("host log tail: %s", b[max(0, len(b)-1500):])
	}()
	begin := time.Now()
	call := func(method, path string, body any) (int, string) {
		raw, _ := json.Marshal(body)
		if body == nil {
			raw = nil
		}
		req, _ := http.NewRequest(method, "http://127.0.0.1:8799/api/v1"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			t.Logf("%6.1fs %s %s -> FAILED after %.1fs: %v", time.Since(begin).Seconds(), method, path, time.Since(start).Seconds(), err)
			return 0, ""
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if method != "GET" {
			t.Logf("%6.1fs %s %s -> %d in %.2fs", time.Since(begin).Seconds(), method, path, resp.StatusCode, time.Since(start).Seconds())
		}
		return resp.StatusCode, string(out)
	}
	for range 60 {
		if c, err := http.Get("http://127.0.0.1:8799/api/v1/library/scan"); err == nil {
			c.Body.Close()
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	watch := func(limit time.Duration) {
		last := ""
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			_, body := call("GET", "/library/scan", nil)
			var st struct {
				Running bool
				Roots   []struct {
					RootID string `json:"root_id"`
					State  string
					Games  int
				}
			}
			json.Unmarshal([]byte(body), &st)
			line := fmt.Sprintf("running=%v", st.Running)
			for _, r := range st.Roots {
				g := ""
				if r.State != "scanning" {
					g = fmt.Sprintf("/%d", r.Games)
				}
				line += fmt.Sprintf(" %s=%s%s", r.RootID, r.State, g)
			}
			if line != last {
				t.Logf("%6.1fs scan %s", time.Since(begin).Seconds(), line)
				last = line
			}
			if !st.Running {
				return
			}
		}
	}
	if os.Getenv("KITSCAN_PLAN") != "" {
		plan := func(limit time.Duration) {
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:8799/api/v1/library/folder-plan?root="+share+"/Big", nil)
			start := time.Now()
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Logf("plan ended after %.1fs: %v", time.Since(start).Seconds(), err)
				return
			}
			defer resp.Body.Close()
			out, _ := io.ReadAll(resp.Body)
			t.Logf("plan -> %d after %.1fs: %s", resp.StatusCode, time.Since(start).Seconds(), out)
		}
		done := make(chan struct{})
		go func() { plan(3 * time.Minute); close(done) }()
		for running := true; running; {
			select {
			case <-done:
				running = false
			case <-time.After(5 * time.Second):
				_, body := call("GET", "/library/folder-plan/progress?root="+share+"/Big", nil)
				t.Logf("%6.1fs progress %s", time.Since(begin).Seconds(), body)
			}
		}
		t.Log("-- stop a plan after 3 s")
		plan(3 * time.Second)
		time.Sleep(time.Second)
		_, body := call("GET", "/library/folder-plan/progress?root="+share+"/Big", nil)
		t.Logf("progress after the stop %s", body)
		return
	}
	type lib struct {
		ID     string `json:"id"`
		System string `json:"system"`
		Root   string `json:"root"`
	}
	arcade, nes, c64 := lib{"arcade-main", "arcade", share + "/MAME"}, lib{"nes-main", "nes", share + "/NES"}, lib{"c64-main", "c64", share + "/C64"}
	save := func(libs ...lib) {
		call("PATCH", "/library/settings", map[string]any{"libraries": libs, "scan_in_background": true})
	}
	call("POST", "/library/scan", nil)
	time.Sleep(3 * time.Second)
	t.Log("-- add the 1,700-file NES folder while the arcade scan runs")
	save(arcade, nes)
	time.Sleep(2 * time.Second)
	t.Log("-- add another folder while that scan runs")
	save(arcade, nes, c64)
	watch(5 * time.Minute)
	t.Log("-- change one folder with no scan running")
	save(arcade, nes, lib{"c64-main", "c64", share})
	watch(2 * time.Minute)
	t.Log("-- scan one folder")
	call("POST", "/library/scan?root_id=nes-main", nil)
	watch(2 * time.Minute)
	t.Log("-- remove a folder")
	save(arcade, nes)
	watch(2 * time.Minute)
}
