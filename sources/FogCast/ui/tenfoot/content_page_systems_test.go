package tenfoot

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

type recordingContentSystems struct {
	mu   sync.Mutex
	sent [][]string
}

func (r *recordingContentSystems) SetContentPageSystems(_ context.Context, systems []string, _ map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, append([]string(nil), systems...))
	return nil
}

func TestContentPageSystemsFollowTheInstalledCores(t *testing.T) {
	a := &App{}
	a.localCores = &fakeLocalCores{cores: []localcores.Core{
		{CoreID: "mister.gameboy", PackageID: "p1"},
		{CoreID: "fes.atari-st", PackageID: "p2"},
		// Installed but with no catalog entry: adds nothing.
		{CoreID: "fes.sideloaded", PackageID: "p3"},
		// Not installed (no package): adds nothing.
		{CoreID: "mister.nes"},
	}}
	a.coreInfo = coreinfo.FromRecords([]corecatalog.CoreRecord{
		{Core: corecatalog.CoreV2{CoreID: "mister.gameboy", System: "gb",
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".gb", ".gbc"}}}},
		{Core: corecatalog.CoreV2{CoreID: "fes.atari-st", System: "atari-st"}},
		{Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes"}},
	})
	got, coreSystems, err := a.contentPageSystems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(coreSystems) != 2 || coreSystems["fes.atari-st"] != "atari-st" || coreSystems["mister.gameboy"] != "gb" {
		t.Fatalf("core systems = %v", coreSystems)
	}
	// The Game Boy core also plays Game Boy Color files.
	if want := []string{"atari-st", "gb", "gbc"}; !slices.Equal(got, want) {
		t.Fatalf("systems = %v, want %v", got, want)
	}

	host := &recordingContentSystems{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.followContentPageSystems(ctx, host); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		host.mu.Lock()
		n := len(host.sent)
		host.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if len(host.sent) == 0 || !slices.Equal(host.sent[0], []string{"atari-st", "gb", "gbc"}) {
		t.Fatalf("sent = %v", host.sent)
	}
}
