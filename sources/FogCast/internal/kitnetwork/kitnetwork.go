// Package kitnetwork keeps a kit's wired address: DHCP, as the image starts
// it, or a static IPv4 address the person typed. The choice is a small JSON
// file on FESDATA3 (the root filesystem is read-only); the kit host applies
// it at start and when it changes.
//
// A new static address starts as a trial. Unless it is confirmed within
// TrialFor, the kit goes back to DHCP, so a wrong address cannot strand a
// kit off its network. A trial still pending when the host starts (the kit
// restarted mid-trial) also goes back to DHCP.
package kitnetwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
)

// DefaultPath is where a kit keeps its wired choice.
const DefaultPath = "/run/fogcast/fesdata3/network/wired.json"

// TrialFor is how long a new static address waits to be confirmed.
const TrialFor = 2 * time.Minute

// Modes.
const (
	ModeDHCP   = "dhcp"
	ModeStatic = "static"
)

// fallbackFor bounds going back to DHCP after a failure, apart from the
// request that failed.
const fallbackFor = 30 * time.Second

// maxDNS is how many name servers a static address may name.
const maxDNS = 3

// Settings is the wired choice. Address is IPv4 CIDR (192.168.1.50/24);
// DNS defaults to the gateway when empty.
type Settings struct {
	Mode    string   `json:"mode"`
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

// Static is a checked static address.
type Static struct {
	Prefix  netip.Prefix
	Gateway netip.Addr
	DNS     []netip.Addr
}

// State is the choice in force, and whether it still waits to be kept.
type State struct {
	Settings
	Trial            bool  `json:"trial"`
	TrialRemainingMS int64 `json:"trial_remaining_ms,omitempty"`
}

// ErrInvalid marks settings that do not describe a usable address.
var ErrInvalid = errors.New("invalid network settings")

// ErrNoTrial is Confirm with no address waiting to be kept.
var ErrNoTrial = errors.New("no new address is waiting to be kept")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Check normalises s and, for a static address, returns it parsed. The
// address must be a unicast IPv4 host address in a /8 to /30 network, and
// the gateway another host in that network.
func Check(s Settings) (Settings, Static, error) {
	mode := strings.TrimSpace(s.Mode)
	switch mode {
	case ModeDHCP:
		if s.Address != "" || s.Gateway != "" || len(s.DNS) != 0 {
			return Settings{}, Static{}, invalid("DHCP takes no address")
		}
		return Settings{Mode: ModeDHCP}, Static{}, nil
	case ModeStatic:
	default:
		return Settings{}, Static{}, invalid("mode must be dhcp or static")
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(s.Address))
	if err != nil || !prefix.Addr().Is4() {
		return Settings{}, Static{}, invalid("address must look like 192.168.1.50/24")
	}
	if bits := prefix.Bits(); bits < 8 || bits > 30 {
		return Settings{}, Static{}, invalid("the network size must be /8 to /30")
	}
	addr := prefix.Addr()
	if !hostAddr(addr) {
		return Settings{}, Static{}, invalid("%s cannot be a kit's address", addr)
	}
	network := prefix.Masked()
	if addr == network.Addr() || addr == broadcast(network) {
		return Settings{}, Static{}, invalid("%s is the network's own address, not a host", addr)
	}
	gw, err := netip.ParseAddr(strings.TrimSpace(s.Gateway))
	if err != nil || !gw.Is4() {
		return Settings{}, Static{}, invalid("the gateway must look like 192.168.1.1")
	}
	if !network.Contains(gw) || gw == network.Addr() || gw == broadcast(network) || !hostAddr(gw) {
		return Settings{}, Static{}, invalid("the gateway must be another address in %s", network)
	}
	if gw == addr {
		return Settings{}, Static{}, invalid("the gateway cannot be your FES's own address")
	}
	st := Static{Prefix: prefix, Gateway: gw}
	out := Settings{Mode: ModeStatic, Address: prefix.String(), Gateway: gw.String()}
	if len(s.DNS) > maxDNS {
		return Settings{}, Static{}, invalid("name at most %d DNS servers", maxDNS)
	}
	for _, raw := range s.DNS {
		dns, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !dns.Is4() || !hostAddr(dns) {
			return Settings{}, Static{}, invalid("DNS servers must look like 192.168.1.1")
		}
		st.DNS = append(st.DNS, dns)
		out.DNS = append(out.DNS, dns.String())
	}
	if len(st.DNS) == 0 {
		st.DNS = []netip.Addr{gw}
	}
	return out, st, nil
}

func hostAddr(a netip.Addr) bool {
	return a.Is4() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast() &&
		!a.IsLinkLocalUnicast() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func broadcast(network netip.Prefix) netip.Addr {
	b := network.Addr().As4()
	host := uint32(1)<<(32-network.Bits()) - 1
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]) | host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// Applier puts an address on the wired port.
type Applier interface {
	ApplyStatic(ctx context.Context, s Static) error
	ApplyDHCP(ctx context.Context) error
}

// saved is the file's content.
type saved struct {
	Settings
	Trial bool `json:"trial,omitempty"`
}

// Manager owns the wired choice on one kit.
type Manager struct {
	path  string
	apply Applier
	// TrialFor and Now are for tests.
	TrialFor time.Duration
	Now      func() time.Time
	Logf     func(format string, args ...any)

	mu         sync.Mutex
	cur        saved
	trialUntil time.Time
	trialTimer *time.Timer
	trialGen   uint64
	closed     bool
}

// New returns a Manager keeping its choice at path.
func New(path string, apply Applier) *Manager {
	return &Manager{path: path, apply: apply, TrialFor: TrialFor, cur: saved{Settings: Settings{Mode: ModeDHCP}}}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) logf(format string, args ...any) {
	if m.Logf != nil {
		m.Logf(format, args...)
	}
}

// Start reads the saved choice and applies a kept static address. With no
// file, DHCP (which the image already runs) stays as it is. A trial left
// from before a restart, or an unreadable file, goes back to DHCP.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var file saved
	if err == nil {
		err = json.Unmarshal(data, &file)
	}
	var st Static
	if err == nil {
		file.Settings, st, err = Check(file.Settings)
	}
	if err != nil || file.Trial || file.Mode != ModeStatic {
		if err != nil {
			m.logf("kitnetwork: %s unusable, using DHCP: %v", m.path, err)
		} else if file.Trial {
			m.logf("kitnetwork: a static address was never kept, using DHCP")
		}
		return m.useDHCPLocked(ctx)
	}
	if err := m.apply.ApplyStatic(ctx, st); err != nil {
		m.logf("kitnetwork: static %s failed, using DHCP: %v", file.Address, err)
		return errors.Join(err, m.useDHCPLocked(ctx))
	}
	m.cur = file
	return nil
}

// State is the choice in force.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stateLocked()
}

func (m *Manager) stateLocked() State {
	st := State{Settings: m.cur.Settings, Trial: m.cur.Trial}
	st.DNS = append([]string(nil), m.cur.DNS...)
	if m.cur.Trial {
		if left := m.trialUntil.Sub(m.now()); left > 0 {
			st.TrialRemainingMS = left.Milliseconds()
		}
	}
	return st
}

// Set applies a new choice. DHCP applies at once and is kept. A static
// address applies as a trial that goes back to DHCP unless Confirm comes
// within TrialFor; if it cannot be applied, DHCP comes back at once.
func (m *Manager) Set(ctx context.Context, s Settings) (State, error) {
	clean, st, err := Check(s)
	if err != nil {
		return State{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return State{}, errors.New("kit network is closed")
	}
	if clean.Mode == ModeDHCP {
		if err := m.useDHCPLocked(ctx); err != nil {
			return m.stateLocked(), err
		}
		return m.stateLocked(), nil
	}
	next := saved{Settings: clean, Trial: true}
	// A failed save changes nothing: a trial already running keeps its
	// timer and still falls back.
	if err := m.writeLocked(next); err != nil {
		return m.stateLocked(), err
	}
	m.stopTrialLocked()
	if err := m.apply.ApplyStatic(ctx, st); err != nil {
		m.logf("kitnetwork: static %s failed, using DHCP: %v", clean.Address, err)
		// The request may be gone (cancelled, timed out); DHCP must come
		// back regardless.
		fallback, cancel := context.WithTimeout(context.Background(), fallbackFor)
		defer cancel()
		return m.stateLocked(), errors.Join(err, m.useDHCPLocked(fallback))
	}
	m.cur = next
	m.trialGen++
	gen := m.trialGen
	m.trialUntil = m.now().Add(m.TrialFor)
	m.trialTimer = time.AfterFunc(m.TrialFor, func() { m.endTrial(gen) })
	return m.stateLocked(), nil
}

// Confirm keeps the static address on trial.
func (m *Manager) Confirm() (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cur.Trial {
		return m.stateLocked(), ErrNoTrial
	}
	kept := m.cur
	kept.Trial = false
	if err := m.writeLocked(kept); err != nil {
		return m.stateLocked(), err
	}
	m.stopTrialLocked()
	m.cur = kept
	return m.stateLocked(), nil
}

// Close stops a trial's timer. The address on the port stays as it is; the
// next Start reverts a trial that was never kept.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.stopTrialLocked()
}

func (m *Manager) endTrial(gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || gen != m.trialGen || !m.cur.Trial {
		return
	}
	m.logf("kitnetwork: static %s was not kept, going back to DHCP", m.cur.Address)
	ctx, cancel := context.WithTimeout(context.Background(), fallbackFor)
	defer cancel()
	if err := m.useDHCPLocked(ctx); err != nil {
		m.logf("kitnetwork: back to DHCP: %v", err)
	}
}

func (m *Manager) stopTrialLocked() {
	m.trialGen++
	if m.trialTimer != nil {
		m.trialTimer.Stop()
		m.trialTimer = nil
	}
	m.trialUntil = time.Time{}
}

// useDHCPLocked forgets any static choice and runs DHCP.
func (m *Manager) useDHCPLocked(ctx context.Context) error {
	m.stopTrialLocked()
	m.cur = saved{Settings: Settings{Mode: ModeDHCP}}
	rmErr := os.Remove(m.path)
	if errors.Is(rmErr, fs.ErrNotExist) {
		rmErr = nil
	}
	return errors.Join(rmErr, m.apply.ApplyDHCP(ctx))
}

func (m *Manager) writeLocked(s saved) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	return atomicwrite.WriteFile(m.path, append(data, '\n'), 0o600)
}
