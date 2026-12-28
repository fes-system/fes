package btagent

import (
	"cmp"
	"context"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
)

type switch2EventKind uint8

const (
	switch2EventConnected switch2EventKind = iota + 1
	switch2EventDisconnected
	switch2EventAttemptFailed
)

type switch2Event struct {
	Kind        switch2EventKind
	Address     string
	AdapterPath string
	Bond        bool // a Connected event for a pad that has just paired
	Err         error
}

type switch2ConnectTarget struct {
	Address     string
	AddressType string
	AdapterMAC  string
	AdapterPath string
	Bond        bool
	DialTimeout time.Duration
	// PairCtx bounds in-flight dial/ATT bonding to the active pairing window
	// while letting an already-completed session outlive /pairing/stop.
	PairCtx context.Context
}

type switch2DialFunc func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error)
type switch2GamepadFunc func(path string) (switch2Gamepad, error)

type switch2ActiveSession struct {
	cancel      context.CancelFunc
	player      int
	adapterPath string
	handshaking bool
}

type switch2Connecting struct {
	cancel      context.CancelFunc
	adapterPath string
}

type switch2Manager struct {
	store      *switch2Store
	uinputPath string
	dial       switch2DialFunc
	newGamepad switch2GamepadFunc
	events     chan switch2Event

	mu         sync.Mutex
	dialMu     sync.Mutex
	storeMu    sync.Mutex
	bonded     map[string]switch2BondRecord
	sessions   map[string]*switch2ActiveSession
	connecting map[string]switch2Connecting
	rrIndex    int
	closed     bool
}

func newSwitch2Manager(store *switch2Store, events chan switch2Event) *switch2Manager {
	if store == nil {
		store = newSwitch2Store("")
	}
	bonded, err := store.load()
	if err != nil {
		log.Printf("bluetooth: switch2 state load %s: %v", store.path, err)
	}
	return &switch2Manager{
		store:      store,
		dial:       dialSwitch2L2CAP,
		newGamepad: openSwitch2UInputGamepad,
		events:     events,
		bonded:     bonded,
		sessions:   map[string]*switch2ActiveSession{},
		connecting: map[string]switch2Connecting{},
	}
}

func (m *switch2Manager) BondedRecord(addr string) (switch2BondRecord, bool) {
	if m == nil {
		return switch2BondRecord{}, false
	}
	addr = strings.ToUpper(strings.TrimSpace(addr))
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.bonded[addr]
	return rec, ok
}

func (m *switch2Manager) IsConnected(addr string) bool {
	if m == nil {
		return false
	}
	addr = strings.ToUpper(strings.TrimSpace(addr))
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[addr]
	return ok && !s.handshaking
}

func (m *switch2Manager) IsConnecting(addr string) bool {
	if m == nil {
		return false
	}
	addr = strings.ToUpper(strings.TrimSpace(addr))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.connecting[addr]; ok {
		return true
	}
	s, ok := m.sessions[addr]
	return ok && s.handshaking
}

func (m *switch2Manager) connectingCountLocked() int {
	n := len(m.connecting)
	for _, s := range m.sessions {
		if s.handshaking {
			n++
		}
	}
	return n
}

func (m *switch2Manager) ConnectingCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connectingCountLocked()
}

func (m *switch2Manager) ConnectingCountForAdapter(adapterPath string) int {
	if m == nil || adapterPath == "" {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.connecting {
		if c.adapterPath == adapterPath {
			n++
		}
	}
	for _, s := range m.sessions {
		if s.handshaking && s.adapterPath == adapterPath {
			n++
		}
	}
	return n
}

func (m *switch2Manager) Devices() []DeviceStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]DeviceStatus{}
	for addr, rec := range m.bonded {
		name := rec.Name
		if name == "" {
			name = switch2ProName
		}
		s := m.sessions[addr]
		seen[addr] = DeviceStatus{
			Address:   addr,
			Name:      name,
			Kind:      "Gamepad",
			Connected: s != nil && !s.handshaking,
		}
	}
	for addr, s := range m.sessions {
		if s.handshaking {
			continue
		}
		if _, exists := seen[addr]; !exists {
			seen[addr] = DeviceStatus{
				Address:   addr,
				Name:      switch2ProName,
				Kind:      "Gamepad",
				Connected: true,
			}
		}
	}
	out := make([]DeviceStatus, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	return out
}

func (m *switch2Manager) HasAddress(addr string) bool {
	if m == nil {
		return false
	}
	addr = strings.ToUpper(strings.TrimSpace(addr))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bonded[addr]; ok {
		return true
	}
	_, ok := m.sessions[addr]
	return ok
}

func (m *switch2Manager) NextReconnectTarget() (switch2BondRecord, bool) {
	if m == nil {
		return switch2BondRecord{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(m.bonded) == 0 || m.connectingCountLocked() > 0 {
		return switch2BondRecord{}, false
	}
	var addrs []string
	for addr := range m.bonded {
		if _, up := m.sessions[addr]; up {
			continue
		}
		addrs = append(addrs, addr)
	}
	if len(addrs) == 0 {
		return switch2BondRecord{}, false
	}
	slices.SortFunc(addrs, cmp.Compare[string])
	idx := m.rrIndex % len(addrs)
	m.rrIndex = (idx + 1) % len(addrs)
	return m.bonded[addrs[idx]], true
}

func (m *switch2Manager) StartConnect(ctx context.Context, target switch2ConnectTarget, basePlayer int) bool {
	if m == nil {
		return false
	}
	if target.Bond && target.PairCtx != nil && target.PairCtx.Err() != nil {
		return false
	}
	addr := strings.ToUpper(strings.TrimSpace(target.Address))
	if addr == "" || target.AdapterMAC == "" {
		return false
	}
	target.Address = addr

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	if _, up := m.sessions[addr]; up {
		m.mu.Unlock()
		return false
	}
	if _, busy := m.connecting[addr]; busy {
		m.mu.Unlock()
		return false
	}
	sessCtx, cancel := context.WithCancel(ctx)
	m.connecting[addr] = switch2Connecting{cancel: cancel, adapterPath: target.AdapterPath}
	if target.AddressType == "" {
		if rec, ok := m.bonded[addr]; ok {
			target.AddressType = rec.AddressType
		}
	}
	m.mu.Unlock()

	go m.runConnect(sessCtx, cancel, target, basePlayer)
	return true
}

func (m *switch2Manager) runConnect(sessCtx context.Context, cancel context.CancelFunc, target switch2ConnectTarget, basePlayer int) {
	var (
		readyMu       sync.Mutex
		ready         bool
		stopPairWatch func() bool
	)
	if target.Bond && target.PairCtx != nil {
		stopPairWatch = context.AfterFunc(target.PairCtx, func() {
			readyMu.Lock()
			alreadyReady := ready
			readyMu.Unlock()
			if !alreadyReady {
				cancel()
			}
		})
		defer stopPairWatch()
	}

	m.dialMu.Lock()
	// Give BlueZ StopDiscovery a moment to settle at HCI level before raw L2CAP connect.
	settle := time.NewTimer(80 * time.Millisecond)
	select {
	case <-sessCtx.Done():
		settle.Stop()
		m.dialMu.Unlock()
		cancel()
		m.finishConnecting(target.Address)
		m.emit(switch2Event{Kind: switch2EventAttemptFailed, Address: target.Address, AdapterPath: target.AdapterPath, Err: sessCtx.Err()})
		return
	case <-settle.C:
	}

	conn, resolvedType, err := m.dial(sessCtx, target.AdapterMAC, target.Address, target.AddressType, target.DialTimeout)
	m.dialMu.Unlock()
	if err != nil {
		cancel()
		m.finishConnecting(target.Address)
		m.emit(switch2Event{Kind: switch2EventAttemptFailed, Address: target.Address, AdapterPath: target.AdapterPath, Err: err})
		return
	}

	gamepad, err := m.newGamepad(m.uinputPath)
	if err != nil {
		_ = conn.Close()
		cancel()
		m.finishConnecting(target.Address)
		m.emit(switch2Event{Kind: switch2EventAttemptFailed, Address: target.Address, AdapterPath: target.AdapterPath, Err: err})
		return
	}

	player := m.nextPlayer(basePlayer)
	m.mu.Lock()
	if m.closed || sessCtx.Err() != nil {
		m.mu.Unlock()
		cancel()
		_ = conn.Close()
		_ = gamepad.Close()
		m.finishConnecting(target.Address)
		m.emit(switch2Event{Kind: switch2EventAttemptFailed, Address: target.Address, AdapterPath: target.AdapterPath, Err: sessCtx.Err()})
		return
	}
	delete(m.connecting, target.Address)
	m.sessions[target.Address] = &switch2ActiveSession{cancel: cancel, player: player, adapterPath: target.AdapterPath, handshaking: true}
	m.mu.Unlock()

	var saveErr error
	err = runSwitch2Session(sessCtx, conn, gamepad, switch2SessionOptions{
		Address:    target.Address,
		AdapterMAC: target.AdapterMAC,
		Player:     player,
		Bond:       target.Bond,
	}, func() {
		readyMu.Lock()
		if target.Bond && target.PairCtx != nil && target.PairCtx.Err() != nil {
			readyMu.Unlock()
			cancel()
			return
		}
		ready = true
		readyMu.Unlock()
		if err := m.saveBond(sessCtx, switch2BondRecord{
			Address:        target.Address,
			AdapterAddress: strings.ToUpper(target.AdapterMAC),
			AddressType:    resolvedType,
			Name:           switch2ProName,
			ProductID:      switch2ProProductID,
		}); err != nil {
			readyMu.Lock()
			ready = false
			saveErr = err
			readyMu.Unlock()
			cancel()
			return
		}
		m.mu.Lock()
		if s := m.sessions[target.Address]; s != nil {
			s.handshaking = false
		}
		m.mu.Unlock()
		if stopPairWatch != nil {
			stopPairWatch()
		}
		log.Printf("bluetooth: switch2 %s (%s) ready as player %d", switch2ProName, target.Address, player)
		m.emit(switch2Event{Kind: switch2EventConnected, Address: target.Address, AdapterPath: target.AdapterPath, Bond: target.Bond})
	})

	if stopPairWatch != nil {
		stopPairWatch()
	}
	cancel()
	m.mu.Lock()
	delete(m.sessions, target.Address)
	m.mu.Unlock()

	readyMu.Lock()
	isReady := ready
	persistErr := saveErr
	readyMu.Unlock()
	if !isReady {
		if persistErr != nil {
			err = persistErr
		}
		m.emit(switch2Event{Kind: switch2EventAttemptFailed, Address: target.Address, AdapterPath: target.AdapterPath, Err: err})
		return
	}
	log.Printf("bluetooth: switch2 %s disconnected (%v)", target.Address, err)
	m.emit(switch2Event{Kind: switch2EventDisconnected, Address: target.Address, AdapterPath: target.AdapterPath, Err: err})
}

func (m *switch2Manager) finishConnecting(addr string) {
	m.mu.Lock()
	delete(m.connecting, addr)
	m.mu.Unlock()
}

func (m *switch2Manager) nextPlayer(base int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	used := map[int]bool{}
	for _, s := range m.sessions {
		used[s.player] = true
	}
	for p := max(base+1, 1); p <= 4; p++ {
		if !used[p] {
			return p
		}
	}
	return 1
}

func (m *switch2Manager) saveBond(sessCtx context.Context, rec switch2BondRecord) error {
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	m.mu.Lock()
	if m.closed || sessCtx.Err() != nil || m.sessions[rec.Address] == nil {
		m.mu.Unlock()
		if err := sessCtx.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	prev, hadPrev := m.bonded[rec.Address]
	if hadPrev && prev == rec {
		m.mu.Unlock()
		return nil
	}
	m.bonded[rec.Address] = rec
	list := m.bondedSliceLocked()
	m.mu.Unlock()
	if err := m.store.save(list); err != nil {
		m.mu.Lock()
		if hadPrev {
			m.bonded[rec.Address] = prev
		} else {
			delete(m.bonded, rec.Address)
		}
		m.mu.Unlock()
		log.Printf("bluetooth: save switch2 bond %s: %v", rec.Address, err)
		return err
	}
	return nil
}

func (m *switch2Manager) Forget(addr string) error {
	if m == nil {
		return nil
	}
	addr = strings.ToUpper(strings.TrimSpace(addr))
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	m.mu.Lock()
	prev, wasBonded := m.bonded[addr]
	var list []switch2BondRecord
	if wasBonded {
		delete(m.bonded, addr)
		list = m.bondedSliceLocked()
	}
	m.mu.Unlock()
	if wasBonded {
		if err := m.store.save(list); err != nil {
			m.mu.Lock()
			m.bonded[addr] = prev
			m.mu.Unlock()
			return err
		}
	}
	m.mu.Lock()
	sess := m.sessions[addr]
	connEntry := m.connecting[addr]
	delete(m.sessions, addr)
	delete(m.connecting, addr)
	delete(m.bonded, addr)
	m.mu.Unlock()
	if connEntry.cancel != nil {
		connEntry.cancel()
	}
	if sess != nil {
		sess.cancel()
	}
	return nil
}

func (m *switch2Manager) CancelConnecting() {
	if m == nil {
		return
	}
	m.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(m.connecting))
	for _, entry := range m.connecting {
		if entry.cancel != nil {
			cancels = append(cancels, entry.cancel)
		}
	}
	for _, sess := range m.sessions {
		if sess.handshaking && sess.cancel != nil {
			cancels = append(cancels, sess.cancel)
		}
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (m *switch2Manager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	cancels := make([]context.CancelFunc, 0, len(m.sessions)+len(m.connecting))
	for _, entry := range m.connecting {
		if entry.cancel != nil {
			cancels = append(cancels, entry.cancel)
		}
	}
	for _, sess := range m.sessions {
		cancels = append(cancels, sess.cancel)
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (m *switch2Manager) bondedSliceLocked() []switch2BondRecord {
	out := make([]switch2BondRecord, 0, len(m.bonded))
	for _, rec := range m.bonded {
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b switch2BondRecord) int {
		return cmp.Compare(a.Address, b.Address)
	})
	return out
}

func (m *switch2Manager) emit(ev switch2Event) {
	if m.events == nil {
		return
	}
	select {
	case m.events <- ev:
	default:
	}
}
