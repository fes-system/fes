package btagent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tempSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "btagent-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func TestRunRecoversStaleBondReconnectsWithoutRePairAndRestoresAfterBlueZRestart(t *testing.T) {
	client, server := net.Pipe()
	sock := tempSocketPath(t)
	ctrl, err := ListenControl(sock)
	if err != nil {
		t.Fatalf("ListenControl: %v", err)
	}
	defer ctrl.Close()

	errc := make(chan error, 1)
	go func() { errc <- fakeBlueZ(server, ctrl) }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runErr := RunWithControl(ctx, client, ctrl)
	peerErr := <-errc
	if peerErr != nil {
		t.Fatal(peerErr)
	}
	if runErr == nil {
		t.Fatal("expected the closed bus to end the agent")
	}
}

func devicePropsBody(properties ...fixtureProp) []byte {
	e := &encoder{}
	e.str(deviceIface)
	e.array(8, func() {
		for _, prop := range properties {
			e.pad(8)
			e.str(prop.name)
			e.sig(prop.sig)
			prop.write(e)
		}
	})
	e.array(4, func() {})
	return e.buf
}

func writeDeviceProperties(conn net.Conn, serial uint32, devicePath string, properties ...fixtureProp) error {
	return writeMessage(conn, &Message{Type: msgSignal, Serial: serial, Path: devicePath, Iface: propsIface, Member: "PropertiesChanged", Signature: "sa{sv}as"}, devicePropsBody(properties...))
}

func TestAdapterNeedsSetupOnlyForUndesiredProperties(t *testing.T) {
	for name, props := range map[string]map[string]any{
		"desired powered":      {"Powered": true},
		"desired pairable":     {"Pairable": false},
		"desired discoverable": {"Discoverable": false},
		"discovering":          {"Discovering": true},
		"unrelated property":   {"Alias": "Controller adapter"},
		"powered off":          {"Powered": false},
		"pairable":             {"Pairable": true},
		"discoverable":         {"Discoverable": true},
		"discovery stopped":    {"Discovering": false},
	} {
		wantPairing := name == "powered off" || name == "pairable" || name == "discoverable" || name == "discovery stopped"
		if got := adapterNeedsSetup(props, true); got != wantPairing {
			t.Errorf("%s (pairingActive=true): adapterNeedsSetup() = %v, want %v", name, got, wantPairing)
		}
		wantIdle := name == "powered off" || name == "pairable" || name == "discoverable" || name == "discovering"
		if got := adapterNeedsSetup(props, false); got != wantIdle {
			t.Errorf("%s (pairingActive=false): adapterNeedsSetup() = %v, want %v", name, got, wantIdle)
		}
	}
}

func TestBlueZOwnerChangeIsIdempotent(t *testing.T) {
	a := &agent{
		bluezOwner:         ":1.2",
		registeredOwner:    ":1.2",
		adapters:           map[string]adapterInfo{"/org/bluez/hci0": {Path: "/org/bluez/hci0"}},
		configuredAdapters: map[string]struct{}{"/org/bluez/hci0": {}},
	}
	msg := &Message{Member: "NameOwnerChanged", Body: bodyNameOwnerChanged(bluezDest, ":1.1", ":1.2")}
	if err := a.onSignal(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if a.bluezOwner != ":1.2" || a.registeredOwner != ":1.2" {
		t.Fatalf("duplicate owner signal changed registration state: owner %q registered %q", a.bluezOwner, a.registeredOwner)
	}
	if _, ok := a.configuredAdapters["/org/bluez/hci0"]; !ok {
		t.Fatal("duplicate owner signal cleared adapter setup")
	}
}

func TestAuthorizeServiceDuringPairedControllerConnect(t *testing.T) {
	path := gamepadPath
	pad := devInfo{Path: path, Paired: true, Class: 0x508}
	if decide(pad) != actionConnect {
		t.Fatal("paired controller did not select connect")
	}
	attempts := newAttempts()
	if !attempts.Start(pad, time.Unix(1_700_000_000, 0), actionConnect) {
		t.Fatal("paired controller connect did not start")
	}
	a := &agent{attempts: attempts}
	for _, uuid := range []string{hidUUID, hogUUID} {
		_, _, errName := a.dispatch(&Message{Member: "AuthorizeService", Body: bodyPathString(path, uuid)})
		if errName != "" {
			t.Errorf("AuthorizeService rejected %s during connect: %s", uuid, errName)
		}
	}
	if _, _, errName := a.dispatch(&Message{Member: "AuthorizeService", Body: bodyPathString(path, "0000110b-0000-1000-8000-00805f9b34fb")}); errName == "" {
		t.Fatal("audio service authorized during connect")
	}
	for _, callback := range []struct {
		member string
		body   []byte
	}{
		{"RequestPinCode", bodyPath(path)},
		{"RequestPasskey", bodyPath(path)},
		{"RequestConfirmation", bodyConfirmPasskey(path, 654321)},
		{"DisplayPasskey", bodyDisplayPasskey(path)},
		{"RequestAuthorization", bodyPath(path)},
	} {
		if _, _, errName := a.dispatch(&Message{Member: callback.member, Body: callback.body}); errName == "" {
			t.Errorf("%s accepted during connect", callback.member)
		}
	}
}

func TestPairingCallbacksMatchDisplayOnly(t *testing.T) {
	path := gamepadPath
	pad := devInfo{Path: path, Class: 0x508}
	attempts := newAttempts()
	if !attempts.Start(pad, time.Unix(1_700_000_000, 0), actionPair) {
		t.Fatal("gamepad pairing did not start")
	}
	now := time.Unix(1_700_000_000, 0)
	a := &agent{
		attempts:           attempts,
		now:                func() time.Time { return now },
		pairingUntil:       now.Add(30 * time.Second),
		cachedPairingUntil: now.Add(30 * time.Second),
	}
	for _, passkey := range []uint32{0, 654321} {
		if _, _, errName := a.dispatch(&Message{Member: "RequestConfirmation", Body: bodyConfirmPasskey(path, passkey)}); errName != "org.bluez.Error.Rejected" {
			t.Errorf("RequestConfirmation error = %q for passkey %d, want org.bluez.Error.Rejected", errName, passkey)
		}
	}
	if _, _, errName := a.dispatch(&Message{Member: "RequestAuthorization", Body: bodyPath(path)}); errName != "" {
		t.Fatalf("Just Works gamepad authorization rejected during Pair: %s", errName)
	}
	sig, pinBody, errName := a.dispatch(&Message{Member: "RequestPinCode", Body: bodyPath(path)})
	if errName != "" || sig != "s" {
		t.Fatalf("legacy gamepad PIN request: signature=%q error=%q", sig, errName)
	}
	pinDecoder := &decoder{b: pinBody}
	pin, rest, err := pinDecoder.readComplete("s")
	if err != nil || rest != "" || pin != "0000" {
		t.Fatalf("legacy gamepad PIN = %v (rest %q, err %v), want 0000", pin, rest, err)
	}
	if _, _, errName := a.dispatch(&Message{Member: "RequestPasskey", Body: bodyPath(path)}); errName == "" {
		t.Errorf("RequestPasskey accepted by a DisplayOnly agent")
	}
	if _, _, errName := a.dispatch(&Message{Member: "DisplayPasskey", Body: bodyDisplayPasskeyValue(path, 1000000)}); errName != "org.bluez.Error.Rejected" {
		t.Fatalf("out-of-range DisplayPasskey error = %q, want org.bluez.Error.Rejected", errName)
	}
	if _, _, errName := a.dispatch(&Message{Member: "DisplayPasskey", Body: bodyDisplayPasskeyValue(path, 42719)}); errName != "" {
		t.Fatalf("valid DisplayPasskey rejected: %s", errName)
	}
	if got := a.snapshot().PairingPasskey; got != "042719" {
		t.Fatalf("PairingPasskey = %q, want 042719", got)
	}
	if _, _, errName := a.dispatch(&Message{Member: "DisplayPinCode", Body: bodyPathString(path, "bad\x01pin")}); errName != "org.bluez.Error.Rejected" {
		t.Fatalf("control-char DisplayPinCode error = %q, want org.bluez.Error.Rejected", errName)
	}
	if _, _, errName := a.dispatch(&Message{Member: "DisplayPinCode", Body: bodyPathString(path, "1234")}); errName != "" {
		t.Fatalf("valid DisplayPinCode rejected: %s", errName)
	}
	if got := a.snapshot().PairingPasskey; got != "1234" {
		t.Fatalf("PairingPasskey after DisplayPinCode = %q, want 1234", got)
	}
	if _, _, errName := a.dispatch(&Message{Member: "Cancel"}); errName != "" {
		t.Fatalf("Cancel rejected: %s", errName)
	}
	if got := a.snapshot().PairingPasskey; got != "" {
		t.Fatalf("PairingPasskey after Cancel = %q, want empty", got)
	}
	for _, dev := range []devInfo{
		{Path: phonePath, Class: 0x200},
		{Path: "/org/bluez/hci0/dev_12_34_56_78_90_AB", UUIDs: []string{hidUUID}, Modalias: "usb:v045Ep0001d0001"},
	} {
		if attempts.Start(dev, time.Unix(1_700_000_000, 0), actionPair) {
			t.Fatalf("non-gamepad %s started pairing", dev.Path)
		}
		if _, _, errName := a.dispatch(&Message{Member: "RequestConfirmation", Body: bodyConfirm(dev.Path)}); errName == "" {
			t.Errorf("RequestConfirmation accepted non-gamepad %s", dev.Path)
		}
		if _, _, errName := a.dispatch(&Message{Member: "RequestAuthorization", Body: bodyPath(dev.Path)}); errName != "org.bluez.Error.Rejected" {
			t.Errorf("RequestAuthorization error = %q for non-gamepad %s, want org.bluez.Error.Rejected", errName, dev.Path)
		}
	}
	attempts.Finish(path, false, time.Unix(1_700_000_001, 0))
	if _, _, errName := a.dispatch(&Message{Member: "RequestAuthorization", Body: bodyPath(path)}); errName != "org.bluez.Error.Rejected" {
		t.Errorf("RequestAuthorization error = %q after Pair finished, want org.bluez.Error.Rejected", errName)
	}
}

func TestRequestConfirmationRejectionIsLogged(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	a := &agent{attempts: newAttempts()}
	if _, _, errName := a.dispatch(&Message{Member: "RequestConfirmation", Body: bodyConfirmPasskey(gamepadPath, 654321)}); errName != "org.bluez.Error.Rejected" {
		t.Fatalf("RequestConfirmation error = %q, want org.bluez.Error.Rejected", errName)
	}
	if !strings.Contains(output.String(), "rejecting passkey confirmation") {
		t.Fatalf("RequestConfirmation rejection was not logged: %q", output.String())
	}
}

func TestStaleBondErrorClassificationAndRemovalBound(t *testing.T) {
	for _, err := range []error{
		&dbusError{Name: "org.bluez.Error.Failed", Message: "Key missing"},
		&dbusError{Name: "org.bluez.Error.Failed", Message: "br-connection-key-missing"},
		&dbusError{Name: "org.bluez.Error.AuthenticationFailed", Message: "stored key missing"},
	} {
		if !isStaleBondError(err) {
			t.Errorf("stale bond error not recognized: %v", err)
		}
	}
	for _, err := range []error{
		nil,
		&dbusError{Name: "org.bluez.Error.AuthenticationFailed"},
		&dbusError{Name: "org.bluez.Error.AuthenticationRejected"},
		&dbusError{Name: "org.bluez.Error.Failed", Message: "authentication failed"},
		errors.New("key-missing"),
	} {
		if isStaleBondError(err) {
			t.Errorf("ordinary connection error treated as stale bond: %v", err)
		}
	}

	a := &agent{}
	if !a.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("first stale bond removal was not claimed")
	}
	if a.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("stale bond removal was claimed twice")
	}
	a.releaseStaleBondRemoval(gamepadPath) // failed RemoveDevice can be retried
	if !a.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("failed RemoveDevice did not release its claim")
	}
	a.releaseStaleBondRemoval(gamepadPath)
	if !a.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("second bounded removal retry was not claimed")
	}
	a.releaseStaleBondRemoval(gamepadPath)
	if a.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("stale-bond removal exceeded its cumulative attempt cap")
	}

	freshBond := &agent{}
	if !freshBond.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("fresh-bond test could not claim initial removal")
	}
	freshBond.resetStaleBondRemoval(gamepadPath)
	if !freshBond.claimStaleBondRemoval(gamepadPath) {
		t.Fatal("successful re-pair did not clear the current-bond claim")
	}
}

func TestPairTimeoutCancelsBeforeRestoringPairability(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cancelFails bool
	}{
		{name: "restore after cancellation"},
		{name: "leave bondable if cancellation is uncertain", cancelFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			t.Cleanup(func() { client.Close() })
			a := &agent{bus: newBus(bufio.NewReader(client), client)}
			go a.bus.readLoop()

			peerErr := make(chan error, 1)
			go func() { peerErr <- fakePairTimeoutBlueZ(server, tc.cancelFails) }()
			res := a.runPairDevice(context.Background(), bluezDest, devInfo{Path: gamepadPath}, 100*time.Millisecond)
			a.applyPairOutcome(res)
			err := res.pairErr
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Pair error = %v, want client timeout", err)
			}
			if tc.cancelFails && !strings.Contains(err.Error(), "cancel pairing before restoring") {
				t.Fatalf("uncertain cancellation was not reported: %v", err)
			}
			_, cleanupPending := a.pendingPairingCancel[gamepadPath]
			if cleanupPending != tc.cancelFails {
				t.Fatalf("pending cancellation = %v, want %v", cleanupPending, tc.cancelFails)
			}
			if err := <-peerErr; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPendingPairingCleanupKeepsPairableUntilCancellationCompletes(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close() })
	a := &agent{
		bus:                  newBus(bufio.NewReader(client), client),
		configuredAdapters:   map[string]struct{}{},
		logged:               map[string]time.Time{},
		pendingPairingCancel: map[string]struct{}{gamepadPath: {}},
	}
	go a.bus.readLoop()
	peerErr := make(chan error, 1)
	go func() { peerErr <- fakePendingPairingCleanupBlueZ(server) }()

	a.configure(context.Background(), "/org/bluez/hci0")
	if !a.adapterHasPendingPairing("/org/bluez/hci0") {
		t.Fatal("adapter lost its pending pairing state during configuration")
	}
	a.retryPendingPairingCleanup()
	if a.adapterHasPendingPairing("/org/bluez/hci0") {
		t.Fatal("pending pairing state remained after BlueZ confirmed it was inactive")
	}
	if _, ok := a.configuredAdapters["/org/bluez/hci0"]; ok {
		t.Fatal("adapter remained configured after pending cleanup changed Pairable")
	}
	if err := <-peerErr; err != nil {
		t.Fatal(err)
	}
}

func TestPendingPairingCancellationBlocksPairAttemptsOnAdapter(t *testing.T) {
	for name, devicePath := range map[string]string{
		"same device":    gamepadPath,
		"another device": "/org/bluez/hci0/dev_12_34_56_78_90_AC",
	} {
		t.Run(name, func(t *testing.T) {
			dev := devInfo{Path: devicePath, Class: 0x508}
			a := &agent{
				attempts:             newAttempts(),
				pendingPairingCancel: map[string]struct{}{gamepadPath: {}},
				pairingUntil:         time.Now().Add(30 * time.Second),
			}

			// No D-Bus call is expected while cancellation and pairability
			// restoration for this adapter are unresolved.
			a.act(context.Background(), dev)
			if !a.attempts.Start(dev, time.Now(), actionPair) {
				t.Fatal("blocked Pair attempt consumed the device attempt slot")
			}
			a.attempts.Finish(dev.Path, false, time.Now())
		})
	}
}

func fakePendingPairingCleanupBlueZ(conn net.Conn) error {
	defer conn.Close()
	r := bufio.NewReader(conn)
	var serial uint32
	readCall := func(member string) (*Message, error) {
		msg, err := readMessage(r)
		if err != nil {
			return nil, err
		}
		if msg.Type != msgMethodCall || msg.Member != member {
			return nil, fmt.Errorf("got %s, want method %s", msg.Member, member)
		}
		return msg, nil
	}
	respond := func(msg *Message, name string, want any) error {
		if msg.Path != "/org/bluez/hci0" || msg.Iface != propsIface || msg.Signature != "ssv" {
			return fmt.Errorf("Set call targeted %s %s", msg.Iface, msg.Path)
		}
		d := &decoder{b: msg.Body}
		values, err := d.readSig("ssv")
		if err != nil || len(values) != 3 || values[0] != adapterIface || values[1] != name || values[2] != want {
			return fmt.Errorf("Set %s = %v (error %v), want %v", name, values, err, want)
		}
		serial++
		return reply(conn, serial, msg.Serial, "", nil)
	}
	powered, err := readCall("Set")
	if err != nil {
		return err
	}
	if err := respond(powered, "Powered", true); err != nil {
		return err
	}
	discoverable, err := readCall("Set")
	if err != nil {
		return err
	}
	if err := respond(discoverable, "Discoverable", false); err != nil {
		return err
	}
	cancel, err := readCall("CancelPairing")
	if err != nil || cancel.Path != gamepadPath || cancel.Iface != deviceIface {
		return fmt.Errorf("CancelPairing call = %#v (error %v)", cancel, err)
	}
	serial++
	if err := replyError(conn, serial, cancel.Serial, "org.bluez.Error.DoesNotExist", "no pairing active"); err != nil {
		return err
	}
	pairable, err := readCall("Set")
	if err != nil {
		return err
	}
	return respond(pairable, "Pairable", false)
}

func fakePairTimeoutBlueZ(conn net.Conn, cancelFails bool) error {
	defer conn.Close()
	r := bufio.NewReader(conn)
	readCall := func(member string) (*Message, error) {
		msg, err := readMessage(r)
		if err != nil {
			return nil, err
		}
		if msg.Type != msgMethodCall || msg.Member != member {
			return nil, fmt.Errorf("got %s, want method %s", msg.Member, member)
		}
		return msg, nil
	}
	decodePairable := func(msg *Message, want bool) error {
		if msg.Path != "/org/bluez/hci0" || msg.Iface != propsIface || msg.Signature != "ssv" {
			return errors.New("adapter Pairable update targeted the wrong property")
		}
		d := &decoder{b: msg.Body}
		values, err := d.readSig("ssv")
		if err != nil || len(values) != 3 || values[0] != adapterIface || values[1] != "Pairable" || values[2] != want {
			return fmt.Errorf("Pairable update = %v (error %v), want %v", values, err, want)
		}
		return nil
	}
	var serial uint32
	replyVoid := func(msg *Message) error {
		serial++
		return reply(conn, serial, msg.Serial, "", nil)
	}
	setOn, err := readCall("Set")
	if err != nil {
		return err
	}
	if err := decodePairable(setOn, true); err != nil {
		return err
	}
	if err := replyVoid(setOn); err != nil {
		return err
	}
	pair, err := readCall("Pair")
	if err != nil || pair.Path != gamepadPath || pair.Iface != deviceIface {
		return fmt.Errorf("Pair call = %#v (error %v)", pair, err)
	}
	// Hold Pair open past the client's deadline. BlueZ can still be pairing
	// until the explicit CancelPairing request arrives.
	cancel, err := readCall("CancelPairing")
	if err != nil || cancel.Path != gamepadPath || cancel.Iface != deviceIface {
		return fmt.Errorf("CancelPairing call = %#v (error %v)", cancel, err)
	}
	if cancelFails {
		serial++
		if err := replyError(conn, serial, cancel.Serial, "org.bluez.Error.Failed", "pairing still active"); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			return err
		}
		if msg, err := readMessage(r); err == nil {
			return fmt.Errorf("sent %s after uncertain CancelPairing", msg.Member)
		} else if timeoutErr, ok := err.(net.Error); !ok || !timeoutErr.Timeout() {
			return fmt.Errorf("waiting for no restore call: %w", err)
		}
		return nil
	}
	serial++
	if err := reply(conn, serial, cancel.Serial, "", nil); err != nil {
		return err
	}
	// Ignore the late response to Pair that can arrive after cancellation; its
	// client-side wait has already expired.
	serial++
	if err := replyError(conn, serial, pair.Serial, "org.bluez.Error.AuthenticationCanceled", "pairing canceled"); err != nil {
		return err
	}
	setOff, err := readCall("Set")
	if err != nil {
		return err
	}
	if err := decodePairable(setOff, false); err != nil {
		return err
	}
	return replyVoid(setOff)
}

func fakeBlueZ(conn net.Conn, ctrl *ControlServer) error {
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
	var serial uint32
	var matches []string
	sawPairable := false
	sawDiscoverable := false
	adapterPairable := false
	var registerCount, startDiscoveryCount int
	var poweredSets, pairableSets, discoverableSets int
	var connectCount, removeDeviceCount, pairCount int
	var pairStoreHint bool
	var pairCompleted bool
	var pairableRestoreFailures int
	var bonded, devicePresent, paired bool
	expectedMatches := []string{
		"type='signal',sender='org.bluez',path='/',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesAdded'",
		"type='signal',sender='org.bluez',path='/',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
		"type='signal',sender='org.bluez',path_namespace='/org/bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
		"type='signal',sender='org.freedesktop.DBus',path='/org/freedesktop/DBus',interface='org.freedesktop.DBus',member='NameOwnerChanged',arg0='org.bluez'",
	}
	next := func() uint32 {
		serial++
		return serial
	}
	callAgent := func(member, sig string, body []byte) (*Message, error) {
		msg := &Message{Type: msgMethodCall, Serial: next(), Path: agentPath, Iface: agentIface, Member: member, Signature: sig}
		if err := writeMessage(conn, msg, body); err != nil {
			return nil, err
		}
		return readMessage(r)
	}
	postStartPairing := func() {
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", ctrl.socketPath)
		}}
		defer tr.CloseIdleConnections()
		resp, err := (&http.Client{Transport: tr, Timeout: 2 * time.Second}).Post("http://fes-bluetooth/pairing/start", "application/json", strings.NewReader(`{"duration_ms":30000}`))
		if err == nil {
			_ = resp.Body.Close()
		}
	}
	for {
		msg, err := readMessage(r)
		if err != nil {
			return err
		}
		if msg.Type != msgMethodCall {
			return errors.New("expected a method call")
		}
		switch msg.Member {
		case "Hello":
			body := &encoder{}
			body.str(":1.1")
			if err := reply(conn, next(), msg.Serial, "s", body.buf); err != nil {
				return err
			}
		case "AddMatch":
			if msg.Dest != dbusDest || msg.Path != dbusPath || msg.Iface != dbusIface || msg.Signature != "s" {
				return errors.New("invalid AddMatch call")
			}
			d := &decoder{b: msg.Body}
			rule, rest, err := d.readComplete("s")
			if err != nil || rest != "" {
				return errors.New("invalid AddMatch rule")
			}
			if len(matches) >= len(expectedMatches) || rule != expectedMatches[len(matches)] {
				return fmt.Errorf("unexpected AddMatch rule %v", rule)
			}
			matches = append(matches, rule.(string))
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
		case "GetNameOwner":
			d := &decoder{b: msg.Body}
			name, rest, err := d.readComplete("s")
			if err != nil || rest != "" || name != bluezDest {
				return errors.New("GetNameOwner did not query org.bluez")
			}
			if err := reply(conn, next(), msg.Serial, "s", bodyString(":1.1")); err != nil {
				return err
			}
		case "RegisterAgent":
			if len(matches) != 4 {
				return errors.New("signal matches were not installed before agent registration")
			}
			d := &decoder{b: msg.Body}
			vals, err := d.readSig("os")
			if err != nil || len(vals) != 2 || vals[0] != agentPath || vals[1] != agentCap {
				return errors.New("agent was not registered as DisplayOnly")
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
			registerCount++
		case "RequestDefaultAgent":
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
		case "Set":
			d := &decoder{b: msg.Body}
			values, err := d.readSig("ssv")
			if err != nil || len(values) != 3 {
				return fmt.Errorf("invalid adapter property Set: signature %q values %v error %v", msg.Signature, values, err)
			}
			switch values[0] {
			case adapterIface:
				switch values[1] {
				case "Powered":
					poweredSets++
					if values[2] != true {
						return errors.New("adapter is not powered")
					}
				case "Pairable":
					pairableSets++
					sawPairable = true
					value, ok := values[2].(bool)
					if !ok {
						return errors.New("adapter Pairable value is not boolean")
					}
					if pairCompleted && !value && pairableRestoreFailures == 0 {
						pairableRestoreFailures++
						if err := replyError(conn, next(), msg.Serial, "org.bluez.Error.Failed", "simulated transient Pairable restore failure"); err != nil {
							return err
						}
						continue
					}
					adapterPairable = value
				case "Discoverable":
					discoverableSets++
					sawDiscoverable = true
					if values[2] != false {
						return errors.New("adapter remains discoverable")
					}
					if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
						return err
					}
					// After idle setup on owner :1.1, announce an existing stale-bonded
					// pad. It must not be called until the pairing window's scan sees
					// it; then Connect fails with Key missing -> RemoveDevice. After
					// BlueZ owner :1.2 takes over,
					// verify setup counts and end cleanly.
					if discoverableSets == 1 && !bonded && !devicePresent {
						signal := &Message{
							Type:      msgSignal,
							Serial:    next(),
							Path:      "/",
							Iface:     objectsIface,
							Member:    "InterfacesAdded",
							Signature: "oa{sa{sv}}",
						}
						bonded, devicePresent, paired = true, true, true
						if err := writeMessage(conn, signal, encodeDeviceAddedState(gamepadPath, true)); err != nil {
							return err
						}
						go postStartPairing()
					} else if discoverableSets == 3 {
						if registerCount != 2 || poweredSets != 3 || pairableSets != 6 || discoverableSets != 3 {
							return fmt.Errorf("BlueZ restart setup counts: register=%d powered=%d pairable=%d discoverable=%d", registerCount, poweredSets, pairableSets, discoverableSets)
						}
						return nil
					}
					continue
				}
			case deviceIface:
				if values[1] == "Trusted" && values[2] != true {
					return errors.New("controller was not trusted")
				}
			default:
				return fmt.Errorf("unexpected property Set interface %v", values[0])
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
		case "StartDiscovery":
			if len(matches) != 4 {
				return errors.New("discovery started before signal matches")
			}
			if !sawPairable || !sawDiscoverable {
				return errors.New("adapter pairing or discoverability was not disabled")
			}
			if adapterPairable {
				return errors.New("adapter remained pairable while idle")
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
			startDiscoveryCount++
			if startDiscoveryCount == 1 {
				if connectCount != 0 {
					return errors.New("paired pad was called before a pairing window opened")
				}
				if err := writeDeviceProperties(conn, next(), gamepadPath, propRSSI(-50)); err != nil {
					return err
				}
			}
		case "StopDiscovery":
			if !pairCompleted {
				return errors.New("pairing window closed before a device had paired")
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
		case "GetManagedObjects":
			body := sampleObjects()
			if err := reply(conn, next(), msg.Serial, "a{oa{sa{sv}}}", body); err != nil {
				return err
			}
		case "Pair":
			if msg.Path != gamepadPath {
				return errors.New("paired " + msg.Path)
			}
			if !devicePresent {
				return errors.New("Pair targeted a temporary device that was removed")
			}
			if bonded {
				return errors.New("agent re-paired an already bonded device")
			}
			if pairCount != 0 {
				return errors.New("agent re-paired a controller whose key was not stored")
			}
			pairCount++
			// The kernel's New Link Key/Long Term Key store_hint is modeled from
			// bondability at key generation time. Pair may look successful while
			// store_hint is false, but that key disappears on disconnect.
			pairStoreHint = adapterPairable
			authorization, err := callAgent("RequestAuthorization", "o", bodyPath(gamepadPath))
			if err != nil {
				return err
			}
			if authorization.Type != msgMethodReturn {
				return errors.New("Just Works gamepad authorization rejected")
			}
			pin, err := callAgent("RequestPinCode", "o", bodyPath(gamepadPath))
			if err != nil {
				return err
			}
			if pin.Type != msgMethodReturn || pin.Signature != "s" {
				return errors.New("legacy gamepad PIN request was rejected")
			}
			pinDecoder := &decoder{b: pin.Body}
			pinValue, rest, err := pinDecoder.readComplete("s")
			if err != nil || rest != "" || pinValue != "0000" {
				return errors.New("legacy gamepad received an unexpected PIN")
			}
			passkey, err := callAgent("RequestPasskey", "o", bodyPath(gamepadPath))
			if err != nil {
				return err
			}
			if passkey.Type != msgError {
				return errors.New("DisplayOnly agent supplied a passkey")
			}
			display, err := callAgent("DisplayPasskey", "ouq", bodyDisplayPasskey(gamepadPath))
			if err != nil {
				return err
			}
			if display.Type != msgMethodReturn {
				return errors.New("DisplayOnly agent rejected a display-passkey request")
			}
			phone, err := callAgent("RequestConfirmation", "ou", bodyConfirm(phonePath))
			if err != nil {
				return err
			}
			if phone.Type != msgError {
				return errors.New("phone confirmation accepted")
			}
			ok, err := callAgent("RequestConfirmation", "ou", bodyConfirmPasskey(gamepadPath, 654321))
			if err != nil {
				return err
			}
			if ok.Type != msgError {
				return errors.New("DisplayOnly agent confirmed a passkey")
			}
			audio, err := callAgent("AuthorizeService", "os", bodyPathString(gamepadPath, "0000110b-0000-1000-8000-00805f9b34fb"))
			if err != nil {
				return err
			}
			if audio.Type != msgError {
				return errors.New("audio service authorized")
			}
			hid, err := callAgent("AuthorizeService", "os", bodyPathString(gamepadPath, hidUUID))
			if err != nil {
				return err
			}
			if hid.Type != msgMethodReturn {
				return errors.New("HID service rejected")
			}
			paired, bonded, pairCompleted = true, pairStoreHint, true
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
		case "RemoveDevice":
			if msg.Path != "/org/bluez/hci0" || msg.Iface != adapterIface || msg.Signature != "o" {
				return errors.New("stale device was not removed through Adapter1.RemoveDevice")
			}
			d := &decoder{b: msg.Body}
			device, rest, err := d.readComplete("o")
			if err != nil || rest != "" || device != gamepadPath {
				return errors.New("RemoveDevice targeted the wrong device")
			}
			removeDeviceCount++
			bonded, devicePresent, paired = false, false, false
			if removeDeviceCount != 1 {
				return errors.New("stale device removed more than once")
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
			removed := &encoder{}
			removed.str(gamepadPath)
			removed.array(4, func() { removed.str(deviceIface) })
			if err := writeMessage(conn, &Message{Type: msgSignal, Serial: next(), Path: "/", Iface: objectsIface, Member: "InterfacesRemoved", Signature: "oas"}, removed.buf); err != nil {
				return err
			}
			devicePresent = true
			paired = false
			if err := writeMessage(conn, &Message{Type: msgSignal, Serial: next(), Path: "/", Iface: objectsIface, Member: "InterfacesAdded", Signature: "oa{sa{sv}}"}, encodeDeviceAddedState(gamepadPath, false)); err != nil {
				return err
			}
		case "Connect":
			if msg.Path != gamepadPath {
				return errors.New("connected " + msg.Path)
			}
			connectCount++
			if connectCount == 1 {
				if err := replyError(conn, next(), msg.Serial, "org.bluez.Error.Failed", "Key missing"); err != nil {
					return err
				}
				continue
			}
			if connectCount == 2 {
				if pairCount != 1 || removeDeviceCount != 1 || !paired || !devicePresent {
					return fmt.Errorf("pair result was not retained on the same device: connect=%d pair=%d remove=%d paired=%v present=%v", connectCount, pairCount, removeDeviceCount, paired, devicePresent)
				}
				if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
					return err
				}
				if err := writeDeviceProperties(conn, next(), gamepadPath, propBool("Paired", true), propBool("Connected", true)); err != nil {
					return err
				}
				if err := writeDeviceProperties(conn, next(), gamepadPath, propBool("Connected", false)); err != nil {
					return err
				}
				if !bonded {
					paired = false
					if err := writeDeviceProperties(conn, next(), gamepadPath, propBool("Paired", false)); err != nil {
						return err
					}
				}
				continue
			}
			if connectCount != 3 || pairCount != 1 || removeDeviceCount != 1 || !bonded || !paired || !devicePresent {
				return fmt.Errorf("reconnect unexpectedly paired or removed the device: connect=%d pair=%d remove=%d bonded=%v paired=%v present=%v", connectCount, pairCount, removeDeviceCount, bonded, paired, devicePresent)
			}
			if err := reply(conn, next(), msg.Serial, "", nil); err != nil {
				return err
			}
			if err := writeDeviceProperties(conn, next(), gamepadPath, propBool("Connected", true)); err != nil {
				return err
			}
			if err := writeMessage(conn, &Message{Type: msgSignal, Serial: next(), Path: dbusPath, Iface: dbusIface, Member: "NameOwnerChanged", Signature: "sss"}, bodyNameOwnerChanged(bluezDest, ":1.1", ":1.2")); err != nil {
				return err
			}
		default:
			return errors.New("unexpected method " + msg.Member)
		}
	}
}

func reply(conn net.Conn, serial, to uint32, sig string, body []byte) error {
	msg := &Message{Type: msgMethodReturn, Serial: serial, ReplySerial: to, Signature: sig}
	return writeMessage(conn, msg, body)
}

func replyError(conn net.Conn, serial, to uint32, name, message string) error {
	msg := &Message{Type: msgError, Serial: serial, ReplySerial: to, ErrorName: name, Signature: "s"}
	return writeMessage(conn, msg, bodyString(message))
}

func bodyConfirm(path string) []byte {
	return bodyConfirmPasskey(path, 0)
}

func bodyConfirmPasskey(path string, passkey uint32) []byte {
	e := &encoder{}
	e.str(path)
	e.u32(passkey)
	return e.buf
}

func bodyDisplayPasskey(path string) []byte {
	return bodyDisplayPasskeyValue(path, 123456)
}

func bodyDisplayPasskeyValue(path string, passkey uint32) []byte {
	e := &encoder{}
	e.str(path)
	e.u32(passkey)
	e.pad(2)
	e.buf = append(e.buf, 0, 0)
	return e.buf
}

func bodyNameOwnerChanged(name, oldOwner, newOwner string) []byte {
	e := &encoder{}
	e.str(name)
	e.str(oldOwner)
	e.str(newOwner)
	return e.buf
}

const (
	gamepadPath = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"
	phonePath   = "/org/bluez/hci0/dev_11_22_33_44_55_66"
)

func sampleObjects() []byte {
	return encodeObjects([]fixtureObj{
		{path: "/org/bluez/hci0", ifaces: []fixtureIface{{name: adapterIface}}},
	})
}

func encodeDeviceAddedState(path string, paired bool) []byte {
	e := &encoder{}
	e.str(path)
	e.array(8, func() {
		e.pad(8)
		e.str(deviceIface)
		e.array(8, func() {
			props := []fixtureProp{
				propString("Name", "Pad"),
				propUint("Class", 0x508),
				propBool("Paired", paired),
				propBool("Connected", false),
				propStrings("UUIDs", hidUUID),
			}
			for _, prop := range props {
				e.pad(8)
				e.str(prop.name)
				e.sig(prop.sig)
				prop.write(e)
			}
		})
	})
	return e.buf
}

func TestSlowReconnectDoesNotBlockAnotherController(t *testing.T) {
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer client.Close()
	defer server.Close()
	bus := newBus(bufio.NewReader(client), client)
	go bus.readLoop()
	a := &agent{bus: bus, attempts: newAttempts(), logged: map[string]time.Time{}, bluezOwner: ":1.1", reconnectDone: make(chan reconnectResult, maxReconnects)}
	const sleeping = "/org/bluez/hci0/dev_00_00_00_00_00_01"
	const awake = "/org/bluez/hci0/dev_00_00_00_00_00_02"
	seen := make(chan string, 4)
	peerErr := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		var serial uint32
		for {
			msg, err := readMessage(r)
			if err != nil {
				peerErr <- err
				return
			}
			serial++
			switch msg.Member {
			case "Set":
				if err := reply(server, serial, msg.Serial, "", nil); err != nil {
					peerErr <- err
					return
				}
			case "Connect":
				seen <- msg.Path
				if msg.Path == awake {
					if err := reply(server, serial, msg.Serial, "", nil); err != nil {
						peerErr <- err
						return
					}
				}
			default:
				peerErr <- fmt.Errorf("unexpected call %s", msg.Member)
				return
			}
		}
	}()
	startSecond := make(chan struct{})
	go func() {
		a.allowCall(sleeping)
		a.act(ctx, devInfo{Path: sleeping, Class: 0x508, Paired: true})
		<-startSecond
		a.allowCall(awake)
		a.act(ctx, devInfo{Path: awake, Class: 0x508, Paired: true})
	}()
	for i, want := range []string{sleeping, awake} {
		if i == 1 {
			close(startSecond)
		}
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("call %d connected %s, want %s", i+1, got, want)
			}
		case err := <-peerErr:
			t.Fatalf("fake BlueZ: %v", err)
		case <-time.After(2 * time.Second):
			t.Fatalf("call %d to %s blocked behind sleeping controller", i+1, want)
		}
	}
}

func TestBlueZOwnerLossCancelsReconnectWithoutRemovingNewOwnerBond(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := newBus(bufio.NewReader(client), client)
	go bus.readLoop()
	a := &agent{bus: bus, attempts: newAttempts(), logged: map[string]time.Time{}, bluezOwner: ":1.1", reconnectDone: make(chan reconnectResult, maxReconnects)}
	a.resetReconnectContext(ctx)
	defer func() { a.reconnectCancel() }()
	started := make(chan struct{})
	peerErr := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		set, err := readMessage(r)
		if err == nil && (set.Member != "Set" || set.Dest != ":1.1") {
			err = fmt.Errorf("unexpected trust call: %+v", set)
		}
		if err == nil {
			err = reply(server, 1, set.Serial, "", nil)
		}
		var connect *Message
		if err == nil {
			connect, err = readMessage(r)
		}
		if err == nil && (connect.Member != "Connect" || connect.Dest != ":1.1") {
			err = fmt.Errorf("unexpected connect call: %+v", connect)
		}
		if err != nil {
			peerErr <- err
			return
		}
		close(started)
	}()
	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true}
	a.allowCall(pad.Path)
	a.act(ctx, pad)
	select {
	case <-started:
	case err := <-peerErr:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("reconnect did not start")
	}
	lost := &Message{Member: "NameOwnerChanged", Body: bodyNameOwnerChanged(bluezDest, ":1.1", "")}
	if err := a.onSignal(ctx, lost); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-a.reconnectDone:
		if !errors.Is(result.err, context.Canceled) || result.owner != ":1.1" {
			t.Fatalf("old reconnect result = %+v", result)
		}
		// No bus call is permitted for a result from the old owner. In
		// particular, a stale error must not remove a replacement bond.
		result.err = &dbusError{Name: "org.bluez.Error.Failed", Message: "Key missing"}
		a.finishReconnect(ctx, result)
		if !a.attempts.Start(pad, time.Now(), actionConnect) {
			t.Fatal("old owner imposed a retry delay on the replacement")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old owner's reconnect was not cancelled")
	}
}

func TestReconnectLimitDoesNotConsumeDeviceAttempt(t *testing.T) {
	a := &agent{attempts: newAttempts(), bluezOwner: ":1.1", reconnects: maxReconnects}
	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true}
	a.allowCall(pad.Path)
	a.act(context.Background(), pad)
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("full reconnect capacity consumed the waiting controller's retry")
	}
}

func TestReplacedDeviceIgnoresOldMissingKeyResult(t *testing.T) {
	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true}
	a := &agent{
		bus: newBus(nil, nil), attempts: newAttempts(), bluezOwner: ":1.1", reconnects: 1,
		devices: map[string]devInfo{gamepadPath: pad}, deviceGeneration: map[string]uint64{gamepadPath: 7},
	}
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("initial reconnect did not start")
	}
	removed := &encoder{}
	removed.str(gamepadPath)
	removed.array(4, func() { removed.str(deviceIface) })
	added := &Message{Member: "InterfacesAdded", Body: encodeDeviceAddedState(gamepadPath, true)}
	// The reply and these already-received signals are simultaneously ready;
	// selecting the reply must not let it overtake the replacement signals.
	a.bus.queue = []*Message{{Member: "InterfacesRemoved", Body: removed.buf}, added}
	// The result is from the earlier incarnation. A RemoveDevice call would
	// act on the replacement, and the nil bus deliberately makes that fail.
	if err := a.handleReconnectResult(context.Background(), reconnectResult{
		dev: pad, owner: ":1.1", generation: 7,
		err: &dbusError{Name: "org.bluez.Error.Failed", Message: "Key missing"},
	}); err != nil {
		t.Fatal(err)
	}
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("old incarnation imposed a delay on the replacement")
	}
}

func TestQueuedOwnerLossPrecedesMissingKeyResult(t *testing.T) {
	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true}
	a := &agent{
		bus: newBus(nil, nil), attempts: newAttempts(), bluezOwner: ":1.1", reconnects: 1,
		devices: map[string]devInfo{gamepadPath: pad}, deviceGeneration: map[string]uint64{gamepadPath: 7},
	}
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("initial reconnect did not start")
	}
	a.bus.queue = []*Message{{Member: "NameOwnerChanged", Body: bodyNameOwnerChanged(bluezDest, ":1.1", "")}}
	if err := a.handleReconnectResult(context.Background(), reconnectResult{
		dev: pad, owner: ":1.1", generation: 7,
		err: &dbusError{Name: "org.bluez.Error.Failed", Message: "Key missing"},
	}); err != nil {
		t.Fatal(err)
	}
	defer a.reconnectCancel()
	if a.bluezOwner != "" {
		t.Fatal("queued owner loss was not processed")
	}
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("old owner imposed a delay on the replacement")
	}
}

func TestQueuedPairSignalsBeforePairResultStillReconnects(t *testing.T) {
	testQueuedPairDisconnectReconnects(t, nil)
}

func TestConnectErrorWithQueuedDisconnectStartsReconnect(t *testing.T) {
	testQueuedPairDisconnectReconnects(t, &dbusError{Name: "org.bluez.Error.Failed", Message: "connection failed"})
}

func testQueuedPairDisconnectReconnects(t *testing.T, connectErr error) {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := newBus(bufio.NewReader(client), client)
	go bus.readLoop()

	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: false}
	a := &agent{
		bus:                      bus,
		attempts:                 newAttempts(),
		logged:                   map[string]time.Time{},
		bluezOwner:               ":1.1",
		devices:                  map[string]devInfo{gamepadPath: pad},
		deviceGeneration:         map[string]uint64{gamepadPath: 2},
		staleBondRemoved:         map[string]struct{}{gamepadPath: {}},
		staleBondRemovalAttempts: map[string]int{gamepadPath: 1},
		pairDisconnected:         map[string]bool{},
		pairs:                    1,
		activePairAdapters:       map[string]struct{}{"/org/bluez/hci0": {}},
		reconnectDone:            make(chan reconnectResult, maxReconnects),
	}
	a.resetReconnectContext(ctx)
	defer a.reconnectCancel()

	if !a.attempts.Start(pad, time.Now(), actionPair) {
		t.Fatal("initial pair attempt did not start")
	}

	connectCalled := make(chan struct{})
	peerErr := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		set, err := readMessage(r)
		if err == nil && (set.Member != "Set" || set.Dest != ":1.1") {
			err = fmt.Errorf("unexpected trust call: %+v", set)
		}
		if err == nil {
			err = reply(server, 1, set.Serial, "", nil)
		}
		var connect *Message
		if err == nil {
			connect, err = readMessage(r)
		}
		if err == nil && (connect.Member != "Connect" || connect.Dest != ":1.1" || connect.Path != gamepadPath) {
			err = fmt.Errorf("unexpected connect call: %+v", connect)
		}
		if err == nil {
			err = reply(server, 2, connect.Serial, "", nil)
		}
		if err != nil {
			peerErr <- err
			return
		}
		close(connectCalled)
	}()

	bus.queue = []*Message{
		{Path: gamepadPath, Member: "PropertiesChanged", Body: devicePropsBody(propBool("Paired", true), propBool("Connected", true))},
		{Path: gamepadPath, Member: "PropertiesChanged", Body: devicePropsBody(propBool("Connected", false))},
	}

	if err := a.handlePairResult(ctx, pairResult{dev: pad, owner: ":1.1", generation: 2, connectErr: connectErr}); err != nil {
		t.Fatal(err)
	}

	got := a.devices[gamepadPath]
	if !got.Paired || got.Connected {
		t.Fatalf("device after queued disconnect = %+v, want Paired=true Connected=false", got)
	}
	a.attempts.mu.Lock()
	fails := a.attempts.fails[gamepadPath]
	a.attempts.mu.Unlock()
	if fails != 0 {
		t.Fatalf("attempts.fails = %d, want 0", fails)
	}
	a.staleBondMu.Lock()
	_, stillClaimed := a.staleBondRemoved[gamepadPath]
	a.staleBondMu.Unlock()
	if stillClaimed {
		t.Fatal("staleBondRemoved claim was not cleared after pairing completed")
	}
	if a.reconnects != 1 {
		t.Fatalf("a.reconnects = %d, want 1", a.reconnects)
	}

	select {
	case <-connectCalled:
	case err := <-peerErr:
		t.Fatalf("fake BlueZ: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("queued disconnect during pairing did not trigger reconnect")
	}
	res := <-a.reconnectDone
	if err := a.handleReconnectResult(ctx, res); err != nil {
		t.Fatal(err)
	}
}

func TestStaleBondRemovalClearsDeviceImmediately(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := newBus(bufio.NewReader(client), client)
	go bus.readLoop()

	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true}
	a := &agent{
		bus:              bus,
		attempts:         newAttempts(),
		logged:           map[string]time.Time{},
		bluezOwner:       ":1.1",
		devices:          map[string]devInfo{gamepadPath: pad},
		deviceGeneration: map[string]uint64{gamepadPath: 4},
		pairDisconnected: map[string]bool{gamepadPath: true},
		reconnects:       1,
	}
	if !a.attempts.Start(pad, time.Now(), actionConnect) {
		t.Fatal("initial reconnect attempt did not start")
	}

	peerErr := make(chan error, 1)
	go func() {
		r := bufio.NewReader(server)
		rem, err := readMessage(r)
		if err == nil && (rem.Member != "RemoveDevice" || rem.Dest != ":1.1" || rem.Path != "/org/bluez/hci0") {
			err = fmt.Errorf("unexpected RemoveDevice call: %+v", rem)
		}
		if err == nil {
			err = reply(server, 1, rem.Serial, "", nil)
		}
		if err != nil {
			peerErr <- err
		}
	}()

	a.finishReconnect(ctx, reconnectResult{
		dev:        pad,
		owner:      ":1.1",
		generation: 4,
		err:        &dbusError{Name: "org.bluez.Error.Failed", Message: "Key missing"},
	})

	select {
	case err := <-peerErr:
		t.Fatalf("fake BlueZ: %v", err)
	default:
	}

	if _, exists := a.devices[gamepadPath]; exists {
		t.Fatal("stale device remained in a.devices after RemoveDevice")
	}
	if got := a.deviceGeneration[gamepadPath]; got != 5 {
		t.Fatalf("deviceGeneration = %d, want 5", got)
	}
	if a.pairDisconnected[gamepadPath] {
		t.Fatal("pairDisconnected was not cleared after RemoveDevice")
	}
}

func TestPairedPadIsCalledOnlyWhenDiscoverableInPairingWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	pad := devInfo{Path: gamepadPath, Class: 0x508, Paired: true, Connected: true}
	newAgent := func(window bool) *agent {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		a := &agent{
			bus: newBus(bufio.NewReader(client), client), attempts: newAttempts(), logged: map[string]time.Time{},
			bluezOwner: ":1.1", devices: map[string]devInfo{gamepadPath: pad},
			reconnectDone: make(chan reconnectResult, maxReconnects),
			now:           func() time.Time { return now },
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // The started calls themselves are not under test.
		a.reconnectCtx = ctx
		if window {
			a.pairingUntil = now.Add(time.Minute)
		}
		return a
	}
	signal := func(a *agent, props ...fixtureProp) {
		t.Helper()
		if err := a.onSignal(context.Background(), &Message{Path: gamepadPath, Member: "PropertiesChanged", Body: devicePropsBody(props...)}); err != nil {
			t.Fatal(err)
		}
	}
	dropped, seen := propBool("Connected", false), propRSSI(-50)

	// The pad went to another console: neither the drop nor any later refresh
	// may take it back.
	a := newAgent(false)
	signal(a, dropped)
	signal(a, seen)
	for range 20 {
		now = now.Add(15 * time.Second)
		a.act(context.Background(), a.devices[gamepadPath])
	}
	if a.reconnects != 0 {
		t.Fatalf("dropped pad was called %d times with no pairing window", a.reconnects)
	}

	// A pairing window for some other pad does not take it back either.
	a = newAgent(true)
	signal(a, dropped)
	a.act(context.Background(), a.devices[gamepadPath])
	if a.reconnects != 0 {
		t.Fatal("pad that no scan has seen was called in a pairing window")
	}

	// A pad the person put in pairing mode answers the scan and is called.
	signal(a, seen)
	if a.reconnects != 1 {
		t.Fatalf("discoverable pad calls = %d, want 1", a.reconnects)
	}
	a.finishReconnect(context.Background(), <-a.reconnectDone)

	// Being seen once does not start a retry loop.
	now = now.Add(callWindow)
	a.act(context.Background(), a.devices[gamepadPath])
	if a.reconnects != 0 {
		t.Fatal("pad was called again after its scan result expired")
	}
}
