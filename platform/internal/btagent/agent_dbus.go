package btagent

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type bus struct {
	r      *bufio.Reader
	w      io.Writer
	wmu    sync.Mutex
	mu     sync.Mutex
	next   uint32
	wait   map[uint32]chan *Message
	queue  []*Message
	kick   chan struct{}
	done   chan struct{}
	err    error
	once   sync.Once
	onCall func(*Message)
}

func newBus(r *bufio.Reader, w io.Writer) *bus {
	return &bus{
		r:    r,
		w:    w,
		wait: map[uint32]chan *Message{},
		kick: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

func (b *bus) fail(err error) {
	b.once.Do(func() {
		b.mu.Lock()
		b.err = err
		b.mu.Unlock()
		close(b.done)
	})
}

func (b *bus) readLoop() {
	for {
		msg, err := readMessage(b.r)
		if err != nil {
			b.fail(err)
			return
		}
		switch msg.Type {
		case msgMethodReturn, msgError:
			b.mu.Lock()
			ch := b.wait[msg.ReplySerial]
			delete(b.wait, msg.ReplySerial)
			b.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		case msgSignal:
			b.mu.Lock()
			b.queue = append(b.queue, msg)
			b.mu.Unlock()
			select {
			case b.kick <- struct{}{}:
			default:
			}
		case msgMethodCall:
			if b.onCall != nil {
				b.onCall(msg)
			}
		}
	}
}

func (b *bus) call(ctx context.Context, msg *Message, body []byte) (*Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch := make(chan *Message, 1)
	b.mu.Lock()
	b.next++
	if b.next == 0 {
		b.next = 1
	}
	msg.Serial = b.next
	b.wait[msg.Serial] = ch
	serial := msg.Serial
	b.mu.Unlock()
	b.wmu.Lock()
	err := writeMessage(b.w, msg, body)
	b.wmu.Unlock()
	if err != nil {
		b.fail(err)
		return nil, err
	}
	select {
	case reply := <-ch:
		return reply, nil
	case <-ctx.Done():
		b.mu.Lock()
		delete(b.wait, serial)
		b.mu.Unlock()
		return nil, ctx.Err()
	case <-b.done:
		// readLoop may deliver the final reply and then observe EOF. In that
		// case both ch and done are ready, and select can choose done even
		// though the reply was already received.
		select {
		case reply := <-ch:
			return reply, nil
		default:
		}
		b.mu.Lock()
		err = b.err
		b.mu.Unlock()
		if err == nil {
			err = io.ErrClosedPipe
		}
		return nil, err
	}
}

func (b *bus) send(msg *Message, body []byte) error {
	b.mu.Lock()
	b.next++
	if b.next == 0 {
		b.next = 1
	}
	msg.Serial = b.next
	b.mu.Unlock()
	b.wmu.Lock()
	defer b.wmu.Unlock()
	return writeMessage(b.w, msg, body)
}

func (b *bus) drain() []*Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.queue
	b.queue = nil
	return out
}

func handshake(raw io.ReadWriteCloser) (*bus, error) {
	if d, ok := raw.(interface{ SetDeadline(time.Time) error }); ok {
		_ = d.SetDeadline(time.Now().Add(10 * time.Second))
		defer func() { _ = d.SetDeadline(time.Time{}) }()
	}
	r := bufio.NewReader(raw)
	token := hex.EncodeToString([]byte(strconv.Itoa(os.Getuid())))
	if _, err := io.WriteString(raw, "\x00AUTH EXTERNAL "+token+"\r\n"); err != nil {
		return nil, err
	}
	line, err := readLine(r)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "OK") {
		return nil, fmt.Errorf("dbus auth: %s", line)
	}
	if _, err := io.WriteString(raw, "BEGIN\r\n"); err != nil {
		return nil, err
	}
	return newBus(r, raw), nil
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (a *agent) call(ctx context.Context, dest, path, iface, member, sig string, body []byte, timeout time.Duration) (*Message, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	msg := &Message{Type: msgMethodCall, Dest: dest, Path: path, Iface: iface, Member: member, Signature: sig}
	reply, err := a.bus.call(ctx, msg, body)
	if err != nil {
		return nil, err
	}
	if reply.Type == msgError {
		message := ""
		d := &decoder{b: reply.Body}
		if value, rest, decodeErr := d.readComplete("s"); decodeErr == nil && rest == "" {
			message, _ = value.(string)
		}
		return nil, &dbusError{Name: reply.ErrorName, Message: message}
	}
	if reply.Type != msgMethodReturn {
		return nil, fmt.Errorf("dbus %s: unexpected reply type %d", member, reply.Type)
	}
	return reply, nil
}

func (a *agent) callVoid(ctx context.Context, dest, path, iface, member, sig string, body []byte, timeout time.Duration) error {
	_, err := a.call(ctx, dest, path, iface, member, sig, body, timeout)
	return err
}

func (a *agent) handleCall(call *Message) {
	if call.Flags&flagNoReply != 0 {
		return
	}
	sig, body, errName := a.dispatch(call)
	reply := &Message{Type: msgMethodReturn, ReplySerial: call.Serial, Dest: call.Sender, Signature: sig}
	if errName != "" {
		reply.Type = msgError
		reply.ErrorName = errName
		reply.Signature = "s"
		e := &encoder{}
		e.str("rejected")
		body = e.buf
	}
	if err := a.bus.send(reply, body); err != nil {
		a.bus.fail(err)
	}
}

func (a *agent) dispatch(call *Message) (string, []byte, string) {
	switch call.Member {
	case "Release", "Cancel":
		if a.clearPasskey("") {
			a.publishSnapshot()
		}
		return "", nil, ""
	case "DisplayPinCode":
		path, pincode, err := bodyDisplayPinCodeArgs(call.Body)
		pincode = strings.TrimSpace(pincode)
		if err != nil || !a.attempts.Has(path) || !validDisplayPinCode(pincode) {
			return "", nil, "org.bluez.Error.Rejected"
		}
		a.passkeyDevice = path
		a.pairingPasskey = pincode
		a.publishSnapshot()
		return "", nil, ""
	case "DisplayPasskey":
		path, passkey, _, err := bodyDisplayPasskeyArgs(call.Body)
		if err != nil || !a.attempts.Has(path) || passkey > 999999 {
			return "", nil, "org.bluez.Error.Rejected"
		}
		a.passkeyDevice = path
		a.pairingPasskey = fmt.Sprintf("%06d", passkey)
		a.publishSnapshot()
		return "", nil, ""
	case "RequestPinCode":
		path, err := bodyObject(call.Body)
		if err != nil || !a.attempts.Has(path) {
			return "", nil, "org.bluez.Error.Rejected"
		}
		// Legacy gamepads commonly use this fixed PIN. The callback is only
		// reachable during an in-flight gamepad pairing attempt.
		return "s", bodyString("0000"), ""
	case "RequestPasskey":
		path, err := bodyObject(call.Body)
		if err != nil || !a.attempts.Has(path) {
			return "", nil, "org.bluez.Error.Rejected"
		}
		// DisplayOnly agents cannot enter an arbitrary passkey.
		return "", nil, "org.bluez.Error.Rejected"
	case "RequestConfirmation":
		// A DisplayOnly agent cannot compare or confirm a passkey. Just
		// Works pairing does not require this callback.
		log.Printf("bluetooth: rejecting passkey confirmation; DisplayOnly cannot verify passkeys")
		return "", nil, "org.bluez.Error.Rejected"
	case "RequestAuthorization":
		path, err := bodyObject(call.Body)
		if err != nil || !a.attempts.Has(path) {
			return "", nil, "org.bluez.Error.Rejected"
		}
		// attempts.Start admits only policy-approved input devices, and Has requires
		// an in-flight Pair attempt. This is the Just Works authorization path.
		return "", nil, ""
	case "AuthorizeService":
		path, uuid, err := bodyPathUUID(call.Body)
		if err != nil || !a.attempts.HasServiceAuthorization(path) || !oneControllerUUID(uuid) {
			return "", nil, "org.bluez.Error.Rejected"
		}
		return "", nil, ""
	default:
		return "", nil, "org.freedesktop.DBus.Error.UnknownMethod"
	}
}

func bodyPath(path string) []byte {
	e := &encoder{}
	e.str(path)
	return e.buf
}

func bodyPathString(path, value string) []byte {
	e := &encoder{}
	e.str(path)
	e.str(value)
	return e.buf
}

func bodyString(value string) []byte {
	e := &encoder{}
	e.str(value)
	return e.buf
}

func bodyProp(iface, name, kind string, flag bool, n uint32) []byte {
	e := &encoder{}
	e.str(iface)
	e.str(name)
	e.sig(kind)
	switch kind {
	case "b":
		e.boolean(flag)
	case "u":
		e.u32(n)
	}
	return e.buf
}

func bodyObject(body []byte) (string, error) {
	d := &decoder{b: body}
	v, rest, err := d.readComplete("o")
	if err != nil || rest != "" {
		return "", errors.New("missing object path")
	}
	s, _ := v.(string)
	if s == "" {
		return "", errors.New("missing object path")
	}
	return s, nil
}

func bodyPathUUID(body []byte) (string, string, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("os")
	if err != nil || len(vals) != 2 {
		return "", "", errors.New("missing service uuid")
	}
	path, _ := vals[0].(string)
	uuid, _ := vals[1].(string)
	if path == "" || uuid == "" {
		return "", "", errors.New("missing service uuid")
	}
	return path, uuid, nil
}

func bodyDisplayPasskeyArgs(body []byte) (string, uint32, uint16, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("ouq")
	if err != nil || len(vals) != 3 || d.i != len(d.b) {
		return "", 0, 0, errors.New("invalid DisplayPasskey arguments")
	}
	path, _ := vals[0].(string)
	passkey, _ := vals[1].(uint32)
	entered, _ := vals[2].(uint16)
	if path == "" {
		return "", 0, 0, errors.New("missing object path")
	}
	return path, passkey, entered, nil
}

func bodyDisplayPinCodeArgs(body []byte) (string, string, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("os")
	if err != nil || len(vals) != 2 || d.i != len(d.b) {
		return "", "", errors.New("invalid DisplayPinCode arguments")
	}
	path, _ := vals[0].(string)
	pincode, _ := vals[1].(string)
	if path == "" {
		return "", "", errors.New("missing object path")
	}
	return path, pincode, nil
}

func validDisplayPinCode(pin string) bool {
	if len(pin) == 0 || len(pin) > 16 {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < 0x20 || pin[i] > 0x7e {
			return false
		}
	}
	return true
}

func decodeObjects(body []byte) (map[string]devInfo, map[string]adapterInfo, error) {
	d := &decoder{b: body}
	v, rest, err := d.readComplete("a{oa{sa{sv}}}")
	if err != nil || rest != "" {
		if err == nil {
			err = errors.New("trailing managed objects")
		}
		return nil, nil, err
	}
	entries, ok := v.([]any)
	if !ok {
		return nil, nil, errors.New("managed objects")
	}
	devices := map[string]devInfo{}
	adapters := map[string]adapterInfo{}
	for _, ent := range entries {
		pair, ok := ent.([]any)
		if !ok || len(pair) != 2 {
			return nil, nil, errors.New("managed object entry")
		}
		objPath, ok := pair[0].(string)
		if !ok {
			return nil, nil, errors.New("managed object path")
		}
		ifaces, err := ifaceMap(pair[1])
		if err != nil {
			return nil, nil, err
		}
		if props, ok := ifaces[adapterIface]; ok {
			info := adapterInfo{Path: objPath}
			applyAdapterProps(&info, props)
			adapters[objPath] = info
		}
		if props, ok := ifaces[deviceIface]; ok {
			dev := devInfo{Path: objPath}
			applyProps(&dev, props)
			devices[objPath] = dev
		}
	}
	return devices, adapters, nil
}

func decodeAdded(body []byte) (string, map[string]map[string]any, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("oa{sa{sv}}")
	if err != nil || len(vals) != 2 {
		if err == nil {
			err = errors.New("InterfacesAdded")
		}
		return "", nil, err
	}
	path, ok := vals[0].(string)
	if !ok {
		return "", nil, errors.New("InterfacesAdded path")
	}
	ifaces, err := ifaceMap(vals[1])
	if err != nil {
		return "", nil, err
	}
	return path, ifaces, nil
}

func decodeRemoved(body []byte) (string, []string, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("oas")
	if err != nil || len(vals) != 2 {
		return "", nil, errors.New("InterfacesRemoved")
	}
	path, ok := vals[0].(string)
	if !ok {
		return "", nil, errors.New("InterfacesRemoved path")
	}
	list, ok := vals[1].([]any)
	if !ok {
		return "", nil, errors.New("InterfacesRemoved interfaces")
	}
	var names []string
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return "", nil, errors.New("InterfacesRemoved name")
		}
		names = append(names, s)
	}
	return path, names, nil
}

func decodeChanged(body []byte) (string, map[string]any, error) {
	d := &decoder{b: body}
	vals, err := d.readSig("sa{sv}as")
	if err != nil || len(vals) < 2 {
		return "", nil, errors.New("PropertiesChanged")
	}
	iface, ok := vals[0].(string)
	if !ok {
		return "", nil, errors.New("PropertiesChanged interface")
	}
	props, err := propMap(vals[1])
	if err != nil {
		return "", nil, err
	}
	return iface, props, nil
}

func decodeNameOwnerChanged(body []byte) (string, string, string, error) {
	d := &decoder{b: body}
	values, err := d.readSig("sss")
	if err != nil || len(values) != 3 {
		return "", "", "", errors.New("NameOwnerChanged")
	}
	name, nameOK := values[0].(string)
	oldOwner, oldOK := values[1].(string)
	newOwner, newOK := values[2].(string)
	if !nameOK || !oldOK || !newOK || name == "" {
		return "", "", "", errors.New("NameOwnerChanged fields")
	}
	return name, oldOwner, newOwner, nil
}

func ifaceMap(v any) (map[string]map[string]any, error) {
	entries, ok := v.([]any)
	if !ok {
		return nil, errors.New("dbus interfaces")
	}
	out := map[string]map[string]any{}
	for _, ent := range entries {
		pair, ok := ent.([]any)
		if !ok || len(pair) != 2 {
			return nil, errors.New("dbus interface entry")
		}
		name, ok := pair[0].(string)
		if !ok {
			return nil, errors.New("dbus interface name")
		}
		props, err := propMap(pair[1])
		if err != nil {
			return nil, err
		}
		out[name] = props
	}
	return out, nil
}

func propMap(v any) (map[string]any, error) {
	entries, ok := v.([]any)
	if !ok {
		return nil, errors.New("dbus properties")
	}
	out := map[string]any{}
	for _, ent := range entries {
		pair, ok := ent.([]any)
		if !ok || len(pair) != 2 {
			return nil, errors.New("dbus property entry")
		}
		name, ok := pair[0].(string)
		if !ok {
			return nil, errors.New("dbus property name")
		}
		out[name] = pair[1]
	}
	return out, nil
}

func applyProps(dev *devInfo, props map[string]any) {
	if s, ok := props["Address"].(string); ok && s != "" {
		dev.Address = strings.ToUpper(s)
	}
	if s, ok := props["AddressType"].(string); ok && s != "" {
		dev.AddressType = strings.ToLower(strings.TrimSpace(s))
	}
	if s, ok := props["Name"].(string); ok {
		dev.Name = s
	}
	if s, ok := props["Alias"].(string); ok && s != "" {
		dev.Name = s
	}
	if u, ok := props["Class"].(uint32); ok {
		dev.Class = u
	}
	if u, ok := props["Appearance"].(uint16); ok {
		dev.Appearance = u
	}
	if s, ok := props["Modalias"].(string); ok {
		dev.Modalias = s
	}
	if manu, ok := parseManufacturerDataProp(props["ManufacturerData"]); ok {
		dev.ManufacturerData = manu
	}
	if b, ok := props["Paired"].(bool); ok {
		dev.Paired = b
	}
	if b, ok := props["Connected"].(bool); ok {
		dev.Connected = b
	}
	if b, ok := props["Trusted"].(bool); ok {
		dev.Trusted = b
	}
	if list, ok := props["UUIDs"].([]any); ok {
		dev.UUIDs = nil
		for _, item := range list {
			if s, ok := item.(string); ok {
				dev.UUIDs = append(dev.UUIDs, s)
			}
		}
	}
}

func parseManufacturerDataProp(raw any) (map[uint16][]byte, bool) {
	if raw == nil {
		return nil, false
	}
	if ready, ok := raw.(map[uint16][]byte); ok {
		out := make(map[uint16][]byte, len(ready))
		for id, payload := range ready {
			out[id] = append([]byte(nil), payload...)
		}
		return out, true
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make(map[uint16][]byte, len(entries))
	for _, entry := range entries {
		pair, ok := entry.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		id, ok := pair[0].(uint16)
		if !ok {
			continue
		}
		switch payload := pair[1].(type) {
		case []byte:
			out[id] = append([]byte(nil), payload...)
		case []any:
			buf := make([]byte, 0, len(payload))
			valid := true
			for _, elem := range payload {
				b, ok := elem.(byte)
				if !ok {
					valid = false
					break
				}
				buf = append(buf, b)
			}
			if valid {
				out[id] = buf
			}
		}
	}
	return out, true
}

func deviceAddress(dev devInfo) string {
	if addr := strings.ToUpper(strings.TrimSpace(dev.Address)); addr != "" {
		return addr
	}
	base := path.Base(dev.Path)
	raw, ok := strings.CutPrefix(base, "dev_")
	if !ok {
		return ""
	}
	parts := strings.Split(raw, "_")
	if len(parts) != 6 {
		return ""
	}
	return strings.ToUpper(strings.Join(parts, ":"))
}
