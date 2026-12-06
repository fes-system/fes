package btagent

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"
)

const (
	attErrorRsp       byte = 0x01
	attExchangeMTUReq byte = 0x02
	attExchangeMTURsp byte = 0x03
	attFindInfoReq    byte = 0x04
	attFindInfoRsp    byte = 0x05
	attReadByTypeReq  byte = 0x08
	attReadByTypeRsp  byte = 0x09
	attReadByGroupReq byte = 0x10
	attReadByGroupRsp byte = 0x11
	attWriteReq       byte = 0x12
	attWriteRsp       byte = 0x13
	attHandleValueNtf byte = 0x1b
	attWriteCmd       byte = 0x52

	attErrAttrNotFound byte = 0x0a

	gattUUIDPrimaryService uint16 = 0x2800
	gattUUIDCharacteristic uint16 = 0x2803
	gattUUIDCCCD           uint16 = 0x2902

	attReqTimeout  = 3 * time.Second
	sw2CmdTimeout  = 2 * time.Second
	sw2ClientMTU   = 247
	sw2RetryTries  = 3
	sw2RetryBackff = 80 * time.Millisecond
)

type switch2Conn interface {
	ReadPacket(ctx context.Context) ([]byte, error)
	WritePacket(pdu []byte) error
	Close() error
}

type switch2Gamepad interface {
	Update(rep switch2InputReport, leftX, leftY, rightX, rightY int32) error
	ReleaseAll() error
	Close() error
}

type switch2SessionOptions struct {
	Address    string
	AdapterMAC string
	Player     int
	Bond       bool
}

type attError struct {
	ReqOpcode byte
	Handle    uint16
	Code      byte
}

func (e *attError) Error() string {
	return fmt.Sprintf("att error op=0x%02x handle=0x%04x code=0x%02x", e.ReqOpcode, e.Handle, e.Code)
}

type switch2Handles struct {
	input       uint16
	inputCCCD   uint16
	cmdWrite    uint16
	cmdResp     uint16
	cmdRespCCCD uint16
}

func defaultSwitch2Handles() switch2Handles {
	return switch2Handles{
		input:       switch2DefaultInputHandle,
		inputCCCD:   switch2DefaultInputCCCD,
		cmdWrite:    switch2DefaultCmdWriteHandle,
		cmdResp:     switch2DefaultCmdRespHandle,
		cmdRespCCCD: switch2DefaultCmdRespCCCD,
	}
}

type switch2ATTClient struct {
	conn switch2Conn

	reqMu   sync.Mutex
	waitMu  sync.Mutex
	respCh  chan []byte
	doneCh  chan struct{}
	closeDo sync.Once

	cmdMu   sync.Mutex
	cmdWait chan []byte

	onNotify func(handle uint16, value []byte)
}

func newSwitch2ATTClient(conn switch2Conn) *switch2ATTClient {
	return &switch2ATTClient{
		conn:    conn,
		doneCh:  make(chan struct{}),
		cmdWait: make(chan []byte, 1),
	}
}

func (c *switch2ATTClient) start(ctx context.Context) {
	go c.readLoop(ctx)
}

func (c *switch2ATTClient) close() error {
	var err error
	c.closeDo.Do(func() {
		err = c.conn.Close()
		<-c.doneCh
	})
	return err
}

func (c *switch2ATTClient) readLoop(ctx context.Context) {
	defer close(c.doneCh)
	for {
		pdu, err := c.conn.ReadPacket(ctx)
		if err != nil || len(pdu) == 0 {
			return
		}
		if pdu[0] == attHandleValueNtf {
			if len(pdu) < 3 {
				continue
			}
			handle := binary.LittleEndian.Uint16(pdu[1:3])
			if c.onNotify != nil {
				c.onNotify(handle, pdu[3:])
			}
			continue
		}
		c.waitMu.Lock()
		ch := c.respCh
		if ch != nil {
			c.respCh = nil
		}
		c.waitMu.Unlock()
		if ch != nil {
			ch <- append([]byte(nil), pdu...)
		}
	}
}

func (c *switch2ATTClient) request(ctx context.Context, pdu []byte) ([]byte, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()

	ch := make(chan []byte, 1)
	c.waitMu.Lock()
	c.respCh = ch
	c.waitMu.Unlock()

	clearWait := func() {
		c.waitMu.Lock()
		if c.respCh == ch {
			c.respCh = nil
		}
		c.waitMu.Unlock()
	}

	if err := c.conn.WritePacket(pdu); err != nil {
		clearWait()
		return nil, err
	}

	timer := time.NewTimer(attReqTimeout)
	defer timer.Stop()

	select {
	case resp := <-ch:
		if len(resp) >= 5 && resp[0] == attErrorRsp {
			return nil, &attError{
				ReqOpcode: resp[1],
				Handle:    binary.LittleEndian.Uint16(resp[2:4]),
				Code:      resp[4],
			}
		}
		return resp, nil
	case <-c.doneCh:
		clearWait()
		return nil, io.EOF
	case <-ctx.Done():
		clearWait()
		return nil, ctx.Err()
	case <-timer.C:
		clearWait()
		return nil, context.DeadlineExceeded
	}
}

func (c *switch2ATTClient) exchangeMTU(ctx context.Context, clientMTU uint16) error {
	var pdu [3]byte
	pdu[0] = attExchangeMTUReq
	binary.LittleEndian.PutUint16(pdu[1:3], clientMTU)
	resp, err := c.request(ctx, pdu[:])
	if err != nil {
		return err
	}
	if len(resp) < 3 || resp[0] != attExchangeMTURsp {
		return errors.New("unexpected ATT exchange MTU response")
	}
	return nil
}

func (c *switch2ATTClient) writeReq(ctx context.Context, handle uint16, value []byte) error {
	pdu := make([]byte, 3+len(value))
	pdu[0] = attWriteReq
	binary.LittleEndian.PutUint16(pdu[1:3], handle)
	copy(pdu[3:], value)
	resp, err := c.request(ctx, pdu)
	if err != nil {
		return err
	}
	if len(resp) == 0 || resp[0] != attWriteRsp {
		return errors.New("unexpected ATT write response")
	}
	return nil
}

func (c *switch2ATTClient) writeCmd(handle uint16, value []byte) error {
	pdu := make([]byte, 3+len(value))
	pdu[0] = attWriteCmd
	binary.LittleEndian.PutUint16(pdu[1:3], handle)
	copy(pdu[3:], value)
	return c.conn.WritePacket(pdu)
}

func (c *switch2ATTClient) subscribe(ctx context.Context, cccdHandle uint16) error {
	return c.writeReq(ctx, cccdHandle, []byte{0x01, 0x00})
}

type attServiceRange struct {
	start uint16
	end   uint16
}

type attCharEntry struct {
	declHandle  uint16
	props       byte
	valueHandle uint16
	uuid        string
}

func decodeATTUUID(raw []byte) string {
	switch len(raw) {
	case 2:
		return fmt.Sprintf("%04x", binary.LittleEndian.Uint16(raw))
	case 16:
		var b [16]byte
		for i := range 16 {
			b[i] = raw[15-i]
		}
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
			binary.BigEndian.Uint32(b[0:4]),
			binary.BigEndian.Uint16(b[4:6]),
			binary.BigEndian.Uint16(b[6:8]),
			binary.BigEndian.Uint16(b[8:10]),
			b[10:16])
	default:
		return ""
	}
}

func (c *switch2ATTClient) discoverHandles(ctx context.Context) switch2Handles {
	h := defaultSwitch2Handles()
	services, err := c.discoverServices(ctx)
	if err != nil || len(services) == 0 {
		return h
	}
	var allChars []attCharEntry
	for _, svc := range services {
		chars, err := c.discoverCharacteristics(ctx, svc)
		if err != nil {
			continue
		}
		allChars = append(allChars, chars...)
	}
	for i, ch := range allChars {
		end := uint16(0xffff)
		if i+1 < len(allChars) {
			end = allChars[i+1].declHandle - 1
		}
		cccd := uint16(0)
		if ch.props&0x30 != 0 && end > ch.valueHandle {
			cccd, _ = c.findCCCD(ctx, ch.valueHandle+1, end)
		}
		switch strings.ToLower(ch.uuid) {
		case switch2InputReportUUID:
			h.input = ch.valueHandle
			if cccd != 0 {
				h.inputCCCD = cccd
			}
		case switch2CmdWriteUUID:
			h.cmdWrite = ch.valueHandle
		case switch2CmdRespUUID:
			h.cmdResp = ch.valueHandle
			if cccd != 0 {
				h.cmdRespCCCD = cccd
			}
		}
	}
	return h
}

func (c *switch2ATTClient) discoverServices(ctx context.Context) ([]attServiceRange, error) {
	var out []attServiceRange
	start := uint16(0x0001)
	for start != 0 {
		var req [7]byte
		req[0] = attReadByGroupReq
		binary.LittleEndian.PutUint16(req[1:3], start)
		binary.LittleEndian.PutUint16(req[3:5], 0xffff)
		binary.LittleEndian.PutUint16(req[5:7], gattUUIDPrimaryService)
		resp, err := c.request(ctx, req[:])
		if err != nil {
			var ae *attError
			if errors.As(err, &ae) && ae.Code == attErrAttrNotFound {
				break
			}
			return out, err
		}
		if len(resp) < 2 || resp[0] != attReadByGroupRsp {
			break
		}
		entryLen := int(resp[1])
		data := resp[2:]
		if entryLen < 6 || len(data) < entryLen {
			break
		}
		var lastEnd uint16
		for i := 0; i+entryLen <= len(data); i += entryLen {
			s := binary.LittleEndian.Uint16(data[i : i+2])
			e := binary.LittleEndian.Uint16(data[i+2 : i+4])
			out = append(out, attServiceRange{start: s, end: e})
			lastEnd = e
		}
		if lastEnd == 0xffff || lastEnd < start {
			break
		}
		start = lastEnd + 1
	}
	return out, nil
}

func (c *switch2ATTClient) discoverCharacteristics(ctx context.Context, svc attServiceRange) ([]attCharEntry, error) {
	var out []attCharEntry
	start := svc.start
	for start <= svc.end {
		var req [7]byte
		req[0] = attReadByTypeReq
		binary.LittleEndian.PutUint16(req[1:3], start)
		binary.LittleEndian.PutUint16(req[3:5], svc.end)
		binary.LittleEndian.PutUint16(req[5:7], gattUUIDCharacteristic)
		resp, err := c.request(ctx, req[:])
		if err != nil {
			var ae *attError
			if errors.As(err, &ae) && ae.Code == attErrAttrNotFound {
				break
			}
			return out, err
		}
		if len(resp) < 2 || resp[0] != attReadByTypeRsp {
			break
		}
		entryLen := int(resp[1])
		data := resp[2:]
		if entryLen < 7 || len(data) < entryLen {
			break
		}
		var last uint16
		for i := 0; i+entryLen <= len(data); i += entryLen {
			decl := binary.LittleEndian.Uint16(data[i : i+2])
			props := data[i+2]
			val := binary.LittleEndian.Uint16(data[i+3 : i+5])
			out = append(out, attCharEntry{
				declHandle:  decl,
				props:       props,
				valueHandle: val,
				uuid:        decodeATTUUID(data[i+5 : i+entryLen]),
			})
			last = val
		}
		if last == 0xffff || last < start {
			break
		}
		start = last + 1
	}
	return out, nil
}

func (c *switch2ATTClient) findCCCD(ctx context.Context, start, end uint16) (uint16, error) {
	for start <= end {
		var req [5]byte
		req[0] = attFindInfoReq
		binary.LittleEndian.PutUint16(req[1:3], start)
		binary.LittleEndian.PutUint16(req[3:5], end)
		resp, err := c.request(ctx, req[:])
		if err != nil {
			var ae *attError
			if errors.As(err, &ae) && ae.Code == attErrAttrNotFound {
				return 0, nil
			}
			return 0, err
		}
		if len(resp) < 2 || resp[0] != attFindInfoRsp {
			return 0, nil
		}
		entryLen := 4
		if resp[1] == 0x02 {
			entryLen = 18
		} else if resp[1] != 0x01 {
			return 0, nil
		}
		data := resp[2:]
		if len(data) < entryLen {
			return 0, nil
		}
		var last uint16
		for i := 0; i+entryLen <= len(data); i += entryLen {
			h := binary.LittleEndian.Uint16(data[i : i+2])
			if entryLen == 4 && binary.LittleEndian.Uint16(data[i+2:i+4]) == gattUUIDCCCD {
				return h, nil
			}
			last = h
		}
		if last == 0xffff || last < start {
			return 0, nil
		}
		start = last + 1
	}
	return 0, nil
}

func (c *switch2ATTClient) deliverCmdResp(data []byte) {
	select {
	case <-c.cmdWait:
	default:
	}
	c.cmdWait <- append([]byte(nil), data...)
}

func (c *switch2ATTClient) writeCommand(ctx context.Context, cmdWrite uint16, cmdID, subcmdID byte, data []byte) ([]byte, error) {
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()

	select {
	case <-c.cmdWait:
	default:
	}

	if err := c.writeCmd(cmdWrite, buildSwitch2Command(cmdID, subcmdID, data)); err != nil {
		return nil, err
	}

	timer := time.NewTimer(sw2CmdTimeout)
	defer timer.Stop()

	select {
	case resp := <-c.cmdWait:
		return parseSwitch2CommandResp(resp, cmdID)
	case <-c.doneCh:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	}
}

func (c *switch2ATTClient) readMemory(ctx context.Context, cmdWrite uint16, length byte, addr uint32) ([]byte, error) {
	var payload [8]byte
	payload[0] = length
	payload[1] = 0x7e
	binary.LittleEndian.PutUint32(payload[4:8], addr)
	body, err := c.writeCommand(ctx, cmdWrite, switch2CmdMemory, switch2SubMemoryRead, payload[:])
	if err != nil {
		return nil, err
	}
	return parseMemoryReadPayload(body, length, addr)
}

func runWithSwitch2Retry(ctx context.Context, fn func() error) error {
	var last error
	for i := range sw2RetryTries {
		if err := fn(); err != nil {
			last = err
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return err
			}
			if i+1 < sw2RetryTries {
				timer := time.NewTimer(sw2RetryBackff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
			continue
		}
		return nil
	}
	return last
}

// runSwitch2Session runs the Switch 2 Pro Controller ATT handshake and streams
// live input notifications into gamepad until disconnect or context cancellation.
func runSwitch2Session(
	ctx context.Context,
	conn switch2Conn,
	gamepad switch2Gamepad,
	opts switch2SessionOptions,
	onReady func(),
) error {
	sessCtx, sessCancel := context.WithCancel(ctx)
	uinputErrCh := make(chan error, 1)
	client := newSwitch2ATTClient(conn)
	leftCal := defaultSwitch2StickCalib()
	rightCal := defaultSwitch2StickCalib()
	handles := defaultSwitch2Handles()

	client.onNotify = func(handle uint16, value []byte) {
		switch handle {
		case handles.cmdResp:
			client.deliverCmdResp(value)
		case handles.input:
			rep, ok := parseSwitch2InputReport(value)
			if !ok {
				return
			}
			lx, ly := leftCal.apply(rep.LeftX, rep.LeftY)
			rx, ry := rightCal.apply(rep.RightX, rep.RightY)
			if err := gamepad.Update(rep, lx, ly, rx, ry); err != nil {
				log.Printf("bluetooth: switch2 %s uinput write: %v", opts.Address, err)
				select {
				case uinputErrCh <- err:
				default:
				}
				sessCancel()
			}
		}
	}

	client.start(sessCtx)
	defer func() {
		sessCancel()
		_ = client.close()
		<-client.doneCh
		_ = gamepad.ReleaseAll()
		_ = gamepad.Close()
	}()

	_ = client.exchangeMTU(sessCtx, sw2ClientMTU)
	handles = client.discoverHandles(sessCtx)

	if err := runWithSwitch2Retry(sessCtx, func() error {
		return client.subscribe(sessCtx, handles.cmdRespCCCD)
	}); err != nil {
		return fmt.Errorf("enable command responses: %w", err)
	}

	_, _ = runReadInfo(sessCtx, client, handles.cmdWrite)
	leftCal, rightCal = readSwitch2Sticks(sessCtx, client, handles.cmdWrite)

	if opts.Bond && opts.AdapterMAC != "" {
		if err := bondSwitch2(sessCtx, client, handles.cmdWrite, opts.AdapterMAC); err != nil {
			return fmt.Errorf("switch2 OOB bond: %w", err)
		}
	}

	ledPayload := [4]byte{switch2PlayerLEDPattern(opts.Player)}
	if err := runWithSwitch2Retry(sessCtx, func() error {
		_, err := client.writeCommand(sessCtx, handles.cmdWrite, switch2CmdLEDs, switch2SubLEDsSetPlayer, ledPayload[:])
		return err
	}); err != nil {
		return fmt.Errorf("set switch2 player LEDs: %w", err)
	}

	featPayload := [4]byte{0x03}
	if err := runWithSwitch2Retry(sessCtx, func() error {
		if _, err := client.writeCommand(sessCtx, handles.cmdWrite, switch2CmdFeature, switch2SubFeatureInit, featPayload[:]); err != nil {
			return err
		}
		_, err := client.writeCommand(sessCtx, handles.cmdWrite, switch2CmdFeature, switch2SubFeatureEnable, featPayload[:])
		return err
	}); err != nil {
		return fmt.Errorf("enable switch2 features: %w", err)
	}

	if err := runWithSwitch2Retry(sessCtx, func() error {
		return client.subscribe(sessCtx, handles.inputCCCD)
	}); err != nil {
		return fmt.Errorf("enable switch2 input reports: %w", err)
	}

	select {
	case err := <-uinputErrCh:
		return fmt.Errorf("uinput write: %w", err)
	default:
	}

	if onReady != nil {
		onReady()
	}

	select {
	case err := <-uinputErrCh:
		return fmt.Errorf("uinput write: %w", err)
	case <-client.doneCh:
		select {
		case err := <-uinputErrCh:
			return fmt.Errorf("uinput write: %w", err)
		default:
		}
		return nil
	case <-sessCtx.Done():
		select {
		case err := <-uinputErrCh:
			return fmt.Errorf("uinput write: %w", err)
		default:
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return sessCtx.Err()
	}
}

func runReadInfo(ctx context.Context, client *switch2ATTClient, cmdWrite uint16) ([]byte, error) {
	return client.readMemory(ctx, cmdWrite, 0x40, switch2AddrControllerInfo)
}

func readSwitch2Sticks(ctx context.Context, client *switch2ATTClient, cmdWrite uint16) (switch2StickCalib, switch2StickCalib) {
	readOne := func(userAddr, factoryAddr uint32) switch2StickCalib {
		if data, err := client.readMemory(ctx, cmdWrite, 0x0b, userAddr); err == nil {
			if cal, ok := parseSwitch2StickCalib(data); ok {
				return cal
			}
		}
		if data, err := client.readMemory(ctx, cmdWrite, 0x0b, factoryAddr); err == nil {
			if cal, ok := parseSwitch2StickCalib(data); ok {
				return cal
			}
		}
		return defaultSwitch2StickCalib()
	}
	return readOne(switch2AddrCalibUserLeft, switch2AddrCalibFactoryLeft),
		readOne(switch2AddrCalibUserRight, switch2AddrCalibFactoryRight)
}

func bondSwitch2(ctx context.Context, client *switch2ATTClient, cmdWrite uint16, adapterMAC string) error {
	macLE, err := macToLEBytes(adapterMAC)
	if err != nil {
		return err
	}
	var setMAC [14]byte
	setMAC[0] = 0x00
	setMAC[1] = 0x02
	copy(setMAC[2:8], macLE[:])
	copy(setMAC[8:14], macLE[:])

	steps := []struct {
		sub  byte
		data []byte
	}{
		{switch2SubPairSetMAC, setMAC[:]},
		{switch2SubPairLTK1, switch2PairLTK1},
		{switch2SubPairLTK2, switch2PairLTK2},
		{switch2SubPairFinish, []byte{0x00}},
	}
	for _, step := range steps {
		if _, err := client.writeCommand(ctx, cmdWrite, switch2CmdPair, step.sub, step.data); err != nil {
			return err
		}
	}
	return nil
}
