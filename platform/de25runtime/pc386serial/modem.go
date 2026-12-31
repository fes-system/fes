// SPDX-License-Identifier: GPL-3.0-or-later

package pc386serial

import (
	"fmt"
)

// ModemState represents the Hayes AT command modem state machine state.
type ModemState int

const (
	StateCommand ModemState = iota
	StateDialing
	StateRinging
	StateOnline
	StateOnlineCommand
)

// String returns the human-readable modem state name matching pc386_serial.cpp.
func (s ModemState) String() string {
	switch s {
	case StateCommand:
		return "command"
	case StateDialing:
		return "dialing"
	case StateRinging:
		return "ringing"
	case StateOnline:
		return "online"
	case StateOnlineCommand:
		return "online_command"
	default:
		return "unknown"
	}
}

// ModemActions holds side effects produced by HayesModem event handlers.
type ModemActions struct {
	Dial     bool
	DialHost string
	DialPort uint16
	Hangup   bool
	Answer   bool
	PeerTx   []byte
	GuestRx  []byte
}

// HayesModem is a pure-Go Hayes AT command modem state machine matching native/pc386_serial.cpp.
type HayesModem struct {
	state              ModemState
	echo               bool
	quiet              bool
	verbose            bool
	dcdFollowsCarrier  bool
	dtrMode            int // 0=ignore, 1=online_command, 2=hangup
	lastDTR            bool
	sRegs              [16]uint8
	cmdBuf             []byte
	lastCmd            string
	lastGuestTxMs      uint64
	haveGuestTx        bool
	escCount           int
	escLastMs          uint64
	escArmed           bool
	hasCarrier         bool
	ringActive         bool
	ringCount          int
	nextRingMs         uint64
	ringOffMs          uint64
}

// NewHayesModem returns a freshly reset HayesModem.
func NewHayesModem() *HayesModem {
	m := &HayesModem{}
	m.Reset(0)
	return m
}

// Reset restores full power-on modem state.
func (m *HayesModem) Reset(_ uint64) {
	m.softReset()
	m.state = StateCommand
	m.hasCarrier = false
	m.ringActive = false
	m.ringCount = 0
	m.nextRingMs = 0
	m.ringOffMs = 0
	m.lastDTR = true
	m.lastCmd = ""
}

func (m *HayesModem) softReset() {
	m.echo = true
	m.quiet = false
	m.verbose = true
	m.dcdFollowsCarrier = true
	m.dtrMode = 2
	m.sRegs = [16]uint8{}
	m.sRegs[0] = 0   // auto-answer rings (0 = disabled)
	m.sRegs[2] = '+' // escape character
	m.sRegs[7] = 50  // wait time for carrier (seconds)
	m.sRegs[12] = 50 // escape guard time (in 1/50s = 20ms units)
	m.cmdBuf = m.cmdBuf[:0]
	m.escCount = 0
	m.escArmed = false
	m.haveGuestTx = false
}

// State returns the current modem state.
func (m *HayesModem) State() ModemState {
	return m.state
}

func (m *HayesModem) emitGuestBytes(data []byte, out *ModemActions) {
	if out != nil && len(data) > 0 {
		out.GuestRx = append(out.GuestRx, data...)
	}
}

func (m *HayesModem) emitText(text string, out *ModemActions) {
	if out != nil && len(text) > 0 {
		out.GuestRx = append(out.GuestRx, text...)
	}
}

func (m *HayesModem) emitResult(numericCode int, text string, out *ModemActions) {
	if m.quiet {
		return
	}
	if m.verbose {
		m.emitText("\r\n"+text+"\r\n", out)
	} else {
		m.emitText(fmt.Sprintf("%d\r", numericCode), out)
	}
}

func (m *HayesModem) flushEscapeBuffer(out *ModemActions) {
	if m.escCount == 0 {
		return
	}
	escCh := m.sRegs[2]
	if out != nil {
		for i := 0; i < m.escCount; i++ {
			out.PeerTx = append(out.PeerTx, escCh)
		}
	}
	m.escCount = 0
	m.escArmed = false
}

func toUpperASCII(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}

func isDigitASCII(b byte) bool {
	return b >= '0' && b <= '9'
}

func parseNumberAt(s string, pos *int) (int, bool) {
	i := *pos
	val := 0
	digits := false
	for i < len(s) && isDigitASCII(s[i]) {
		digits = true
		if val < 100000 {
			val = val*10 + int(s[i]-'0')
		}
		i++
	}
	*pos = i
	return val, digits
}

// OnGuestTx processes bytes transmitted by the DOS guest UART.
func (m *HayesModem) OnGuestTx(data []byte, nowMs uint64, out *ModemActions) {
	if len(data) == 0 {
		return
	}
	guardMs := uint64(m.sRegs[12]) * 20
	escCh := m.sRegs[2]

	for _, ch := range data {
		if m.state == StateDialing {
			m.state = StateCommand
			m.hasCarrier = false
			if out != nil {
				out.Hangup = true
			}
			m.emitResult(3, "NO CARRIER", out)
			m.lastGuestTxMs = nowMs
			m.haveGuestTx = true
			continue
		}

		if m.state == StateOnline {
			silentBefore := !m.haveGuestTx || (nowMs >= m.lastGuestTxMs && (nowMs-m.lastGuestTxMs) >= guardMs)
			if escCh != 0 && ch == escCh && (m.escCount > 0 || silentBefore) {
				if m.escCount == 0 {
					m.escCount = 1
					m.escLastMs = nowMs
					m.escArmed = false
				} else if m.escCount < 3 && nowMs >= m.escLastMs && (nowMs-m.escLastMs) < guardMs {
					m.escCount++
					m.escLastMs = nowMs
					if m.escCount == 3 {
						m.escArmed = true
					}
				} else {
					m.flushEscapeBuffer(out)
					if out != nil {
						out.PeerTx = append(out.PeerTx, ch)
					}
				}
			} else {
				m.flushEscapeBuffer(out)
				if out != nil {
					out.PeerTx = append(out.PeerTx, ch)
				}
			}
			m.lastGuestTxMs = nowMs
			m.haveGuestTx = true
			continue
		}

		m.lastGuestTxMs = nowMs
		m.haveGuestTx = true

		if m.echo {
			m.emitGuestBytes([]byte{ch}, out)
		}
		if ch == '\r' || ch == '\n' {
			if len(m.cmdBuf) > 0 {
				line := string(m.cmdBuf)
				m.cmdBuf = m.cmdBuf[:0]
				m.executeCommandLine(line, out)
			}
			continue
		}
		if ch == '\b' || ch == 0x7f {
			if len(m.cmdBuf) > 0 {
				m.cmdBuf = m.cmdBuf[:len(m.cmdBuf)-1]
			}
			continue
		}
		if len(m.cmdBuf) == 1 && (m.cmdBuf[0] == 'A' || m.cmdBuf[0] == 'a') && ch == '/' {
			m.cmdBuf = m.cmdBuf[:0]
			if m.lastCmd != "" {
				m.executeCommandLine(m.lastCmd, out)
			} else {
				m.emitResult(0, "OK", out)
			}
			continue
		}
		if len(m.cmdBuf) < 256 {
			m.cmdBuf = append(m.cmdBuf, ch)
		}
	}
}

func (m *HayesModem) executeCommandLine(rawLine string, out *ModemActions) {
	line := trimSpacesTabs(rawLine)
	if len(line) < 2 {
		return
	}
	if toUpperASCII(line[0]) != 'A' || toUpperASCII(line[1]) != 'T' {
		return
	}
	m.lastCmd = line

	pos := 2
	ok := true

	for pos < len(line) {
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		if pos >= len(line) {
			break
		}
		ch := toUpperASCII(line[pos])
		pos++

		switch ch {
		case 'D':
			if pos < len(line) {
				mod := toUpperASCII(line[pos])
				nextIsSepOrAddr := pos+1 < len(line) &&
					(line[pos+1] == ' ' || line[pos+1] == '\t' || isDigitASCII(line[pos+1]) || line[pos+1] == '[')
				if mod == 'T' || mod == 'P' || (mod == 'I' && nextIsSepOrAddr) {
					pos++
				}
			}
			target := trimSpacesTabs(line[pos:])
			host, port, valid := ParseHostPort(target, 23)
			if !valid {
				m.emitResult(4, "ERROR", out)
				return
			}
			m.state = StateDialing
			m.ringActive = false
			if out != nil {
				out.Dial = true
				out.DialHost = host
				out.DialPort = port
			}
			return
		case 'A':
			if m.state == StateRinging {
				m.ringActive = false
				m.hasCarrier = true
				m.state = StateOnline
				if out != nil {
					out.Answer = true
				}
				m.emitResult(1, "CONNECT 115200", out)
				return
			}
			m.emitResult(3, "NO CARRIER", out)
			return
		case 'H':
			arg, has := parseNumberAt(line, &pos)
			if !has || arg == 0 {
				wasCall := m.state == StateOnline || m.state == StateOnlineCommand ||
					m.state == StateDialing || m.state == StateRinging || m.hasCarrier
				m.state = StateCommand
				m.hasCarrier = false
				m.ringActive = false
				m.ringCount = 0
				m.escCount = 0
				m.escArmed = false
				if wasCall && out != nil {
					out.Hangup = true
				}
			}
		case 'O':
			parseNumberAt(line, &pos)
			if m.state == StateOnlineCommand && m.hasCarrier {
				m.state = StateOnline
				m.escCount = 0
				m.escArmed = false
				m.emitResult(1, "CONNECT 115200", out)
			} else {
				m.emitResult(3, "NO CARRIER", out)
			}
			return
		case 'Z':
			parseNumberAt(line, &pos)
			hadCall := m.hasCarrier || m.state == StateDialing || m.state == StateRinging
			m.softReset()
			m.state = StateCommand
			m.hasCarrier = false
			m.ringActive = false
			m.ringCount = 0
			if hadCall && out != nil {
				out.Hangup = true
			}
		case 'E':
			val, _ := parseNumberAt(line, &pos)
			m.echo = val != 0
		case 'Q':
			val, _ := parseNumberAt(line, &pos)
			m.quiet = val != 0
		case 'V':
			val, _ := parseNumberAt(line, &pos)
			m.verbose = val != 0
		case 'I':
			parseNumberAt(line, &pos)
			m.emitText("\r\nFES Virtual Hayes Modem 1.0\r\n", out)
		case 'S':
			reg, hasReg := parseNumberAt(line, &pos)
			if !hasReg || reg < 0 || reg >= len(m.sRegs) {
				ok = false
				pos = len(line)
				break
			}
			if pos < len(line) && line[pos] == '=' {
				pos++
				val, hasVal := parseNumberAt(line, &pos)
				if !hasVal || val < 0 || val > 255 {
					ok = false
					pos = len(line)
					break
				}
				m.sRegs[reg] = uint8(val)
			} else if pos < len(line) && line[pos] == '?' {
				pos++
				m.emitText(fmt.Sprintf("\r\n%03d\r\n", m.sRegs[reg]), out)
			} else {
				ok = false
				pos = len(line)
			}
		case '&':
			if pos >= len(line) {
				ok = false
				break
			}
			sub := toUpperASCII(line[pos])
			pos++
			val, _ := parseNumberAt(line, &pos)
			switch sub {
			case 'F':
				m.softReset()
			case 'C':
				m.dcdFollowsCarrier = val != 0
			case 'D':
				if val >= 0 && val <= 2 {
					m.dtrMode = val
				}
			case 'K', 'W', 'V', 'M', 'S', 'Q':
				// Accepted for compatibility with DOS terminal init strings.
			default:
				ok = false
				pos = len(line)
			}
		case '\\', '%':
			if pos < len(line) {
				pos++
			}
			parseNumberAt(line, &pos)
		case 'M', 'L', 'X', 'W', 'B', 'N', 'F', 'P', 'T':
			parseNumberAt(line, &pos)
		default:
			ok = false
			pos = len(line)
		}
	}

	if ok {
		m.emitResult(0, "OK", out)
	} else {
		m.emitResult(4, "ERROR", out)
	}
}

// OnPeerRx forwards peer bytes to the DOS guest while online.
func (m *HayesModem) OnPeerRx(data []byte, _ uint64, out *ModemActions) {
	if len(data) == 0 || m.state != StateOnline {
		return
	}
	m.emitGuestBytes(data, out)
}

// Tick advances escape guard-time detection and incoming RING cadence.
func (m *HayesModem) Tick(nowMs uint64, out *ModemActions) {
	if m.state == StateOnline && m.escCount > 0 {
		guardMs := uint64(m.sRegs[12]) * 20
		if nowMs >= m.escLastMs && (nowMs-m.escLastMs) >= guardMs {
			if m.escArmed && m.escCount == 3 {
				m.escCount = 0
				m.escArmed = false
				m.state = StateOnlineCommand
				m.emitResult(0, "OK", out)
			} else {
				m.flushEscapeBuffer(out)
			}
		}
	}

	if m.state == StateRinging {
		if m.ringActive && nowMs >= m.ringOffMs {
			m.ringActive = false
		}
		if nowMs >= m.nextRingMs {
			m.ringCount++
			m.ringActive = true
			m.ringOffMs = nowMs + 1000
			m.nextRingMs = nowMs + 3000
			m.emitResult(2, "RING", out)
			if m.sRegs[0] > 0 && m.ringCount >= int(m.sRegs[0]) {
				m.ringActive = false
				m.hasCarrier = true
				m.state = StateOnline
				if out != nil {
					out.Answer = true
				}
				m.emitResult(1, "CONNECT 115200", out)
			}
		}
	}
}

// OnConnected transitions the modem online and emits CONNECT 115200.
func (m *HayesModem) OnConnected(nowMs uint64, out *ModemActions) {
	m.ringActive = false
	m.ringCount = 0
	m.hasCarrier = true
	m.state = StateOnline
	m.escCount = 0
	m.escArmed = false
	m.lastGuestTxMs = nowMs
	m.haveGuestTx = false
	m.emitResult(1, "CONNECT 115200", out)
}

// OnDisconnected returns the modem to command mode and emits NO CARRIER if in a call.
func (m *HayesModem) OnDisconnected(_ uint64, out *ModemActions) {
	notify := m.state == StateOnline || m.state == StateOnlineCommand ||
		m.state == StateDialing || m.hasCarrier
	m.hasCarrier = false
	m.ringActive = false
	m.ringCount = 0
	m.escCount = 0
	m.escArmed = false
	m.state = StateCommand
	if notify {
		m.emitResult(3, "NO CARRIER", out)
	}
}

// OnIncomingCall starts RING cadence (and auto-answers when S0 == 1).
func (m *HayesModem) OnIncomingCall(nowMs uint64, out *ModemActions) {
	if m.state != StateCommand {
		return
	}
	m.state = StateRinging
	m.ringCount = 1
	m.ringActive = true
	m.ringOffMs = nowMs + 1000
	m.nextRingMs = nowMs + 3000
	m.emitResult(2, "RING", out)
	if m.sRegs[0] > 0 && m.ringCount >= int(m.sRegs[0]) {
		m.ringActive = false
		m.hasCarrier = true
		m.state = StateOnline
		if out != nil {
			out.Answer = true
		}
		m.emitResult(1, "CONNECT 115200", out)
	}
}

// OnDtrChanged handles falling DTR transitions according to AT&D (0/1/2).
func (m *HayesModem) OnDtrChanged(dtr bool, _ uint64, out *ModemActions) {
	dropped := m.lastDTR && !dtr
	m.lastDTR = dtr
	if !dropped {
		return
	}
	if m.state == StateOnline || m.state == StateOnlineCommand || m.state == StateDialing {
		if m.dtrMode == 1 {
			m.escCount = 0
			m.escArmed = false
			m.state = StateOnlineCommand
			m.emitResult(0, "OK", out)
		} else if m.dtrMode == 2 {
			m.hasCarrier = false
			m.ringActive = false
			m.ringCount = 0
			m.escCount = 0
			m.escArmed = false
			m.state = StateCommand
			if out != nil {
				out.Hangup = true
			}
			m.emitResult(3, "NO CARRIER", out)
		}
	}
}

// ModemLines returns the current CTS, DSR, RI, and DCD outputs.
func (m *HayesModem) ModemLines() (cts, dsr, ri, dcd bool) {
	cts = true
	dsr = true
	ri = m.state == StateRinging && m.ringActive
	dcd = !m.dcdFollowsCarrier || m.hasCarrier || m.state == StateOnline || m.state == StateOnlineCommand
	return cts, dsr, ri, dcd
}
