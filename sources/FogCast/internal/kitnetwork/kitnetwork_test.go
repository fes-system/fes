package kitnetwork

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCheck(t *testing.T) {
	good := Settings{Mode: ModeStatic, Address: " 192.168.1.50/24", Gateway: "192.168.1.1 "}
	clean, st, err := Check(good)
	if err != nil {
		t.Fatal(err)
	}
	if clean.Address != "192.168.1.50/24" || clean.Gateway != "192.168.1.1" || len(clean.DNS) != 0 {
		t.Fatalf("clean = %+v", clean)
	}
	if len(st.DNS) != 1 || st.DNS[0].String() != "192.168.1.1" {
		t.Fatalf("DNS should default to the gateway: %v", st.DNS)
	}
	for name, s := range map[string]Settings{
		"no mode":            {Address: "192.168.1.50/24", Gateway: "192.168.1.1"},
		"dhcp with address":  {Mode: ModeDHCP, Address: "192.168.1.50/24"},
		"no prefix":          {Mode: ModeStatic, Address: "192.168.1.50", Gateway: "192.168.1.1"},
		"ipv6":               {Mode: ModeStatic, Address: "fd00::5/64", Gateway: "fd00::1"},
		"network address":    {Mode: ModeStatic, Address: "192.168.1.0/24", Gateway: "192.168.1.1"},
		"broadcast":          {Mode: ModeStatic, Address: "192.168.1.255/24", Gateway: "192.168.1.1"},
		"gateway elsewhere":  {Mode: ModeStatic, Address: "192.168.1.50/24", Gateway: "10.0.0.1"},
		"gateway is the kit": {Mode: ModeStatic, Address: "192.168.1.50/24", Gateway: "192.168.1.50"},
		"/31":                {Mode: ModeStatic, Address: "192.168.1.50/31", Gateway: "192.168.1.51"},
		"loopback":           {Mode: ModeStatic, Address: "127.0.0.5/8", Gateway: "127.0.0.1"},
		"link local":         {Mode: ModeStatic, Address: "169.254.3.4/16", Gateway: "169.254.0.1"},
		"bad dns":            {Mode: ModeStatic, Address: "192.168.1.50/24", Gateway: "192.168.1.1", DNS: []string{"dns.example"}},
		"too many dns":       {Mode: ModeStatic, Address: "192.168.1.50/24", Gateway: "192.168.1.1", DNS: []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "1.0.0.1"}},
	} {
		if _, _, err := Check(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

type fakePort struct {
	mu        sync.Mutex
	statics   []Static
	dhcps     int
	staticErr error
}

func (f *fakePort) ApplyStatic(_ context.Context, s Static) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statics = append(f.statics, s)
	return f.staticErr
}

func (f *fakePort) ApplyDHCP(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dhcps++
	return nil
}

func (f *fakePort) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.statics), f.dhcps
}

func readSaved(t *testing.T, path string) (saved, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return saved{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var s saved
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s, true
}

var static50 = Settings{Mode: ModeStatic, Address: "192.168.1.50/24", Gateway: "192.168.1.1", DNS: []string{"1.1.1.1"}}

func TestStaticIsATrialUntilKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network", "wired.json")
	port := &fakePort{}
	m := New(path, port)
	defer m.Close()
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, d := port.counts(); s != 0 || d != 0 {
		t.Fatalf("no file should leave the image's DHCP alone: %d static, %d dhcp", s, d)
	}
	st, err := m.Set(t.Context(), static50)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Trial || st.TrialRemainingMS <= 0 || st.Address != "192.168.1.50/24" {
		t.Fatalf("state = %+v", st)
	}
	if file, ok := readSaved(t, path); !ok || !file.Trial {
		t.Fatalf("trial not saved: %+v", file)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", info, err)
	}
	st, err = m.Confirm()
	if err != nil || st.Trial {
		t.Fatalf("confirm: %+v %v", st, err)
	}
	if file, _ := readSaved(t, path); file.Trial || file.Address != "192.168.1.50/24" {
		t.Fatalf("kept file = %+v", file)
	}
	if _, err := m.Confirm(); !errors.Is(err, ErrNoTrial) {
		t.Fatalf("second confirm: %v", err)
	}

	// A restart applies the kept address.
	port2 := &fakePort{}
	m2 := New(path, port2)
	defer m2.Close()
	if err := m2.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, d := port2.counts(); s != 1 || d != 0 || port2.statics[0].Prefix.String() != "192.168.1.50/24" {
		t.Fatalf("restart: %d static, %d dhcp", s, d)
	}
	if got := m2.State(); got.Mode != ModeStatic || got.Trial {
		t.Fatalf("restart state = %+v", got)
	}

	// Back to DHCP forgets the address.
	st, err = m2.Set(t.Context(), Settings{Mode: ModeDHCP})
	if err != nil || st.Mode != ModeDHCP {
		t.Fatalf("dhcp: %+v %v", st, err)
	}
	if _, ok := readSaved(t, path); ok {
		t.Fatal("DHCP left the file")
	}
}

func TestAnUnkeptTrialGoesBackToDHCP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wired.json")
	port := &fakePort{}
	m := New(path, port)
	m.TrialFor = 20 * time.Millisecond
	defer m.Close()
	if _, err := m.Set(t.Context(), static50); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		if _, d := port.counts(); d == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the trial never ended")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := m.State(); st.Mode != ModeDHCP || st.Trial {
		t.Fatalf("state after trial = %+v", st)
	}
	if _, ok := readSaved(t, path); ok {
		t.Fatal("an unkept trial left its file")
	}
	if _, err := m.Confirm(); !errors.Is(err, ErrNoTrial) {
		t.Fatalf("confirm after the trial ended: %v", err)
	}
}

func TestStartRevertsATrialAndAnUnreadableFile(t *testing.T) {
	for name, content := range map[string]string{
		"trial":      `{"mode":"static","address":"192.168.1.50/24","gateway":"192.168.1.1","trial":true}`,
		"unreadable": `{"mode":"static"`,
		"invalid":    `{"mode":"static","address":"192.168.1.0/24","gateway":"192.168.1.1"}`,
	} {
		path := filepath.Join(t.TempDir(), "wired.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		port := &fakePort{}
		m := New(path, port)
		if err := m.Start(t.Context()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s, d := port.counts(); s != 0 || d != 1 {
			t.Fatalf("%s: %d static, %d dhcp", name, s, d)
		}
		if _, ok := readSaved(t, path); ok {
			t.Fatalf("%s: file kept", name)
		}
		m.Close()
	}
}

func TestAStaticAddressThatFailsGoesBackToDHCP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wired.json")
	port := &fakePort{staticErr: errors.New("ip: no such device")}
	m := New(path, port)
	defer m.Close()
	_, err := m.Set(t.Context(), static50)
	if err == nil || !strings.Contains(err.Error(), "no such device") {
		t.Fatalf("err = %v", err)
	}
	if _, d := port.counts(); d != 1 {
		t.Fatal("DHCP did not come back")
	}
	if st := m.State(); st.Mode != ModeDHCP {
		t.Fatalf("state = %+v", st)
	}
	if _, ok := readSaved(t, path); ok {
		t.Fatal("a failed address stayed saved")
	}
}

// A cancelled request still brings DHCP back when its address fails.
type ctxPort struct {
	fakePort
	dhcpCtxErr error
}

func (p *ctxPort) ApplyStatic(context.Context, Static) error { return errors.New("ip failed") }
func (p *ctxPort) ApplyDHCP(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dhcps++
	p.dhcpCtxErr = ctx.Err()
	return ctx.Err()
}

func TestAFailedStaticFallsBackEvenWhenTheRequestIsGone(t *testing.T) {
	port := &ctxPort{}
	m := New(filepath.Join(t.TempDir(), "wired.json"), port)
	defer m.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Set(ctx, static50); err == nil {
		t.Fatal("no error")
	}
	if port.dhcps != 1 || port.dhcpCtxErr != nil {
		t.Fatalf("fallback ran %d times with ctx err %v", port.dhcps, port.dhcpCtxErr)
	}
}

// A replacement that cannot be saved leaves the running trial and its
// timer alone.
func TestAFailedSaveKeepsTheRunningTrial(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "network", "wired.json")
	port := &fakePort{}
	m := New(path, port)
	m.TrialFor = 300 * time.Millisecond
	defer m.Close()
	if _, err := m.Set(t.Context(), static50); err != nil {
		t.Fatal(err)
	}
	// Make the save fail: the file's directory becomes a file.
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	other := static50
	other.Address = "192.168.1.60/24"
	if _, err := m.Set(t.Context(), other); err == nil {
		t.Fatal("save did not fail")
	}
	if st := m.State(); !st.Trial || st.Address != "192.168.1.50/24" {
		t.Fatalf("state = %+v", st)
	}
	for deadline := time.Now().Add(3 * time.Second); ; {
		if _, d := port.counts(); d == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the running trial lost its timer")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
