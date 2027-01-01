// SPDX-License-Identifier: GPL-3.0-or-later

package sshd

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestManagerRunsSSHWheneverALoginIsSaved(t *testing.T) {
	events := make(chan string, 16)
	m := NewManager(func(p Provisioning) (func(), error) {
		events <- "start " + p.Password
		return func() { events <- "stop " + p.Password }, nil
	}, nil)
	m.delay = time.Millisecond
	expect := func(want ...string) {
		t.Helper()
		for _, w := range want {
			select {
			case got := <-events:
				if got != w {
					t.Fatalf("got %q, want %q", got, w)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no %q", w)
			}
		}
		if len(events) != 0 {
			t.Fatalf("unexpected %q", <-events)
		}
	}
	apply := func(p *Provisioning) {
		t.Helper()
		if err := m.Apply(p); err != nil {
			t.Fatal(err)
		}
	}

	apply(nil)
	expect()
	apply(&Provisioning{Password: "a"})
	expect("start a") // already serving when Apply returns
	apply(&Provisioning{Password: "b"})
	expect("stop a", "start b")
	apply(nil)
	expect("stop b")
	apply(&Provisioning{Password: "c"})
	m.Close()
	apply(&Provisioning{Password: "d"})
	expect("start c", "stop c")
}

func TestManagerAppliesOnlyTheNewestChange(t *testing.T) {
	var started []string
	m := NewManager(func(p Provisioning) (func(), error) {
		started = append(started, p.Password)
		return func() {}, nil
	}, nil)
	m.delay = 50 * time.Millisecond
	for _, pw := range []string{"a", "b", "c"} {
		if err := m.Apply(&Provisioning{Password: pw}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	m.Close()
	if !slices.Equal(started, []string{"a", "c"}) {
		t.Fatalf("started %q", started)
	}
}

func TestManagerRetriesAfterSSHCouldNotStart(t *testing.T) {
	boom := errors.New("boom")
	var stop func()
	err := boom
	m := NewManager(func(Provisioning) (func(), error) { return stop, err }, nil)
	if got := m.Apply(&Provisioning{}); !errors.Is(got, boom) {
		t.Fatalf("start error = %v", got)
	}
	err = nil // no error, but SSH is unavailable here
	if got := m.Apply(&Provisioning{}); got != nil || m.stop != nil {
		t.Fatalf("unavailable: err=%v running=%t", got, m.stop != nil)
	}
	stop = func() {}
	if got := m.Apply(&Provisioning{}); got != nil || m.stop == nil {
		t.Fatalf("retry: err=%v running=%t", got, m.stop != nil)
	}
}
