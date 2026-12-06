package btagent

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseSwitch2Adv(t *testing.T) {
	t.Run("pairing mode", func(t *testing.T) {
		payload := []byte{0x01, 0x00, 0x03, 0x7e, 0x05, 0x69, 0x20, 0x00, 0x01, 0x00, 0, 0, 0, 0, 0, 0}
		adv, ok := parseSwitch2Adv(map[uint16][]byte{switch2CompanyID: payload})
		if !ok {
			t.Fatal("expected Switch 2 Pro adv match")
		}
		if adv.VendorID != nintendoVendorID || adv.ProductID != switch2ProProductID || !adv.PairingMode || adv.Wake || adv.ReconnectMAC != "" {
			t.Fatalf("unexpected pairing adv: %+v", adv)
		}
	})

	t.Run("wake reconnect advertisement", func(t *testing.T) {
		payload := []byte{0x01, 0x00, 0x03, 0x7e, 0x05, 0x69, 0x20, 0x00, 0x01, 0x81, 0x5f, 0x11, 0x85, 0xeb, 0xf1, 0x48}
		adv, ok := parseSwitch2Adv(map[uint16][]byte{switch2CompanyID: payload})
		if !ok {
			t.Fatal("expected Switch 2 Pro reconnect adv match")
		}
		if adv.PairingMode || !adv.Wake || adv.ReconnectMAC != "48:F1:EB:85:11:5F" {
			t.Fatalf("unexpected reconnect adv: %+v", adv)
		}
	})

	t.Run("rejects wrong ids", func(t *testing.T) {
		if _, ok := parseSwitch2Adv(map[uint16][]byte{0x004c: {1, 2, 3, 4, 5, 6, 7}}); ok {
			t.Fatal("accepted non-Nintendo company ID")
		}
		if _, ok := parseSwitch2Adv(map[uint16][]byte{switch2CompanyID: {0x01, 0x00, 0x03, 0x7e, 0x05, 0x66, 0x20}}); ok {
			t.Fatal("accepted non-Pro2 product ID")
		}
	})
}

func TestSwitch2InputReportAndStickCalibration(t *testing.T) {
	report := make([]byte, 16)
	binary.LittleEndian.PutUint32(report[0:4], 0x12345678)
	binary.LittleEndian.PutUint32(report[4:8], sw2BtnA|sw2BtnHome|sw2BtnUp|sw2BtnZL)
	// Pack L stick: x=2048 (0x800), y=3648 (0xe40 -> pushed up, inverted to negative in evdev)
	packStick12(report[10:13], 2048, 3648)
	// Pack R stick: x=448 (0x1c0 -> full left), y=2048 (0x800)
	packStick12(report[13:16], 448, 2048)

	got, ok := parseSwitch2InputReport(report)
	if !ok {
		t.Fatal("failed to parse valid input report")
	}
	if got.Timestamp != 0x12345678 || got.Buttons != (sw2BtnA|sw2BtnHome|sw2BtnUp|sw2BtnZL) {
		t.Fatalf("parsed report = %+v", got)
	}
	if got.LeftX != 2048 || got.LeftY != 3648 || got.RightX != 448 || got.RightY != 2048 {
		t.Fatalf("sticks L=(%d,%d) R=(%d,%d)", got.LeftX, got.LeftY, got.RightX, got.RightY)
	}

	cal := defaultSwitch2StickCalib()
	lx, ly := cal.apply(got.LeftX, got.LeftY)
	if lx != 0 || ly != -32767 {
		t.Fatalf("calibrated left = (%d,%d), want (0,-32767)", lx, ly)
	}
	rx, ry := cal.apply(got.RightX, got.RightY)
	if rx != -32767 || ry != 0 {
		t.Fatalf("calibrated right = (%d,%d), want (-32767,0)", rx, ry)
	}
}

func packStick12(dst []byte, x, y uint16) {
	v := uint32(x&0x0fff) | (uint32(y&0x0fff) << 12)
	dst[0] = byte(v)
	dst[1] = byte(v >> 8)
	dst[2] = byte(v >> 16)
}

func TestSwitch2StorePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bt", "fes-switch2.json")
	store := newSwitch2Store(path)
	initial, err := store.load()
	if err != nil || len(initial) != 0 {
		t.Fatalf("empty load = (%v, %v)", initial, err)
	}
	want := switch2BondRecord{
		Address:        "AA:BB:CC:DD:EE:01",
		AdapterAddress: "00:1A:7D:DA:71:13",
		AddressType:    "public",
		Name:           switch2ProName,
		ProductID:      switch2ProProductID,
	}
	if err := store.save([]switch2BondRecord{want}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := loaded[want.Address]; !ok || got != want {
		t.Fatalf("loaded = (%+v, %v), want %+v", got, ok, want)
	}
}

type mockSwitch2Conn struct {
	inCh    chan []byte
	closeDo sync.Once
	closed  chan struct{}

	stallPair bool
	pairSeen  chan struct{}

	mu       sync.Mutex
	commands [][]byte
	bonded   [][2]byte // (cmd, subcmd) for 0x15 pair commands
	ledVal   byte
	features byte
	inputOn  bool
}

func newMockSwitch2Conn() *mockSwitch2Conn {
	return &mockSwitch2Conn{
		inCh:     make(chan []byte, 32),
		closed:   make(chan struct{}),
		pairSeen: make(chan struct{}, 4),
	}
}

func (c *mockSwitch2Conn) ReadPacket(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, io.EOF
	case pkt := <-c.inCh:
		return pkt, nil
	}
}

func (c *mockSwitch2Conn) Close() error {
	c.closeDo.Do(func() { close(c.closed) })
	return nil
}

func (c *mockSwitch2Conn) sendNotify(handle uint16, value []byte) {
	pdu := make([]byte, 3+len(value))
	pdu[0] = attHandleValueNtf
	binary.LittleEndian.PutUint16(pdu[1:3], handle)
	copy(pdu[3:], value)
	c.inCh <- pdu
}

func (c *mockSwitch2Conn) WritePacket(pdu []byte) error {
	if len(pdu) == 0 {
		return nil
	}
	switch pdu[0] {
	case attExchangeMTUReq:
		c.inCh <- []byte{attExchangeMTURsp, byte(sw2ClientMTU), 0}
	case attReadByGroupReq:
		start := binary.LittleEndian.Uint16(pdu[1:3])
		if start == 1 {
			c.inCh <- []byte{attReadByGroupRsp, 6, 0x08, 0x00, 0x2a, 0x00, 0xd0, 0x7f}
		} else {
			c.inCh <- []byte{attErrorRsp, attReadByGroupReq, pdu[1], pdu[2], attErrAttrNotFound}
		}
	case attReadByTypeReq:
		start := binary.LittleEndian.Uint16(pdu[1:3])
		if start <= 0x000a {
			// Single characteristic entry (length 21: 2 decl + 1 props + 2 val + 16 UUID)
			c.inCh <- buildReadByType128(0x0009, 0x12, 0x000a, switch2InputReportUUID)
		} else if start <= 0x0014 {
			c.inCh <- buildReadByType128(0x0013, 0x04, 0x0014, switch2CmdWriteUUID)
		} else if start <= 0x001a {
			c.inCh <- buildReadByType128(0x0019, 0x10, 0x001a, switch2CmdRespUUID)
		} else {
			c.inCh <- []byte{attErrorRsp, attReadByTypeReq, pdu[1], pdu[2], attErrAttrNotFound}
		}
	case attFindInfoReq:
		start := binary.LittleEndian.Uint16(pdu[1:3])
		switch start {
		case 0x000b:
			c.inCh <- []byte{attFindInfoRsp, 0x01, 0x0b, 0x00, 0x02, 0x29}
		case 0x001b:
			c.inCh <- []byte{attFindInfoRsp, 0x01, 0x1b, 0x00, 0x02, 0x29}
		default:
			c.inCh <- []byte{attErrorRsp, attFindInfoReq, pdu[1], pdu[2], attErrAttrNotFound}
		}
	case attWriteReq:
		handle := binary.LittleEndian.Uint16(pdu[1:3])
		if handle == switch2DefaultInputCCCD && len(pdu) >= 5 && pdu[3] == 0x01 {
			c.mu.Lock()
			c.inputOn = true
			c.mu.Unlock()
		}
		c.inCh <- []byte{attWriteRsp}
	case attWriteCmd:
		handle := binary.LittleEndian.Uint16(pdu[1:3])
		if handle != switch2DefaultCmdWriteHandle || len(pdu) < 11 {
			return nil
		}
		cmd := pdu[3:]
		c.mu.Lock()
		c.commands = append(c.commands, append([]byte(nil), cmd...))
		switch cmd[0] {
		case switch2CmdPair:
			c.bonded = append(c.bonded, [2]byte{cmd[0], cmd[3]})
			select {
			case c.pairSeen <- struct{}{}:
			default:
			}
			if c.stallPair {
				c.mu.Unlock()
				return nil
			}
		case switch2CmdLEDs:
			if len(cmd) > 8 {
				c.ledVal = cmd[8]
			}
		case switch2CmdFeature:
			if cmd[3] == switch2SubFeatureEnable && len(cmd) > 8 {
				c.features = cmd[8]
			}
		}
		c.mu.Unlock()
		resp := make([]byte, 8)
		resp[0] = cmd[0]
		resp[1] = 0x01
		if cmd[0] == switch2CmdMemory && len(cmd) >= 16 {
			length := cmd[8]
			addr := binary.LittleEndian.Uint32(cmd[12:16])
			hdr := make([]byte, 8+int(length))
			hdr[0] = length
			binary.LittleEndian.PutUint32(hdr[4:8], addr)
			if length == 0x0b {
				packStick12(hdr[8:11], 2048, 2048)
				packStick12(hdr[11:14], 1600, 1600)
				packStick12(hdr[14:17], 1600, 1600)
			}
			resp = append(resp, hdr...)
		}
		c.sendNotify(switch2DefaultCmdRespHandle, resp)
	}
	return nil
}

func buildReadByType128(decl uint16, props byte, val uint16, uuidStr string) []byte {
	out := make([]byte, 2+21)
	out[0] = attReadByTypeRsp
	out[1] = 21
	binary.LittleEndian.PutUint16(out[2:4], decl)
	out[4] = props
	binary.LittleEndian.PutUint16(out[5:7], val)
	rawUUID := encodeTestUUID128LE(uuidStr)
	copy(out[7:23], rawUUID)
	return out
}

func encodeTestUUID128LE(s string) []byte {
	clean := strings.ReplaceAll(s, "-", "")
	var b [16]byte
	for i := range 16 {
		v, _ := parseHexByte(clean[i*2 : i*2+2])
		b[15-i] = v
	}
	return b[:]
}

type mockSwitch2Gamepad struct {
	mu        sync.Mutex
	updates   []switch2InputReport
	axes      [][4]int32
	released  bool
	closed    bool
	updateErr error
	updatedC  chan struct{}
}

func newMockSwitch2Gamepad() *mockSwitch2Gamepad {
	return &mockSwitch2Gamepad{updatedC: make(chan struct{}, 8)}
}

func (g *mockSwitch2Gamepad) Update(rep switch2InputReport, lx, ly, rx, ry int32) error {
	g.mu.Lock()
	err := g.updateErr
	if err == nil {
		g.updates = append(g.updates, rep)
		g.axes = append(g.axes, [4]int32{lx, ly, rx, ry})
	}
	g.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case g.updatedC <- struct{}{}:
	default:
	}
	return nil
}

func (g *mockSwitch2Gamepad) ReleaseAll() error {
	g.mu.Lock()
	g.released = true
	g.mu.Unlock()
	return nil
}

func (g *mockSwitch2Gamepad) Close() error {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	return nil
}

func TestSwitch2ATTHandshakeBondAndStreaming(t *testing.T) {
	conn := newMockSwitch2Conn()
	pad := newMockSwitch2Gamepad()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- runSwitch2Session(ctx, conn, pad, switch2SessionOptions{
			Address:    "AA:BB:CC:DD:EE:01",
			AdapterMAC: "00:1A:7D:DA:71:13",
			Player:     2,
			Bond:       true,
		}, func() {
			close(ready)
		})
	}()

	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("session ended before ready: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Switch 2 handshake")
	}

	conn.mu.Lock()
	led := conn.ledVal
	feat := conn.features
	inputOn := conn.inputOn
	bonded := append([][2]byte(nil), conn.bonded...)
	conn.mu.Unlock()

	if led != 0x03 || feat != 0x03 || !inputOn {
		t.Fatalf("state after init: led=0x%02x feat=0x%02x inputOn=%v", led, feat, inputOn)
	}
	wantSteps := [][2]byte{
		{switch2CmdPair, switch2SubPairSetMAC},
		{switch2CmdPair, switch2SubPairLTK1},
		{switch2CmdPair, switch2SubPairLTK2},
		{switch2CmdPair, switch2SubPairFinish},
	}
	if len(bonded) != len(wantSteps) {
		t.Fatalf("bond steps = %v, want %v", bonded, wantSteps)
	}
	for i := range wantSteps {
		if bonded[i] != wantSteps[i] {
			t.Fatalf("bond step %d = %v, want %v", i, bonded[i], wantSteps[i])
		}
	}

	// Stream one live input notification and verify evdev-scaled output.
	rep := make([]byte, 16)
	binary.LittleEndian.PutUint32(rep[4:8], sw2BtnB|sw2BtnPlus)
	packStick12(rep[10:13], 2048, 3648)
	packStick12(rep[13:16], 2048, 2048)
	conn.sendNotify(switch2DefaultInputHandle, rep)

	select {
	case <-pad.updatedC:
	case <-time.After(2 * time.Second):
		t.Fatal("did not receive input update")
	}

	cancel()
	<-done

	pad.mu.Lock()
	defer pad.mu.Unlock()
	if !pad.released || !pad.closed {
		t.Fatalf("expected ReleaseAll and Close on exit: released=%v closed=%v", pad.released, pad.closed)
	}
	if len(pad.updates) != 1 || pad.updates[0].Buttons != (sw2BtnB|sw2BtnPlus) || pad.axes[0][1] != -32767 {
		t.Fatalf("gamepad updates = %+v axes = %+v", pad.updates, pad.axes)
	}
}

func TestSwitch2SessionEndsOnUInputWriteError(t *testing.T) {
	conn := newMockSwitch2Conn()
	pad := newMockSwitch2Gamepad()
	wantErr := errors.New("uinput ENODEV")
	pad.updateErr = wantErr

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- runSwitch2Session(ctx, conn, pad, switch2SessionOptions{
			Address:    "AA:BB:CC:DD:EE:01",
			AdapterMAC: "00:1A:7D:DA:71:13",
			Player:     1,
			Bond:       false,
		}, func() {
			close(ready)
		})
	}()

	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("session ended before ready: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Switch 2 ready")
	}

	rep := make([]byte, 16)
	binary.LittleEndian.PutUint32(rep[4:8], sw2BtnA)
	packStick12(rep[10:13], 2048, 2048)
	packStick12(rep[13:16], 2048, 2048)
	conn.sendNotify(switch2DefaultInputHandle, rep)

	select {
	case err := <-done:
		if !errors.Is(err, wantErr) {
			t.Fatalf("session exit err = %v, want errors.Is(_, %v)", err, wantErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Switch 2 session to terminate on uinput error")
	}

	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Fatal("expected ATT connection closed on uinput write error")
	}
	pad.mu.Lock()
	defer pad.mu.Unlock()
	if !pad.released || !pad.closed {
		t.Fatalf("expected ReleaseAll and Close on uinput error exit: released=%v closed=%v", pad.released, pad.closed)
	}
}

func TestAgentSwitch2PairingPauseStatusAndForget(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "bt", "fes-switch2.json")
	t.Setenv("FES_BLUETOOTH_SWITCH2_STATE", storePath)

	const sw2Path = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01"
	const sw2Addr = "AA:BB:CC:DD:EE:01"
	sw2Payload := []byte{0x01, 0x00, 0x03, 0x7e, 0x05, 0x69, 0x20, 0x00, 0x01, 0x00, 0, 0, 0, 0, 0, 0}

	var mu sync.Mutex
	var pairCalls int
	var startDisc int
	var stopDisc int
	var removeCalls int
	dialCalls := 0
	mockConn := newMockSwitch2Conn()
	mockPad := newMockSwitch2Gamepad()

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	doneBus := make(chan error, 1)

	ctrlEvents := make(chan switch2Event, 8)
	a := &agent{
		bus:                      nil,
		attempts:                 newAttempts(),
		devices:                  map[string]devInfo{},
		adapters:                 map[string]adapterInfo{},
		configuredAdapters:       map[string]struct{}{},
		pendingPairingCancel:     map[string]struct{}{},
		logged:                   map[string]time.Time{},
		staleBondRemoved:         map[string]struct{}{},
		staleBondRemovalAttempts: map[string]int{},
		reconnectDone:            make(chan reconnectResult, maxReconnects),
		pairDone:                 make(chan pairResult, maxPairs),
		activePairAdapters:       map[string]struct{}{},
		deviceGeneration:         map[string]uint64{},
		forgotten:                map[string]struct{}{},
		controlCh:                make(chan controlRequest, 8),
		switch2Events:            ctrlEvents,
		switch2PausedDiscovery:   map[string]bool{},
		switch2: &switch2Manager{
			store:      newSwitch2Store(storePath),
			events:     ctrlEvents,
			bonded:     map[string]switch2BondRecord{},
			sessions:   map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{},
			dial: func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
				mu.Lock()
				dialCalls++
				mu.Unlock()
				return mockConn, "public", nil
			},
			newGamepad: func(path string) (switch2Gamepad, error) {
				return mockPad, nil
			},
		},
	}

	// Minimal BlueZ fixture answering Hello, AddMatch, GetNameOwner, RegisterAgent,
	// RequestDefaultAgent, GetManagedObjects, Set, StartDiscovery, StopDiscovery.
	discAdded := make(chan struct{}, 1)
	go func() {
		doneBus <- serveSwitch2BlueZFixture(server, sw2Path, sw2Payload, discAdded, &mu, &pairCalls, &startDisc, &stopDisc, &removeCalls)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	b, err := handshake(client)
	if err != nil {
		t.Fatal(err)
	}
	a.bus = b
	b.onCall = a.handleCall
	go b.readLoop()

	cs := &ControlServer{agent: a}
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- a.run(ctx)
	}()
	defer func() {
		cancel()
		select {
		case <-agentDone:
		case <-time.After(2 * time.Second):
		}
	}()

	// Wait until adapter is discovered by GetManagedObjects.
	waitCond(t, "adapter ready", func() bool {
		return cs.currentAgent().snapshot().AdapterConnected
	})

	// Idle discovery must ignore Switch 2 outside the pairing window.
	discAdded <- struct{}{}
	time.Sleep(120 * time.Millisecond)
	mu.Lock()
	dialsBefore := dialCalls
	mu.Unlock()
	if dialsBefore != 0 {
		t.Fatalf("Switch 2 dialed while pairing window closed (dials=%d)", dialsBefore)
	}

	// Start pairing window -> Switch 2 connects without calling BlueZ Device1.Pair.
	reqStart := httptest.NewRequest(http.MethodPost, "/pairing/start", strings.NewReader(`{"duration_ms":30000}`))
	recStart := httptest.NewRecorder()
	cs.handleStartPairing(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("POST /pairing/start = %d %s", recStart.Code, recStart.Body.String())
	}

	waitCond(t, "switch2 connected in status", func() bool {
		st := a.snapshot()
		return st.ConnectedCount == 1 && len(st.Devices) == 1 && st.Devices[0].Address == sw2Addr && st.Devices[0].Connected
	})

	mu.Lock()
	gotPair := pairCalls
	gotStop := stopDisc
	gotStart := startDisc
	mu.Unlock()
	if gotPair != 0 {
		t.Fatalf("BlueZ Pair called %d times for Switch 2; want 0", gotPair)
	}
	if gotStop == 0 || gotStart == 0 {
		t.Fatalf("expected discovery start (%d) and pause (%d) around Switch 2 connect", gotStart, gotStop)
	}

	// Bond must be persisted to disk so wake-reconnect works on reboot.
	reloaded, err := newSwitch2Store(storePath).load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded[sw2Addr]; !ok {
		t.Fatalf("expected bonded Switch 2 address %s in store, got %v", sw2Addr, reloaded)
	}

	// Closing the pairing window after bond completion keeps the live session connected.
	reqStop := httptest.NewRequest(http.MethodPost, "/pairing/stop", nil)
	recStop := httptest.NewRecorder()
	cs.handleStopPairing(recStop, reqStop)
	if recStop.Code != http.StatusOK {
		t.Fatalf("POST /pairing/stop = %d %s", recStop.Code, recStop.Body.String())
	}
	if st := a.snapshot(); st.PairingActive || st.ConnectedCount != 1 {
		t.Fatalf("expected Switch 2 to stay connected after /pairing/stop, got %+v", st)
	}

	// Forget removes Switch 2 bond, closes session, and clears status.
	reqForget := httptest.NewRequest(http.MethodPost, "/devices/forget", strings.NewReader(`{"address":"`+sw2Addr+`"}`))
	recForget := httptest.NewRecorder()
	cs.handleForgetDevice(recForget, reqForget)
	if recForget.Code != http.StatusOK {
		t.Fatalf("POST /devices/forget = %d %s", recForget.Code, recForget.Body.String())
	}
	waitCond(t, "switch2 forgotten", func() bool {
		st := a.snapshot()
		return st.ConnectedCount == 0 && len(st.Devices) == 0
	})
	reloadedAfterForget, err := newSwitch2Store(storePath).load()
	if err != nil || len(reloadedAfterForget) != 0 {
		t.Fatalf("expected empty switch2 store after forget, got (%v, %v)", reloadedAfterForget, err)
	}
}

func TestSwitch2AgentStopPairingCancelsInFlightBond(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "switch2.json")
	t.Setenv("FES_BLUETOOTH_SWITCH2_STATE", storePath)

	sw2Addr := "AA:BB:CC:DD:EE:01"
	sw2Path := "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01"
	sw2Payload := []byte{0x01, 0x00, 0x03, 0x7e, 0x05, 0x69, 0x20, 0x00, 0x01, 0x00, 0, 0, 0, 0, 0, 0}

	var mu sync.Mutex
	var pairCalls, startDisc, stopDisc, removeCalls int
	mockConn := newMockSwitch2Conn()
	mockConn.stallPair = true
	mockPad := newMockSwitch2Gamepad()

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	ctrlEvents := make(chan switch2Event, 8)
	a := &agent{
		attempts:                 newAttempts(),
		devices:                  map[string]devInfo{},
		adapters:                 map[string]adapterInfo{},
		configuredAdapters:       map[string]struct{}{},
		pendingPairingCancel:     map[string]struct{}{},
		logged:                   map[string]time.Time{},
		staleBondRemoved:         map[string]struct{}{},
		staleBondRemovalAttempts: map[string]int{},
		reconnectDone:            make(chan reconnectResult, maxReconnects),
		pairDone:                 make(chan pairResult, maxPairs),
		activePairAdapters:       map[string]struct{}{},
		deviceGeneration:         map[string]uint64{},
		forgotten:                map[string]struct{}{},
		controlCh:                make(chan controlRequest, 8),
		switch2Events:            ctrlEvents,
		switch2PausedDiscovery:   map[string]bool{},
		switch2: &switch2Manager{
			store:      newSwitch2Store(storePath),
			events:     ctrlEvents,
			bonded:     map[string]switch2BondRecord{},
			sessions:   map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{},
			dial: func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
				return mockConn, "public", nil
			},
			newGamepad: func(path string) (switch2Gamepad, error) {
				return mockPad, nil
			},
		},
	}

	discAdded := make(chan struct{}, 1)
	doneBus := make(chan error, 1)
	go func() {
		doneBus <- serveSwitch2BlueZFixture(server, sw2Path, sw2Payload, discAdded, &mu, &pairCalls, &startDisc, &stopDisc, &removeCalls)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	b, err := handshake(client)
	if err != nil {
		t.Fatal(err)
	}
	a.bus = b
	b.onCall = a.handleCall
	go b.readLoop()

	cs := &ControlServer{agent: a}
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- a.run(ctx)
	}()
	defer func() {
		cancel()
		select {
		case <-agentDone:
		case <-time.After(2 * time.Second):
		}
	}()

	waitCond(t, "adapter ready", func() bool {
		return cs.currentAgent().snapshot().AdapterConnected
	})

	reqStart := httptest.NewRequest(http.MethodPost, "/pairing/start", strings.NewReader(`{"duration_ms":30000}`))
	recStart := httptest.NewRecorder()
	cs.handleStartPairing(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("POST /pairing/start = %d %s", recStart.Code, recStart.Body.String())
	}

	discAdded <- struct{}{}
	select {
	case <-mockConn.pairSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight Switch 2 ATT pair command")
	}

	reqStop := httptest.NewRequest(http.MethodPost, "/pairing/stop", nil)
	recStop := httptest.NewRecorder()
	cs.handleStopPairing(recStop, reqStop)
	if recStop.Code != http.StatusOK {
		t.Fatalf("POST /pairing/stop = %d %s", recStop.Code, recStop.Body.String())
	}

	select {
	case <-mockConn.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected /pairing/stop to close in-flight Switch 2 ATT connection")
	}
	waitCond(t, "in-flight switch2 bond aborted", func() bool {
		return !a.switch2.IsConnected(sw2Addr) && a.switch2.ConnectingCount() == 0
	})
	if _, bonded := a.switch2.BondedRecord(sw2Addr); bonded || len(a.snapshot().Devices) != 0 {
		t.Fatalf("expected no Switch 2 bond or status entry after aborted pairing, got bonded=%v devices=%+v", bonded, a.snapshot().Devices)
	}
	reloaded, err := newSwitch2Store(storePath).load()
	if err != nil || len(reloaded) != 0 {
		t.Fatalf("expected empty switch2 store after aborted pairing, got (%v, %v)", reloaded, err)
	}
}

func TestSwitch2ManagerSerializeSaveAndForget(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "switch2.json")
	mgr := &switch2Manager{
		store:      newSwitch2Store(storePath),
		bonded:     map[string]switch2BondRecord{},
		sessions:   map[string]*switch2ActiveSession{},
		connecting: map[string]switch2Connecting{},
	}

	const addr1 = "AA:BB:CC:DD:EE:01"
	const addr2 = "AA:BB:CC:DD:EE:02"

	for i := range 25 {
		ctx1, cancel1 := context.WithCancel(context.Background())
		ctx2, cancel2 := context.WithCancel(context.Background())
		mgr.mu.Lock()
		mgr.sessions[addr1] = &switch2ActiveSession{cancel: cancel1, player: 1}
		mgr.sessions[addr2] = &switch2ActiveSession{cancel: cancel2, player: 2}
		mgr.mu.Unlock()

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			if err := mgr.saveBond(ctx1, switch2BondRecord{
				Address:        addr1,
				AdapterAddress: "00:1A:7D:DA:71:13",
				AddressType:    "public",
				Name:           switch2ProName,
				ProductID:      switch2ProProductID,
			}); err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("saveBond(addr1): %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := mgr.saveBond(ctx2, switch2BondRecord{
				Address:        addr2,
				AdapterAddress: "00:1A:7D:DA:71:13",
				AddressType:    "public",
				Name:           switch2ProName,
				ProductID:      switch2ProProductID,
			}); err != nil {
				t.Errorf("saveBond(addr2): %v", err)
			}
		}()
		go func(iter int) {
			defer wg.Done()
			if iter%2 == 0 {
				if err := mgr.Forget(addr1); err != nil {
					t.Errorf("iter %d Forget(%s): %v", iter, addr1, err)
				}
			}
		}(i)
		wg.Wait()
		cancel1()
		cancel2()

		loaded, err := mgr.store.load()
		if err != nil {
			t.Fatalf("iter %d store load: %v", i, err)
		}
		mgr.mu.Lock()
		wantLen := len(mgr.bonded)
		_, want1 := mgr.bonded[addr1]
		_, want2 := mgr.bonded[addr2]
		mgr.mu.Unlock()
		if len(loaded) != wantLen {
			t.Fatalf("iter %d: disk len=%d, memory len=%d (disk=%v)", i, len(loaded), wantLen, loaded)
		}
		if _, ok := loaded[addr1]; ok != want1 {
			t.Fatalf("iter %d: addr1 disk=%v memory=%v", i, ok, want1)
		}
		if _, ok := loaded[addr2]; ok != want2 || !want2 {
			t.Fatalf("iter %d: addr2 disk=%v memory=%v", i, ok, want2)
		}
	}

	// Late saveBond for a forgotten/canceled session must not resurrect the bond on disk.
	if err := mgr.Forget(addr2); err != nil {
		t.Fatalf("Forget(%s): %v", addr2, err)
	}
	canceledCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	if err := mgr.saveBond(canceledCtx, switch2BondRecord{Address: addr2}); err == nil {
		t.Fatal("saveBond succeeded for canceled/forgotten session")
	}
	finalLoaded, err := mgr.store.load()
	if err != nil || len(finalLoaded) != 0 {
		t.Fatalf("expected empty store after forget, got (%v, %v)", finalLoaded, err)
	}
}

func TestSwitch2AgentRebondAndReconnectAdapterGuards(t *testing.T) {
	const sw2Addr = "AA:BB:CC:DD:EE:01"
	const localAdapterMAC = "00:1A:7D:DA:71:13"
	const otherHostMAC = "11:22:33:44:55:66"
	const adapterPath = "/org/bluez/hci0"
	const devPath = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01"

	newAgent := func(storedAdapter string) (*agent, func() int, chan struct{}) {
		var mu sync.Mutex
		dials := 0
		dialed := make(chan struct{}, 4)
		mgr := &switch2Manager{
			store: newSwitch2Store(filepath.Join(t.TempDir(), "switch2.json")),
			bonded: map[string]switch2BondRecord{
				sw2Addr: {
					Address:        sw2Addr,
					AdapterAddress: storedAdapter,
					AddressType:    "public",
					Name:           switch2ProName,
					ProductID:      switch2ProProductID,
				},
			},
			sessions:   map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{},
			dial: func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
				mu.Lock()
				dials++
				mu.Unlock()
				dialed <- struct{}{}
				<-ctx.Done()
				return nil, "", ctx.Err()
			},
			newGamepad: func(path string) (switch2Gamepad, error) {
				return newMockSwitch2Gamepad(), nil
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		a := &agent{
			bluezOwner:             ":1.1",
			reconnectCtx:           ctx,
			pairingCtx:             ctx,
			adapters:               map[string]adapterInfo{adapterPath: {Path: adapterPath, Address: localAdapterMAC, Powered: true}},
			switch2PausedDiscovery: map[string]bool{},
			switch2:                mgr,
		}
		dialCount := func() int {
			mu.Lock()
			defer mu.Unlock()
			return dials
		}
		return a, dialCount, dialed
	}

	pairingAdv := switch2Adv{VendorID: nintendoVendorID, ProductID: switch2ProProductID, PairingMode: true}
	otherWakeAdv := switch2Adv{VendorID: nintendoVendorID, ProductID: switch2ProProductID, Wake: true, ReconnectMAC: otherHostMAC}
	ourWakeAdv := switch2Adv{VendorID: nintendoVendorID, ProductID: switch2ProProductID, Wake: true, ReconnectMAC: localAdapterMAC}
	dev := devInfo{Path: devPath, Address: sw2Addr, AddressType: "public", Name: switch2ProName}

	t.Run("stored pad advertising PairingMode outside pairing window is ignored", func(t *testing.T) {
		a, dialCount, _ := newAgent(localAdapterMAC)
		a.actSwitch2(context.Background(), dev, pairingAdv)
		if n := dialCount(); n != 0 || a.switch2.ConnectingCount() != 0 {
			t.Fatalf("expected no re-bond dial outside pairing window (dials=%d connecting=%d)", n, a.switch2.ConnectingCount())
		}
	})

	t.Run("wake advertisement for another host MAC is ignored", func(t *testing.T) {
		a, dialCount, _ := newAgent(localAdapterMAC)
		a.actSwitch2(context.Background(), dev, otherWakeAdv)
		if n := dialCount(); n != 0 || a.switch2.ConnectingCount() != 0 {
			t.Fatalf("expected no dial for other host wake MAC (dials=%d connecting=%d)", n, a.switch2.ConnectingCount())
		}
	})

	t.Run("wake advertisement on mismatched stored adapter MAC is ignored", func(t *testing.T) {
		a, dialCount, _ := newAgent(otherHostMAC)
		a.actSwitch2(context.Background(), dev, ourWakeAdv)
		if n := dialCount(); n != 0 || a.switch2.ConnectingCount() != 0 {
			t.Fatalf("expected no dial when stored adapter mismatches (dials=%d connecting=%d)", n, a.switch2.ConnectingCount())
		}
		a.trySwitch2Reconnect(context.Background())
		if n := dialCount(); n != 0 || a.switch2.ConnectingCount() != 0 {
			t.Fatalf("expected trySwitch2Reconnect to skip mismatched adapter (dials=%d connecting=%d)", n, a.switch2.ConnectingCount())
		}
	})

	t.Run("wake advertisement matching local and stored adapter dials without pairing window", func(t *testing.T) {
		a, _, dialed := newAgent(localAdapterMAC)
		a.actSwitch2(context.Background(), dev, ourWakeAdv)
		select {
		case <-dialed:
		case <-time.After(time.Second):
			t.Fatal("expected wake reconnect dial when ReconnectMAC and stored AdapterAddress match local adapter")
		}
		a.switch2.CancelConnecting()
	})
}

func TestSwitch2PauseDiscoveryFailurePerAdapterRestoreAndForgetError(t *testing.T) {
	t.Run("non-benign StopDiscovery error aborts Switch 2 dial", func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()

		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, "AUTH EXTERNAL") {
				return
			}
			if _, err := server.Write([]byte("OK 00112233445566778899aabbccddeeff\r\n")); err != nil {
				return
			}
			if begin, err := r.ReadString('\n'); err != nil || begin != "BEGIN\r\n" {
				return
			}
			var serial uint32
			next := func() uint32 { serial++; return serial }
			for {
				msg, err := readMessage(server)
				if err != nil {
					return
				}
				switch msg.Member {
				case "StopDiscovery":
					_ = writeMessage(server, &Message{Type: msgError, Serial: next(), ReplySerial: msg.Serial, ErrorName: "org.bluez.Error.Failed", Signature: "s"}, bodyString("busy"))
				default:
					_ = writeMessage(server, &Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
				}
			}
		}()

		b, err := handshake(client)
		if err != nil {
			t.Fatal(err)
		}
		go b.readLoop()

		dials := 0
		a := &agent{
			bus:        b,
			bluezOwner: ":1.1",
			adapters: map[string]adapterInfo{
				"/org/bluez/hci0": {Path: "/org/bluez/hci0", Address: "00:1A:7D:DA:71:13", Powered: true, Discovering: true},
			},
			pairingUntil:           time.Now().Add(30 * time.Second),
			pairingCtx:             context.Background(),
			reconnectCtx:           context.Background(),
			configuredAdapters:     map[string]struct{}{},
			logged:                 map[string]time.Time{},
			switch2PausedDiscovery: map[string]bool{},
			switch2: &switch2Manager{
				store:      newSwitch2Store(filepath.Join(t.TempDir(), "switch2.json")),
				bonded:     map[string]switch2BondRecord{},
				sessions:   map[string]*switch2ActiveSession{},
				connecting: map[string]switch2Connecting{},
				dial: func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
					dials++
					return nil, "", errors.New("unexpected dial")
				},
			},
		}

		a.actSwitch2(context.Background(), devInfo{
			Path:        "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01",
			Address:     "AA:BB:CC:DD:EE:01",
			AddressType: "public",
		}, switch2Adv{VendorID: nintendoVendorID, ProductID: switch2ProProductID, PairingMode: true})
		if dials != 0 || a.switch2.ConnectingCount() != 0 || a.switch2PausedDiscovery["/org/bluez/hci0"] {
			t.Fatalf("expected failed StopDiscovery to abort dial cleanly (dials=%d connecting=%d paused=%v)", dials, a.switch2.ConnectingCount(), a.switch2PausedDiscovery["/org/bluez/hci0"])
		}
	})

	t.Run("discovery restores per adapter when another adapter is still connecting", func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()

		var mu sync.Mutex
		var startedPaths []string
		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, "AUTH EXTERNAL") {
				return
			}
			if _, err := server.Write([]byte("OK 00112233445566778899aabbccddeeff\r\n")); err != nil {
				return
			}
			if begin, err := r.ReadString('\n'); err != nil || begin != "BEGIN\r\n" {
				return
			}
			var serial uint32
			next := func() uint32 { serial++; return serial }
			for {
				msg, err := readMessage(server)
				if err != nil {
					return
				}
				if msg.Member == "StartDiscovery" {
					mu.Lock()
					startedPaths = append(startedPaths, msg.Path)
					mu.Unlock()
				}
				_ = writeMessage(server, &Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
			}
		}()

		b, err := handshake(client)
		if err != nil {
			t.Fatal(err)
		}
		go b.readLoop()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr := &switch2Manager{
			store:    newSwitch2Store(filepath.Join(t.TempDir(), "switch2.json")),
			bonded:   map[string]switch2BondRecord{},
			sessions: map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{
				"AA:BB:CC:DD:EE:01": {cancel: func() {}, adapterPath: "/org/bluez/hci1"},
			},
		}
		if got := mgr.ConnectingCountForAdapter("/org/bluez/hci0"); got != 0 {
			t.Fatalf("ConnectingCountForAdapter(hci0) = %d, want 0", got)
		}
		if got := mgr.ConnectingCountForAdapter("/org/bluez/hci1"); got != 1 {
			t.Fatalf("ConnectingCountForAdapter(hci1) = %d, want 1", got)
		}
		a := &agent{
			bus:        b,
			bluezOwner: ":1.1",
			adapters: map[string]adapterInfo{
				"/org/bluez/hci0": {Path: "/org/bluez/hci0", Powered: true},
				"/org/bluez/hci1": {Path: "/org/bluez/hci1", Powered: true},
			},
			pairingUntil:           time.Now().Add(30 * time.Second),
			configuredAdapters:     map[string]struct{}{},
			logged:                 map[string]time.Time{},
			switch2PausedDiscovery: map[string]bool{"/org/bluez/hci0": true, "/org/bluez/hci1": true},
			switch2:                mgr,
		}
		a.handleSwitch2Event(ctx, switch2Event{Kind: switch2EventAttemptFailed, Address: "AA:BB:CC:DD:EE:02", AdapterPath: "/org/bluez/hci0", Err: errors.New("timeout")})
		if a.switch2PausedDiscovery["/org/bluez/hci0"] {
			t.Fatal("expected hci0 paused flag to clear independently while hci1 is still connecting")
		}
		if !a.switch2PausedDiscovery["/org/bluez/hci1"] {
			t.Fatal("expected hci1 paused flag to stay set while hci1 attempt is active")
		}
		mu.Lock()
		gotPaths := append([]string(nil), startedPaths...)
		mu.Unlock()
		if len(gotPaths) != 1 || gotPaths[0] != "/org/bluez/hci0" {
			t.Fatalf("StartDiscovery restored on %v, want [/org/bluez/hci0]", gotPaths)
		}
	})

	t.Run("forgetDevice returns 500 and retains bond when store save fails", func(t *testing.T) {
		const sw2Addr = "AA:BB:CC:DD:EE:01"
		badPath := t.TempDir() // directory path makes os.Rename fail deterministically
		mgr := &switch2Manager{
			store: newSwitch2Store(badPath),
			bonded: map[string]switch2BondRecord{
				sw2Addr: {Address: sw2Addr, Name: switch2ProName, ProductID: switch2ProProductID},
			},
			sessions:   map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{},
		}
		a := &agent{
			adapters:  map[string]adapterInfo{},
			devices:   map[string]devInfo{},
			forgotten: map[string]struct{}{},
			logged:    map[string]time.Time{},
			switch2:   mgr,
		}
		_, err := a.forgetDevice(context.Background(), sw2Addr)
		if err == nil {
			t.Fatal("expected forgetDevice to fail when bond store cannot be persisted")
		}
		var ce *controlError
		if !errors.As(err, &ce) || ce.code != http.StatusInternalServerError {
			t.Fatalf("expected 500 controlError, got %v", err)
		}
		if _, bonded := mgr.BondedRecord(sw2Addr); !bonded {
			t.Fatal("expected bond to remain in memory after failed Forget persistence")
		}
		if _, marked := a.forgotten[sw2Addr]; marked {
			t.Fatal("expected forgotten map to remain unset after failed Forget")
		}
	})

	t.Run("saveBond rolls back memory and aborts ready when store save fails", func(t *testing.T) {
		const sw2Addr = "AA:BB:CC:DD:EE:01"
		badPath := t.TempDir()
		events := make(chan switch2Event, 8)
		mockConn := newMockSwitch2Conn()
		mockPad := newMockSwitch2Gamepad()

		mgr := &switch2Manager{
			store:      newSwitch2Store(badPath),
			events:     events,
			bonded:     map[string]switch2BondRecord{},
			sessions:   map[string]*switch2ActiveSession{},
			connecting: map[string]switch2Connecting{},
			dial: func(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
				return mockConn, "public", nil
			},
			newGamepad: func(path string) (switch2Gamepad, error) {
				return mockPad, nil
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if !mgr.StartConnect(ctx, switch2ConnectTarget{
			Address:     sw2Addr,
			AddressType: "public",
			AdapterMAC:  "00:1A:7D:DA:71:13",
			AdapterPath: "/org/bluez/hci0",
			Bond:        true,
			DialTimeout: 2 * time.Second,
		}, 0) {
			t.Fatal("expected StartConnect to start")
		}

		var ev switch2Event
		select {
		case ev = <-events:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for switch2 event")
		}
		if ev.Kind != switch2EventAttemptFailed || ev.Err == nil {
			t.Fatalf("expected switch2EventAttemptFailed with error, got %+v", ev)
		}
		if _, bonded := mgr.BondedRecord(sw2Addr); bonded || mgr.IsConnected(sw2Addr) {
			t.Fatalf("expected failed store save to leave bonded=%v connected=%v false", bonded, mgr.IsConnected(sw2Addr))
		}
	})

	t.Run("forgetDevice commits Switch 2 forget even when BlueZ RemoveDevice fails", func(t *testing.T) {
		const sw2Addr = "AA:BB:CC:DD:EE:01"
		const sw2Path = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01"
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()

		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, "AUTH EXTERNAL") {
				return
			}
			if _, err := server.Write([]byte("OK 00112233445566778899aabbccddeeff\r\n")); err != nil {
				return
			}
			if begin, err := r.ReadString('\n'); err != nil || begin != "BEGIN\r\n" {
				return
			}
			var serial uint32
			next := func() uint32 { serial++; return serial }
			for {
				msg, err := readMessage(server)
				if err != nil {
					return
				}
				if msg.Member == "RemoveDevice" {
					_ = writeMessage(server, &Message{Type: msgError, Serial: next(), ReplySerial: msg.Serial, ErrorName: "org.bluez.Error.Failed", Signature: "s"}, bodyString("busy"))
				} else {
					_ = writeMessage(server, &Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
				}
			}
		}()

		b, err := handshake(client)
		if err != nil {
			t.Fatal(err)
		}
		go b.readLoop()

		storePath := filepath.Join(t.TempDir(), "switch2.json")
		store := newSwitch2Store(storePath)
		rec := switch2BondRecord{Address: sw2Addr, Name: switch2ProName, ProductID: switch2ProProductID}
		if err := store.save([]switch2BondRecord{rec}); err != nil {
			t.Fatal(err)
		}
		mgr := newSwitch2Manager(store, nil)
		a := &agent{
			bus:        b,
			bluezOwner: ":1.1",
			adapters:   map[string]adapterInfo{"/org/bluez/hci0": {Path: "/org/bluez/hci0", Powered: true}},
			devices: map[string]devInfo{
				sw2Path: {
					Path:             sw2Path,
					Address:          sw2Addr,
					AddressType:      "public",
					Name:             switch2ProName,
					ManufacturerData: map[uint16][]byte{switch2CompanyID: {0x01, 0x00, 0x03, 0x7e, 0x05, 0x69, 0x20, 0, 0x01, 0}},
				},
			},
			forgotten: map[string]struct{}{},
			logged:    map[string]time.Time{},
			switch2:   mgr,
		}
		st, err := a.forgetDevice(context.Background(), sw2Addr)
		if err != nil {
			t.Fatalf("expected Switch 2 forgetDevice to succeed despite RemoveDevice error, got %v", err)
		}
		if len(st.Devices) != 0 {
			t.Fatalf("expected 0 devices in snapshot after Switch 2 forget, got %+v", st.Devices)
		}
		if _, bonded := mgr.BondedRecord(sw2Addr); bonded {
			t.Fatal("expected Switch 2 bond cleared in memory")
		}
		if _, marked := a.forgotten[sw2Addr]; !marked {
			t.Fatal("expected forgotten guard recorded after committed Switch 2 forget")
		}
		reloaded, err := store.load()
		if err != nil || len(reloaded) != 0 {
			t.Fatalf("expected empty switch2 store on disk, got (%v, %v)", reloaded, err)
		}
	})

	t.Run("same-adapter handshaking session keeps discovery paused until ready", func(t *testing.T) {
		const addrA = "AA:BB:CC:DD:EE:01"
		const addrB = "AA:BB:CC:DD:EE:02"
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()

		var mu sync.Mutex
		var startedPaths []string
		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, "AUTH EXTERNAL") {
				return
			}
			if _, err := server.Write([]byte("OK 00112233445566778899aabbccddeeff\r\n")); err != nil {
				return
			}
			if begin, err := r.ReadString('\n'); err != nil || begin != "BEGIN\r\n" {
				return
			}
			var serial uint32
			next := func() uint32 { serial++; return serial }
			for {
				msg, err := readMessage(server)
				if err != nil {
					return
				}
				if msg.Member == "StartDiscovery" {
					mu.Lock()
					startedPaths = append(startedPaths, msg.Path)
					mu.Unlock()
				}
				_ = writeMessage(server, &Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
			}
		}()

		b, err := handshake(client)
		if err != nil {
			t.Fatal(err)
		}
		go b.readLoop()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr := &switch2Manager{
			store:      newSwitch2Store(filepath.Join(t.TempDir(), "switch2.json")),
			bonded:     map[string]switch2BondRecord{},
			connecting: map[string]switch2Connecting{},
			sessions: map[string]*switch2ActiveSession{
				addrA: {cancel: func() {}, player: 1, adapterPath: "/org/bluez/hci0", handshaking: true},
			},
		}
		if !mgr.IsConnecting(addrA) || mgr.IsConnected(addrA) {
			t.Fatalf("expected handshaking session A IsConnecting=true IsConnected=false (connecting=%v connected=%v)", mgr.IsConnecting(addrA), mgr.IsConnected(addrA))
		}
		if got := mgr.ConnectingCountForAdapter("/org/bluez/hci0"); got != 1 {
			t.Fatalf("ConnectingCountForAdapter(hci0) = %d, want 1", got)
		}
		if devs := mgr.Devices(); len(devs) != 0 {
			t.Fatalf("expected pre-ready handshaking session excluded from Devices(), got %+v", devs)
		}

		a := &agent{
			bus:        b,
			bluezOwner: ":1.1",
			adapters: map[string]adapterInfo{
				"/org/bluez/hci0": {Path: "/org/bluez/hci0", Powered: true},
			},
			pairingUntil:           time.Now().Add(30 * time.Second),
			configuredAdapters:     map[string]struct{}{},
			logged:                 map[string]time.Time{},
			switch2PausedDiscovery: map[string]bool{"/org/bluez/hci0": true},
			switch2:                mgr,
		}

		// Second controller on the same adapter fails while A is still handshaking: must keep discovery paused.
		a.handleSwitch2Event(ctx, switch2Event{Kind: switch2EventAttemptFailed, Address: addrB, AdapterPath: "/org/bluez/hci0", Err: errors.New("timeout")})
		if !a.switch2PausedDiscovery["/org/bluez/hci0"] {
			t.Fatal("expected hci0 discovery to stay paused while session A is handshaking")
		}
		mu.Lock()
		beforeCount := len(startedPaths)
		mu.Unlock()
		if beforeCount != 0 {
			t.Fatalf("expected no StartDiscovery before session A finishes handshaking, got %v", startedPaths)
		}

		// Session A finishes handshaking -> ConnectingCountForAdapter drops to 0 and discovery resumes.
		mgr.mu.Lock()
		mgr.sessions[addrA].handshaking = false
		mgr.mu.Unlock()
		a.handleSwitch2Event(ctx, switch2Event{Kind: switch2EventConnected, Address: addrA, AdapterPath: "/org/bluez/hci0"})
		if a.switch2PausedDiscovery["/org/bluez/hci0"] {
			t.Fatal("expected hci0 paused flag cleared once session A completed handshake")
		}
		mu.Lock()
		afterPaths := append([]string(nil), startedPaths...)
		mu.Unlock()
		if len(afterPaths) != 1 || afterPaths[0] != "/org/bluez/hci0" {
			t.Fatalf("StartDiscovery restored on %v, want [/org/bluez/hci0]", afterPaths)
		}
	})
}

func waitCond(t *testing.T, label string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}

func serveSwitch2BlueZFixture(
	conn io.ReadWriteCloser,
	sw2Path string,
	sw2Payload []byte,
	emitDisc <-chan struct{},
	mu *sync.Mutex,
	pairCalls, startDisc, stopDisc, removeCalls *int,
) error {
	defer conn.Close()
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.Contains(line, "AUTH EXTERNAL") {
		return errors.New("missing EXTERNAL auth")
	}
	if _, err := conn.Write([]byte("OK 00112233445566778899aabbccddeeff\r\n")); err != nil {
		return err
	}
	begin, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	if begin != "BEGIN\r\n" {
		return errors.New("missing BEGIN")
	}
	var nextSerial uint32
	next := func() uint32 {
		nextSerial++
		return nextSerial
	}
	writeMsg := func(msg *Message, body []byte) error {
		return writeMessage(conn.(interface {
			Read([]byte) (int, error)
			Write([]byte) (int, error)
		}), msg, body)
	}

	go func() {
		<-emitDisc
		e := &encoder{}
		e.str(sw2Path)
		e.array(8, func() {
			e.pad(8)
			e.str(deviceIface)
			e.array(8, func() {
				props := []fixtureProp{
					propString("Address", "AA:BB:CC:DD:EE:01"),
					propString("AddressType", "public"),
					propString("Name", switch2ProName),
					propBool("Paired", false),
					propBool("Connected", false),
					propManufacturerData(switch2CompanyID, sw2Payload),
				}
				for _, p := range props {
					e.pad(8)
					e.str(p.name)
					e.sig(p.sig)
					p.write(e)
				}
			})
		})
		_ = writeMsg(&Message{Type: msgSignal, Serial: next(), Path: "/", Iface: objectsIface, Member: "InterfacesAdded", Signature: "oa{sa{sv}}"}, e.buf)
	}()

	for {
		msg, err := readMessage(conn)
		if err != nil {
			return err
		}
		switch msg.Member {
		case "Hello":
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial, Signature: "s"}, bodyString(":1.99"))
		case "AddMatch", "RegisterAgent", "RequestDefaultAgent", "Set":
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
		case "GetNameOwner":
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial, Signature: "s"}, bodyString(":1.1"))
		case "GetManagedObjects":
			body := encodeObjects([]fixtureObj{{
				path: "/org/bluez/hci0",
				ifaces: []fixtureIface{{
					name: adapterIface,
					props: []fixtureProp{
						propString("Name", "hci0"),
						propString("Address", "00:1A:7D:DA:71:13"),
						propBool("Powered", true),
						propBool("Discovering", false),
					},
				}},
			}})
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial, Signature: "a{oa{sa{sv}}}"}, body)
		case "StartDiscovery":
			mu.Lock()
			*startDisc++
			mu.Unlock()
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
		case "StopDiscovery":
			mu.Lock()
			*stopDisc++
			mu.Unlock()
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
		case "RemoveDevice":
			mu.Lock()
			*removeCalls++
			mu.Unlock()
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
		case "Pair":
			mu.Lock()
			*pairCalls++
			mu.Unlock()
			_ = writeMsg(&Message{Type: msgError, Serial: next(), ReplySerial: msg.Serial, ErrorName: "org.bluez.Error.Failed", Signature: "s"}, bodyString("unexpected BlueZ pair"))
		default:
			_ = writeMsg(&Message{Type: msgMethodReturn, Serial: next(), ReplySerial: msg.Serial}, nil)
		}
	}
}
