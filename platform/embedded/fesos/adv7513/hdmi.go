// SPDX-License-Identifier: GPL-3.0-or-later

package adv7513

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/edid"
)

const (
	defaultI2CInputClockHz  uint64 = 100_000_000
	minI2CInputClockHz      uint64 = 2_000_000
	maxI2CInputClockHz      uint64 = 400_000_000
	maxAgilex5I2CBus        int    = 4
	defaultHotplugInterval         = 500 * time.Millisecond
	defaultEDIDProbeTimeout        = 150 * time.Millisecond
)

// HDMISpec configures opt-in ADV7513 HDMI TX initialization on an I2C controller.
type HDMISpec struct {
	Bus            int
	ClockHz        uint64
	MainAddr       uint8
	EnableAudio48k bool
}

// ValidateHDMISpec checks spec bounds and applies ADV7513 / Agilex 5 defaults.
func ValidateHDMISpec(spec HDMISpec) (HDMISpec, error) {
	if spec.Bus < 0 || spec.Bus > maxAgilex5I2CBus {
		return HDMISpec{}, fmt.Errorf("%w: I2C bus %d out of range [0,%d]", ErrInvalidConfig, spec.Bus, maxAgilex5I2CBus)
	}
	if spec.ClockHz == 0 {
		spec.ClockHz = defaultI2CInputClockHz
	} else if spec.ClockHz < minI2CInputClockHz || spec.ClockHz > maxI2CInputClockHz {
		return HDMISpec{}, fmt.Errorf("%w: I2C clock %d Hz outside [%d,%d] Hz", ErrInvalidConfig, spec.ClockHz, minI2CInputClockHz, maxI2CInputClockHz)
	}
	if spec.MainAddr == 0 {
		spec.MainAddr = MainMapAddr7Bit
	} else if spec.MainAddr != MainMapAddr7Bit && spec.MainAddr != MainMapAddr7BitPDHigh {
		return HDMISpec{}, fmt.Errorf("%w: invalid ADV7513 7-bit address 0x%02x", ErrInvalidConfig, spec.MainAddr)
	}
	return spec, nil
}

// ParseHDMISpec parses optional build-time linker flags specifying an opt-in
// Agilex 5 I2C bus, input clock frequency, ADV7513 7-bit address, and 48 kHz
// audio packet flag. Returns enabled=false when all four strings are empty.
func ParseHDMISpec(busStr, clockHzStr, addrStr, audioStr string) (HDMISpec, bool, error) {
	if busStr == "" && clockHzStr == "" && addrStr == "" && audioStr == "" {
		return HDMISpec{}, false, nil
	}
	if busStr == "" {
		return HDMISpec{}, false, fmt.Errorf("%w: HDMI I2C bus index required when HDMI flags are set", ErrInvalidConfig)
	}
	bus, err := strconv.Atoi(busStr)
	if err != nil {
		return HDMISpec{}, false, fmt.Errorf("%w: invalid HDMI I2C bus %q: %v", ErrInvalidConfig, busStr, err)
	}
	spec := HDMISpec{Bus: bus}
	if clockHzStr != "" {
		clk, err := strconv.ParseUint(clockHzStr, 10, 64)
		if err != nil {
			return HDMISpec{}, false, fmt.Errorf("%w: invalid HDMI I2C clock %q: %v", ErrInvalidConfig, clockHzStr, err)
		}
		spec.ClockHz = clk
	}
	if addrStr != "" {
		addr, err := strconv.ParseUint(addrStr, 0, 8)
		if err != nil || addr == 0 {
			return HDMISpec{}, false, fmt.Errorf("%w: invalid ADV7513 address %q", ErrInvalidConfig, addrStr)
		}
		spec.MainAddr = uint8(addr)
	}
	switch audioStr {
	case "", "0":
	case "1":
		spec.EnableAudio48k = true
	default:
		return HDMISpec{}, false, fmt.Errorf("%w: invalid HDMI audio flag %q", ErrInvalidConfig, audioStr)
	}
	valid, err := ValidateHDMISpec(spec)
	if err != nil {
		return HDMISpec{}, false, err
	}
	return valid, true, nil
}

// BringUpConfig controls ADV7513 720p60 transmitter bring-up and EDID probing.
type BringUpConfig struct {
	EnableAudio48k bool
	SkipEDID       bool
	EDIDTimeout    time.Duration // <= 0 defaults to 150ms, capped at half the remaining ctx deadline
}

// DisplaySummary captures the latest ADV7513 HDMI TX state and optional parsed monitor EDID.
type DisplaySummary struct {
	Connected        bool       `json:"connected"`
	ChipRevision     uint8      `json:"chip_revision"`
	Status           LinkStatus `json:"status"`
	Mode             string     `json:"mode"`
	VIC              uint8      `json:"vic"`
	AudioEnabled     bool       `json:"audio_enabled"`
	EDIDValid        bool       `json:"edid_valid"`
	EDIDError        string     `json:"edid_error,omitempty"`
	MonitorName      string     `json:"monitor_name,omitempty"`
	Manufacturer     string     `json:"manufacturer,omitempty"`
	IsHDMI           bool       `json:"is_hdmi"`
	PreferredMode    string     `json:"preferred_mode,omitempty"`
	Supports720p60   bool       `json:"supports_720p60"`
	SupportsAudio48k bool       `json:"supports_audio_48k"`
}

func edidProbeContext(ctx context.Context, requested time.Duration) (context.Context, context.CancelFunc) {
	timeout := requested
	if timeout <= 0 {
		timeout = defaultEDIDProbeTimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.WithDeadline(ctx, deadline)
		}
		capBudget := remaining / 2
		if capBudget < time.Millisecond && remaining > time.Millisecond {
			capBudget = time.Millisecond
		}
		if timeout > capBudget {
			timeout = capBudget
		}
	}
	return context.WithTimeout(ctx, timeout)
}

// BringUpMenu720p60 verifies chip revision 0x13, initializes 720p60 RGB444 output,
// probes monitor EDID (non-fatal if absent/NACK under a bounded sub-context),
// programs 48 kHz LPCM audio packets when requested and supported, and samples
// live link status.
func (d *Device) BringUpMenu720p60(ctx context.Context, cfg BringUpConfig) (DisplaySummary, error) {
	if ctx == nil {
		return DisplaySummary{}, fmt.Errorf("%w: context required", ErrInvalidConfig)
	}
	if cfg.EDIDTimeout < 0 {
		return DisplaySummary{}, fmt.Errorf("%w: negative EDID timeout %v", ErrInvalidConfig, cfg.EDIDTimeout)
	}
	rev, err := d.ChipRevision(ctx)
	if err != nil {
		return DisplaySummary{}, err
	}
	if rev != ExpectedChipRevision {
		return DisplaySummary{}, fmt.Errorf("adv7513: unexpected chip revision 0x%02x (want 0x%02x)", rev, ExpectedChipRevision)
	}
	if err := d.InitMenu720p60(ctx); err != nil {
		return DisplaySummary{}, err
	}

	summary := DisplaySummary{
		ChipRevision: rev,
		Mode:         "720p60",
		VIC:          Vic720p60,
	}

	var parsedEDID *edid.EDID
	if !cfg.SkipEDID {
		if err := ctx.Err(); err != nil {
			return DisplaySummary{}, err
		}
		edidCtx, edidCancel := edidProbeContext(ctx, cfg.EDIDTimeout)
		display, _, edidErr := d.ReadEDID(edidCtx)
		edidCancel()
		if edidErr != nil {
			if err := ctx.Err(); err != nil {
				return DisplaySummary{}, err
			}
			summary.EDIDError = edidErr.Error()
		} else {
			parsedEDID = display
			summary.EDIDValid = true
			summary.MonitorName = display.MonitorName
			summary.Manufacturer = display.Manufacturer
			summary.IsHDMI = display.IsHDMI
			summary.Supports720p60 = display.Supports720p(60)
			summary.SupportsAudio48k = display.SupportsAudio48kLPCM()
			if dt, ok := display.PreferredTiming(); ok {
				if hz := (dt.RefreshMHz() + 500) / 1000; hz > 0 {
					summary.PreferredMode = fmt.Sprintf("%dx%d@%dHz", dt.HActive, dt.VActive, hz)
				}
			}
		}
	}

	enablePackets := cfg.EnableAudio48k && (parsedEDID == nil || (parsedEDID.IsHDMI && parsedEDID.SupportsAudio48kLPCM()))
	if err := d.ConfigureAudio48k(ctx, enablePackets); err != nil {
		return DisplaySummary{}, err
	}
	summary.AudioEnabled = enablePackets

	st, err := d.Status(ctx)
	if err != nil {
		return DisplaySummary{}, err
	}
	summary.Status = st
	summary.Connected = st.HPD && st.MonitorSense
	return summary, nil
}

// Quiesce sets POWER_DOWN (bit 6) in RegPower (0x41) via read-modify-write,
// preserving existing register bits while cleanly shutting down TMDS output.
func (d *Device) Quiesce(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: context required", ErrInvalidConfig)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	power, err := d.bus.ReadRegByte(ctx, d.mainAddr, RegPower)
	if err != nil {
		return err
	}
	return d.bus.WriteRegByte(ctx, d.mainAddr, RegPower, power|PowerDown)
}

// HDMIController serializes ADV7513 bring-up, hotplug polling, quiesce, and cached
// diagnostics snapshots for board runtime owners.
type HDMIController struct {
	dev *Device
	cfg BringUpConfig

	mu            sync.Mutex
	summary       DisplaySummary
	pendingReinit bool
}

// NewHDMIController wraps dev for thread-safe bring-up and hotplug supervision.
func NewHDMIController(dev *Device, cfg BringUpConfig) (*HDMIController, error) {
	if dev == nil {
		return nil, fmt.Errorf("%w: nil ADV7513 device", ErrInvalidConfig)
	}
	if cfg.EDIDTimeout < 0 {
		return nil, fmt.Errorf("%w: negative EDID timeout %v", ErrInvalidConfig, cfg.EDIDTimeout)
	}
	return &HDMIController{dev: dev, cfg: cfg}, nil
}

// BringUp runs initial 720p60 configuration + EDID discovery and caches the result.
func (c *HDMIController) BringUp(ctx context.Context) (DisplaySummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	summary, err := c.dev.BringUpMenu720p60(ctx, c.cfg)
	if err != nil {
		return DisplaySummary{}, err
	}
	c.summary = summary
	c.pendingReinit = false
	return summary, nil
}

// Summary returns the latest cached DisplaySummary snapshot.
func (c *HDMIController) Summary() DisplaySummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.summary
}

// PollHotplug samples live ADV7513 link status and re-runs BringUpMenu720p60 on
// an HPD or MonitorSense rising edge, a preserved failed reinit, or when the
// PLL loses lock while MonitorSense is present.
func (c *HDMIController) PollHotplug(ctx context.Context) (DisplaySummary, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := c.dev.Status(ctx)
	if err != nil {
		return c.summary, false, err
	}
	hpdRise := !c.summary.Status.HPD && st.HPD
	senseRise := !c.summary.Status.MonitorSense && st.MonitorSense
	if (!st.HPD && !st.MonitorSense) || (c.summary.Status.MonitorSense && !st.MonitorSense) {
		c.pendingReinit = false
	}
	if hpdRise || senseRise {
		c.pendingReinit = true
	}
	// InitMenu720p60 writes Power2HpdAlwaysHigh, so HPD may already read true
	// before a sink connects; gate PLL-loss retry strictly on MonitorSense.
	needReinit := c.pendingReinit || (st.MonitorSense && !st.PLLLocked)
	if needReinit {
		summary, err := c.dev.BringUpMenu720p60(ctx, c.cfg)
		if err != nil {
			c.summary.Status = st
			c.summary.Connected = st.HPD && st.MonitorSense
			return c.summary, false, err
		}
		c.summary = summary
		c.pendingReinit = false
		return summary, true, nil
	}
	c.summary.Status = st
	c.summary.Connected = st.HPD && st.MonitorSense
	return c.summary, false, nil
}

// StartPolling launches a bounded background goroutine polling PollHotplug every
// interval (defaulting to 500ms if <= 0) until stop is called or ctx is canceled.
// When a hotplug re-initialization or poll error occurs, onChange is invoked if non-nil.
func (c *HDMIController) StartPolling(ctx context.Context, interval time.Duration, onChange func(DisplaySummary, error)) (stop func()) {
	if c == nil || ctx == nil || ctx.Err() != nil {
		return func() {}
	}
	if interval <= 0 {
		interval = defaultHotplugInterval
	}
	attemptTimeout := interval
	if attemptTimeout < defaultHotplugInterval {
		attemptTimeout = defaultHotplugInterval
	}
	pollCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
				attemptCtx, attemptCancel := context.WithTimeout(pollCtx, attemptTimeout)
				summary, reinit, err := c.PollHotplug(attemptCtx)
				attemptCancel()
				if pollCtx.Err() != nil {
					return
				}
				if (reinit || err != nil) && onChange != nil {
					onChange(summary, err)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

// Quiesce powers down TMDS outputs and clears live connected/powered flags in the snapshot.
func (c *HDMIController) Quiesce(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.dev.Quiesce(ctx); err != nil {
		return err
	}
	c.pendingReinit = false
	c.summary.Connected = false
	c.summary.Status.PoweredUp = false
	return nil
}
