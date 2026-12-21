//go:build linux

package tenfoot

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMenuDisplayAudioPlayerLatestWinsAndCloseSafe(t *testing.T) {
	started := make(chan int16, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var got []int16
	p := newMenuDisplayAudioPlayer(context.Background(), func(_ context.Context, pcm []int16) error {
		first := pcm[0]
		select {
		case started <- first:
			<-release
		default:
		}
		mu.Lock()
		got = append(got, first)
		mu.Unlock()
		return nil
	})

	// First blip enters sink and blocks.
	p.PlayMenuSound(MenuSoundMove, []int16{1, 1})
	if v := <-started; v != 1 {
		t.Fatalf("first sample=%d, want 1", v)
	}
	// Rapid subsequent blips must not block and latest (4) replaces earlier queued items.
	p.PlayMenuSound(MenuSoundMove, []int16{2, 2})
	p.PlayMenuSound(MenuSoundConfirm, []int16{3, 3})
	p.PlayMenuSound(MenuSoundBack, []int16{4, 4})
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if len(got) != 2 || got[0] != 1 || got[1] != 4 {
		t.Fatalf("got=%v, want [1 4]", got)
	}
	mu.Unlock()

	// Concurrent PlayMenuSound + Close must not panic or race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int16) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				p.PlayMenuSound(MenuSoundMove, []int16{id, id})
			}
		}(int16(i))
	}
	time.Sleep(2 * time.Millisecond)
	p.Close()
	wg.Wait()
	// Repeated Close is safe.
	p.Close()
}

func TestMenuDisplayAudioPlayerAppIntegration(t *testing.T) {
	seen := make(chan int, 2)
	p := newMenuDisplayAudioPlayer(context.Background(), func(_ context.Context, pcm []int16) error {
		seen <- len(pcm)
		return nil
	})
	defer p.Close()

	app := NewApp(NewClient("http://127.0.0.1:0", nil), 1280, 720, 10)
	app.SetMenuAudio(p)
	app.SetMenuSounds(true)
	app.HandleCommand(CmdRight, time.Now())

	select {
	case n := <-seen:
		if n != len(MenuSoundPCM(MenuSoundMove)) {
			t.Fatalf("got %d samples, want %d", n, len(MenuSoundPCM(MenuSoundMove)))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for menu sound dispatch")
	}
}
