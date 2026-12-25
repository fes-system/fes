package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/ext4part"
	"github.com/fes-system/fes/sources/software/internal/agentconfig"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
)

type card struct {
	boot    firstBoot
	path    string
	created int
	log     bytes.Buffer
}

func newCard(t *testing.T, seed byte) *card {
	t.Helper()
	root := filepath.Join(t.TempDir(), "fogcast")
	c := &card{path: filepath.Join(root, "agent.toml")}
	c.boot = firstBoot{
		FATRoot:    root,
		FATMounted: func() (bool, error) { return true, nil },
		Random:     bytes.NewReader(bytes.Repeat([]byte{seed}, 32)),
		InspectP3: func() (appliancedata.DataPartitionStatus, error) {
			return appliancedata.DataPartitionStatus{Action: string(ext4part.ActionCreate), CanExpand: true}, nil
		},
		CreateP3: func() error {
			if _, err := os.Lstat(c.path); err == nil {
				t.Error("agent.toml was written before the data partition")
			}
			c.created++
			return nil
		},
		Log: &c.log,
	}
	return c
}

func (c *card) token(t *testing.T) string {
	t.Helper()
	cfg, err := agentconfig.Load(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddress != agentListenAddress {
		t.Fatalf("listen address %q", cfg.ListenAddress)
	}
	return cfg.Token
}

func TestFirstBootProvisionsNewCardOnce(t *testing.T) {
	c := newCard(t, 1)
	if err := c.boot.run(); err != nil {
		t.Fatal(err)
	}
	token := c.token(t)
	if len(token) != 64 || c.created != 1 {
		t.Fatalf("token length %d, partitions created %d", len(token), c.created)
	}
	if strings.Contains(c.log.String(), token) {
		t.Fatal("token was logged")
	}
	c.boot.Random = bytes.NewReader(bytes.Repeat([]byte{9}, 32))
	if err := c.boot.run(); err != nil {
		t.Fatal(err)
	}
	if c.token(t) != token || c.created != 1 {
		t.Fatal("second boot changed a provisioned card")
	}
	if other := newCard(t, 2); other.boot.run() != nil || other.token(t) == token {
		t.Fatal("two cards share a token")
	}
}

func TestFirstBootLeavesExistingConfigurationAlone(t *testing.T) {
	c := newCard(t, 1)
	if err := os.MkdirAll(c.boot.FATRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	// Even an unusable file belongs to its owner.
	if err := os.WriteFile(c.path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.boot.run(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(c.path)
	if err != nil || string(got) != "broken" || c.created != 0 {
		t.Fatalf("got %q, %v, created %d", got, err, c.created)
	}
}

func TestFirstBootReplacesOnlyAnEmptyConfiguration(t *testing.T) {
	put := func(t *testing.T, c *card, body string) {
		t.Helper()
		if err := os.MkdirAll(c.boot.FATRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const note = "agent configuration is empty"

	t.Run("empty", func(t *testing.T) {
		c := newCard(t, 1)
		// A kit in use has its data partition: it must not be created again.
		c.boot.InspectP3 = func() (appliancedata.DataPartitionStatus, error) {
			return appliancedata.DataPartitionStatus{Action: string(ext4part.ActionExpand), CanExpand: true}, nil
		}
		put(t, c, "")
		if err := c.boot.run(); err != nil {
			t.Fatal(err)
		}
		token := c.token(t)
		if len(token) != 64 || c.created != 0 {
			t.Fatalf("token length %d, partitions created %d", len(token), c.created)
		}
		if log := c.log.String(); !strings.Contains(log, note) || strings.Contains(log, token) {
			t.Fatal("the log must name the empty file and not hold the token")
		}
		c.log.Reset()
		if err := c.boot.run(); err != nil || c.token(t) != token || c.log.Len() != 0 {
			t.Fatalf("the next start changed the repaired card: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		c := newCard(t, 1)
		if err := c.boot.run(); err != nil {
			t.Fatal(err)
		}
		if len(c.token(t)) != 64 || strings.Contains(c.log.String(), note) {
			t.Fatalf("log %q", c.log.String())
		}
	})
	for name, body := range map[string]string{"one byte": "\n", "zeros": "\x00\x00\x00", "text": "broken"} {
		t.Run(name, func(t *testing.T) {
			c := newCard(t, 1)
			put(t, c, body)
			if err := c.boot.run(); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(c.path); err != nil || string(got) != body || c.created != 0 || c.log.Len() != 0 {
				t.Fatalf("got %q, %v, created %d, log %q", got, err, c.created, c.log.String())
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		c := newCard(t, 1)
		put(t, c, "owner's")
		if err := os.Chmod(c.path, 0); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.boot.run(); err != nil {
			t.Fatal(err)
		}
		if after, err := os.Lstat(c.path); err != nil || !os.SameFile(before, after) || after.Size() != before.Size() || c.created != 0 {
			t.Fatalf("the unreadable file was replaced: %v, created %d", err, c.created)
		}
	})
	t.Run("link to an empty file", func(t *testing.T) {
		c := newCard(t, 1)
		put(t, c, "")
		target := c.path + ".target"
		if err := os.Rename(c.path, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, c.path); err != nil {
			t.Fatal(err)
		}
		if err := c.boot.run(); err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(c.path); err != nil || got != target || c.created != 0 {
			t.Fatalf("link %q, %v, created %d", got, err, c.created)
		}
		if info, err := os.Stat(target); err != nil || info.Size() != 0 {
			t.Fatalf("the link's target was written: %v", err)
		}
	})
}

func TestFirstBootNeedsMountedFAT(t *testing.T) {
	c := newCard(t, 1)
	c.boot.FATMounted = func() (bool, error) { return false, nil }
	if err := c.boot.run(); err == nil {
		t.Fatal("provisioned without the card's FAT")
	}
	if _, err := os.Lstat(c.boot.FATRoot); !errors.Is(err, os.ErrNotExist) || c.created != 0 {
		t.Fatalf("wrote to the unmounted path: %v, created %d", err, c.created)
	}
}

func TestFirstBootWritesTokenWithoutDataPartition(t *testing.T) {
	for name, change := range map[string]func(*card){
		"inspect fails": func(c *card) {
			c.boot.InspectP3 = func() (appliancedata.DataPartitionStatus, error) {
				return appliancedata.DataPartitionStatus{}, errors.New("unreadable")
			}
		},
		"update pending": func(c *card) {
			c.boot.InspectP3 = func() (appliancedata.DataPartitionStatus, error) {
				return appliancedata.DataPartitionStatus{Action: string(ext4part.ActionCreate), BlockedReason: "pending"}, nil
			}
		},
		"partition exists": func(c *card) {
			c.boot.InspectP3 = func() (appliancedata.DataPartitionStatus, error) {
				return appliancedata.DataPartitionStatus{Action: string(ext4part.ActionExpand), CanExpand: true}, nil
			}
		},
		"create fails": func(c *card) {
			c.boot.CreateP3 = func() error { return errors.New("write error") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCard(t, 1)
			change(c)
			if err := c.boot.run(); err != nil {
				t.Fatal(err)
			}
			c.token(t)
			if c.created != 0 {
				t.Fatal("data partition was changed")
			}
		})
	}
}

func TestFirstBootWithoutRandomnessWritesNothing(t *testing.T) {
	c := newCard(t, 1)
	c.boot.Random = bytes.NewReader([]byte{1, 2, 3})
	if err := c.boot.run(); err == nil {
		t.Fatal("wrote a short token")
	}
	if _, err := os.Lstat(c.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFirstBootAdoptsFesosIdentity(t *testing.T) {
	const id = "12345678-2222-4333-8444-555555555555"
	const tok = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	c := newCard(t, 1)
	agentJSN := filepath.Join(filepath.Dir(c.boot.FATRoot), "FES", "AGENT.JSN")
	if err := os.MkdirAll(filepath.Dir(agentJSN), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentJSN, []byte(`{"target_id":"`+id+`","token":"`+tok+`","port":8182}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Adoption must not require fresh randomness.
	c.boot.Random = bytes.NewReader(nil)
	if err := c.boot.run(); err != nil {
		t.Fatal(err)
	}
	if got := c.token(t); got != tok {
		t.Fatalf("adopted token %q != %q", got, tok)
	}
	gotID, err := os.ReadFile(filepath.Join(c.boot.FATRoot, "target-id"))
	if err != nil || strings.TrimSpace(string(gotID)) != id {
		t.Fatalf("target-id=%q err=%v", gotID, err)
	}
	if strings.Contains(c.log.String(), tok) {
		t.Fatal("adopted token was logged")
	}
}

func TestFirstBootIgnoresCorruptFesosIdentity(t *testing.T) {
	c := newCard(t, 5)
	agentJSN := filepath.Join(filepath.Dir(c.boot.FATRoot), "FES", "AGENT.JSN")
	if err := os.MkdirAll(filepath.Dir(agentJSN), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentJSN, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.boot.run(); err != nil {
		t.Fatal(err)
	}
	if got := c.token(t); len(got) != 64 {
		t.Fatalf("expected fallback random token, got len %d", len(got))
	}
	if _, err := os.Lstat(filepath.Join(c.boot.FATRoot, "target-id")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected target-id written: %v", err)
	}
}

func TestIsMountPoint(t *testing.T) {
	if mounted, err := isMountPoint("/proc"); err != nil || !mounted {
		t.Fatalf("/proc: %v %v", mounted, err)
	}
	if mounted, err := isMountPoint(t.TempDir()); err != nil || mounted {
		t.Fatalf("plain directory: %v %v", mounted, err)
	}
}

// The image build refuses any file with text that reads as a built-in
// credential, so the template for agent.toml must not look like one.
func TestProgramPassesTheImageSecretScan(t *testing.T) {
	scanner, err := filepath.Abs("../../../../image/scripts/scan-target-image-secrets.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"arm", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			root := t.TempDir()
			build := exec.Command("go", "build", "-o", filepath.Join(root, "fes-kit-data"), ".")
			build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("build: %v\n%s", err, out)
			}
			if out, err := exec.Command("sh", scanner, root).CombinedOutput(); err != nil {
				t.Fatalf("scan: %v\n%s", err, out)
			}
		})
	}
}
