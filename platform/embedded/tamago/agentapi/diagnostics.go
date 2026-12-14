// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/rtc"
	"github.com/fes-system/fes/platform/embedded/tamago/wdt"
)

const maxIRQDiagnosticLines = 64

// StorageDiagnosticsSnapshot summarizes cumulative block I/O telemetry from *block.Metrics.
type StorageDiagnosticsSnapshot struct {
	Sectors        uint64 `json:"sectors"`
	ReadOps        uint64 `json:"read_ops"`
	WriteOps       uint64 `json:"write_ops"`
	FlushOps       uint64 `json:"flush_ops"`
	SectorsRead    uint64 `json:"sectors_read"`
	SectorsWritten uint64 `json:"sectors_written"`
	ReadErrors     uint64 `json:"read_errors"`
	WriteErrors    uint64 `json:"write_errors"`
	FlushErrors    uint64 `json:"flush_errors"`
}

// WatchdogDiagnosticsSnapshot summarizes keepalive state and counters from *wdt.Supervisor.
type WatchdogDiagnosticsSnapshot struct {
	Started       bool   `json:"started"`
	Running       bool   `json:"running"`
	Stopped       bool   `json:"stopped"`
	PeriodMS      int64  `json:"period_ms"`
	IntervalMS    int64  `json:"interval_ms"`
	Kicks         uint64 `json:"kicks"`
	CheckFailures uint64 `json:"check_failures"`
	KickFailures  uint64 `json:"kick_failures"`
	LastError     string `json:"last_error,omitempty"`
}

// ClockDiagnosticsSnapshot summarizes UTC wall-clock synchronization from *rtc.Clock.
type ClockDiagnosticsSnapshot struct {
	Synced        bool   `json:"synced"`
	SyncCount     uint64 `json:"sync_count"`
	LastSyncUTC   string `json:"last_sync_utc,omitempty"`
	LastSyncAgeMS int64  `json:"last_sync_age_ms,omitempty"`
	LastStepMS    int64  `json:"last_step_ms,omitempty"`
}

// SNTPDiagnosticsSnapshot summarizes periodic SNTPv4 synchronization telemetry
// from *network.SNTPSyncer.
type SNTPDiagnosticsSnapshot struct {
	Synced           bool   `json:"synced"`
	SyncCount        uint64 `json:"sync_count"`
	ErrorCount       uint64 `json:"error_count"`
	DroppedCallbacks uint64 `json:"dropped_callbacks,omitempty"`
	LastSyncUTC      string `json:"last_sync_utc,omitempty"`
	LastServer       string `json:"last_server,omitempty"`
	LastStratum      uint8  `json:"last_stratum,omitempty"`
	LastRTTMS        int64  `json:"last_rtt_ms,omitempty"`
	LastError        string `json:"last_error,omitempty"`
}

// IRQLineSnapshot summarizes one active, handled, or previously observed GICv3 INTID.
type IRQLineSnapshot struct {
	ID         uint32 `json:"id"`
	Count      uint64 `json:"count"`
	Enabled    bool   `json:"enabled"`
	Pending    bool   `json:"pending"`
	HasHandler bool   `json:"has_handler"`
	Priority   uint8  `json:"priority"`
	Edge       bool   `json:"edge"`
}

// IRQDiagnosticsSnapshot summarizes GICv3 dispatch counters and bounded per-line state.
type IRQDiagnosticsSnapshot struct {
	Lines       uint32            `json:"lines"`
	Dispatched  uint64            `json:"dispatched"`
	Handled     uint64            `json:"handled"`
	Unhandled   uint64            `json:"unhandled"`
	Spurious    uint64            `json:"spurious"`
	StormMasked uint64            `json:"storm_masked"`
	IdleWakeups uint64            `json:"idle_wakeups"`
	ActiveLines []IRQLineSnapshot `json:"active_lines,omitempty"`
}

// InputDiagnosticsProvider returns a race-free live snapshot of USB/Bluetooth input telemetry.
type InputDiagnosticsProvider interface {
	InputDiagnostics() InputDiagnosticsSnapshot
}

// InputGamepadSnapshot describes one active wired USB or Classic Bluetooth gamepad.
type InputGamepadSnapshot struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Vendor    string `json:"vendor,omitempty"`
	Product   string `json:"product,omitempty"`
	Kind      string `json:"kind"`
	Bluetooth bool   `json:"bluetooth"`
	Player    int    `json:"player"`
}

// BluetoothDeviceSnapshot describes one bonded or connected Classic Bluetooth device.
type BluetoothDeviceSnapshot struct {
	Address   string `json:"address"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Connected bool   `json:"connected"`
	Slot      uint8  `json:"slot"`
}

// BluetoothDiagnosticsSnapshot summarizes Classic Bluetooth dongle and controller state.
type BluetoothDiagnosticsSnapshot struct {
	DongleConnected bool                      `json:"dongle_connected"`
	DongleName      string                    `json:"dongle_name,omitempty"`
	PairingActive   bool                      `json:"pairing_active"`
	ConnectedCount  int                       `json:"connected_count"`
	BondedCount     int                       `json:"bonded_count"`
	BondsPending    bool                      `json:"bonds_pending"`
	BondsSaveFailed bool                      `json:"bonds_save_failed"`
	Devices         []BluetoothDeviceSnapshot `json:"devices,omitempty"`
}

// InputDiagnosticsSnapshot summarizes active input mode, poll/report counters, and attached devices.
type InputDiagnosticsSnapshot struct {
	Mode           string                        `json:"mode"`
	Polls          uint64                        `json:"polls"`
	Reports        uint64                        `json:"reports"`
	WiredKeyboards int                           `json:"wired_keyboards"`
	WiredMice      int                           `json:"wired_mice"`
	WiredGamepads  int                           `json:"wired_gamepads"`
	Gamepads       []InputGamepadSnapshot        `json:"gamepads,omitempty"`
	Bluetooth      *BluetoothDiagnosticsSnapshot `json:"bluetooth,omitempty"`
}

func consoleLogDiagnostics(r ConsoleLogReader) *ConsoleLogDiagnosticsSnapshot {
	if r == nil {
		return nil
	}
	total, buffered, capBytes, dropped := r.Stats()
	return &ConsoleLogDiagnosticsSnapshot{
		TotalBytes:    total,
		BufferedBytes: buffered,
		CapacityBytes: capBytes,
		Dropped:       dropped,
	}
}

func storageDiagnostics(m *block.Metrics) *StorageDiagnosticsSnapshot {
	if m == nil {
		return nil
	}
	st := m.Stats()
	return &StorageDiagnosticsSnapshot{
		Sectors:        m.SectorCount(),
		ReadOps:        st.ReadOps,
		WriteOps:       st.WriteOps,
		FlushOps:       st.FlushOps,
		SectorsRead:    st.SectorsRead,
		SectorsWritten: st.SectorsWritten,
		ReadErrors:     st.ReadErrors,
		WriteErrors:    st.WriteErrors,
		FlushErrors:    st.FlushErrors,
	}
}

func watchdogDiagnostics(sup *wdt.Supervisor) *WatchdogDiagnosticsSnapshot {
	if sup == nil {
		return nil
	}
	st := sup.Stats()
	var lastErr string
	if st.LastErr != nil {
		lastErr = st.LastErr.Error()
	}
	return &WatchdogDiagnosticsSnapshot{
		Started:       st.Started,
		Running:       st.Running,
		Stopped:       st.Stopped,
		PeriodMS:      st.Period.Milliseconds(),
		IntervalMS:    st.Interval.Milliseconds(),
		Kicks:         st.Kicks,
		CheckFailures: st.CheckFailures,
		KickFailures:  st.KickFailures,
		LastError:     lastErr,
	}
}

func clockDiagnostics(clk *rtc.Clock) *ClockDiagnosticsSnapshot {
	if clk == nil {
		return nil
	}
	st := clk.Status()
	snap := &ClockDiagnosticsSnapshot{
		Synced:    st.Synced,
		SyncCount: st.SyncCount,
	}
	if st.Synced {
		snap.LastSyncUTC = st.LastSyncWall.UTC().Format(time.RFC3339Nano)
		snap.LastSyncAgeMS = st.LastSyncAge.Milliseconds()
		snap.LastStepMS = st.LastStep.Milliseconds()
	}
	return snap
}

func sntpDiagnostics(syncer *network.SNTPSyncer) *SNTPDiagnosticsSnapshot {
	if syncer == nil {
		return nil
	}
	st := syncer.Status()
	snap := &SNTPDiagnosticsSnapshot{
		Synced:           st.Synced,
		SyncCount:        st.SyncCount,
		ErrorCount:       st.ErrorCount,
		DroppedCallbacks: st.DroppedCallbacks,
	}
	if !st.LastSync.IsZero() {
		snap.LastSyncUTC = st.LastSync.UTC().Format(time.RFC3339Nano)
		snap.LastServer = st.LastResult.Server
		snap.LastStratum = st.LastResult.Stratum
		snap.LastRTTMS = st.LastResult.RTT.Milliseconds()
	}
	if st.LastErr != nil {
		snap.LastError = st.LastErr.Error()
	}
	return snap
}

func irqDiagnostics(g *gic.Controller) *IRQDiagnosticsSnapshot {
	if g == nil {
		return nil
	}
	lines := g.Lines()
	st := g.Stats()
	snap := &IRQDiagnosticsSnapshot{
		Lines:       lines,
		Dispatched:  st.Dispatched,
		Handled:     st.Handled,
		Unhandled:   st.Unhandled,
		Spurious:    st.Spurious,
		StormMasked: st.StormMasked,
		IdleWakeups: st.IdleWakeups,
	}
	if lines == 0 {
		return snap
	}
	for id := uint32(0); id < lines; id++ {
		hasHandler := g.HasHandler(id)
		enabled := g.Enabled(id)
		count := g.Count(id)
		if !hasHandler && !enabled && count == 0 {
			continue
		}
		snap.ActiveLines = append(snap.ActiveLines, IRQLineSnapshot{
			ID:         id,
			Count:      count,
			Enabled:    enabled,
			Pending:    g.Pending(id),
			HasHandler: hasHandler,
			Priority:   g.Priority(id),
			Edge:       g.Edge(id),
		})
		if len(snap.ActiveLines) >= maxIRQDiagnosticLines {
			break
		}
	}
	return snap
}

func inputDiagnostics(p InputDiagnosticsProvider) *InputDiagnosticsSnapshot {
	if p == nil {
		return nil
	}
	snap := p.InputDiagnostics()
	return &snap
}
