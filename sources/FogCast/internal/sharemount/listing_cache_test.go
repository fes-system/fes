//go:build linux

package sharemount

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"
)

// countedTree counts the questions about single files.
type countedTree struct {
	memTree
	stats int
}

func (t *countedTree) Stat(ctx context.Context, p string) (fs.FileInfo, error) {
	t.stats++
	return t.memTree.Stat(ctx, p)
}

func TestAListingAnswersForItsFiles(t *testing.T) {
	ctx := t.Context()
	remote := &countedTree{memTree: memTree{files: map[string][]byte{"top.nes": []byte("1"), "NES/A/a.nes": []byte("12"), "NES/A/b.nes": []byte("123")}}}
	clock := time.Unix(0, 0)
	cached := newListedTree(remote)
	cached.now = func() time.Time { return clock }
	size := func(p string, want int64, asked int) {
		t.Helper()
		remote.stats = 0
		info, err := cached.Stat(ctx, p)
		if err != nil || info.Size() != want || remote.stats != asked {
			t.Fatalf("%s: %v, %v after asking the server %d times, want size %d after %d", p, info, err, remote.stats, want, asked)
		}
	}
	size("NES/A/a.nes", 2, 1) // not listed yet
	for _, folder := range []string{"", "NES/A"} {
		if _, err := cached.ReadDir(ctx, folder); err != nil {
			t.Fatal(err)
		}
	}
	size("top.nes", 1, 0)
	size("NES", 0, 0)
	size("NES/A/a.nes", 2, 0)

	// A file copied since is found, one opened is asked for again.
	remote.files["NES/A/new.nes"] = []byte("1234")
	size("NES/A/new.nes", 4, 1)
	remote.files["NES/A/b.nes"] = []byte("12345")
	if _, err := cached.Open(ctx, "NES/A/b.nes"); err != nil {
		t.Fatal(err)
	}
	size("NES/A/b.nes", 5, 1)

	clock = clock.Add(listingAge + time.Second)
	remote.files["NES/A/a.nes"] = nil
	size("NES/A/a.nes", 0, 1)

	delete(remote.files, "top.nes")
	if _, err := cached.ReadDir(ctx, "gone"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := cached.ReadDir(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := cached.Stat(ctx, "top.nes"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a removed file: %v", err)
	}
	if n := len(cached.listings); n != 1 {
		t.Fatalf("%d listings kept, want the new one only", n)
	}
}
