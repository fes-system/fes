// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
	"strings"
)

const (
	maxLineLen    = 1024
	maxHistoryLen = 32
)

type lineEditor struct {
	r       *bufio.Reader
	w       io.Writer
	pty     bool
	history []string
}

func newLineEditor(r io.Reader, w io.Writer, pty bool) *lineEditor {
	return &lineEditor{
		r:   bufio.NewReaderSize(r, 256),
		w:   w,
		pty: pty,
	}
}

func (e *lineEditor) writeString(s string) {
	if e.w == nil || s == "" {
		return
	}
	_, _ = io.WriteString(e.w, s)
}

func (e *lineEditor) redrawLine(prompt string, line []byte, cursor int) {
	var b bytes.Buffer
	b.WriteByte('\r')
	b.WriteString(prompt)
	b.Write(line)
	b.WriteString("\x1b[K")
	if back := len(line) - cursor; back > 0 {
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(back))
		b.WriteByte('D')
	}
	_, _ = e.w.Write(b.Bytes())
}

func (e *lineEditor) pushHistory(s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	if len(e.history) > 0 && e.history[len(e.history)-1] == s {
		return
	}
	if len(e.history) >= maxHistoryLen {
		copy(e.history, e.history[1:])
		e.history[len(e.history)-1] = s
		return
	}
	e.history = append(e.history, s)
}

func (e *lineEditor) readLine(prompt string) (string, error) {
	if !e.pty {
		e.writeString(prompt)
		var line []byte
		for {
			b, err := e.r.ReadByte()
			if err != nil {
				if len(line) > 0 && err == io.EOF {
					return string(line), nil
				}
				return "", err
			}
			if b == '\n' {
				return strings.TrimSuffix(string(line), "\r"), nil
			}
			if len(line) < maxLineLen {
				line = append(line, b)
			}
		}
	}

	e.writeString(prompt)
	var line []byte
	var savedLine []byte
	cursor := 0
	histIdx := len(e.history)

	for {
		b, err := e.r.ReadByte()
		if err != nil {
			if len(line) > 0 && err == io.EOF {
				return string(line), nil
			}
			return "", err
		}
		switch b {
		case '\r', '\n':
			e.writeString("\r\n")
			out := string(line)
			e.pushHistory(out)
			return out, nil
		case 0x03: // Ctrl-C
			e.writeString("^C\r\n")
			return "", nil
		case 0x04: // Ctrl-D
			if len(line) == 0 {
				e.writeString("\r\n")
				return "", io.EOF
			}
			if cursor < len(line) {
				line = append(line[:cursor], line[cursor+1:]...)
				e.redrawLine(prompt, line, cursor)
			}
		case 0x01: // Ctrl-A
			cursor = 0
			e.redrawLine(prompt, line, cursor)
		case 0x05: // Ctrl-E
			cursor = len(line)
			e.redrawLine(prompt, line, cursor)
		case 0x0c: // Ctrl-L
			e.writeString("\x1b[2J\x1b[H")
			e.redrawLine(prompt, line, cursor)
		case 0x15: // Ctrl-U
			line = line[:0]
			cursor = 0
			e.redrawLine(prompt, line, cursor)
		case 0x7f, 0x08: // Backspace / DEL
			if cursor > 0 {
				if cursor == len(line) {
					line = line[:cursor-1]
					cursor--
					e.writeString("\b \b")
				} else {
					line = append(line[:cursor-1], line[cursor:]...)
					cursor--
					e.redrawLine(prompt, line, cursor)
				}
			}
		case 0x1b: // Escape sequence
			next, err := e.r.ReadByte()
			if err != nil {
				return "", err
			}
			if next != '[' {
				continue
			}
			code, err := e.r.ReadByte()
			if err != nil {
				return "", err
			}
			switch code {
			case 'A': // Up
				if histIdx > 0 {
					if histIdx == len(e.history) {
						savedLine = append([]byte(nil), line...)
					}
					histIdx--
					line = []byte(e.history[histIdx])
					cursor = len(line)
					e.redrawLine(prompt, line, cursor)
				}
			case 'B': // Down
				if histIdx < len(e.history) {
					histIdx++
					if histIdx == len(e.history) {
						line = append([]byte(nil), savedLine...)
					} else {
						line = []byte(e.history[histIdx])
					}
					cursor = len(line)
					e.redrawLine(prompt, line, cursor)
				}
			case 'C': // Right
				if cursor < len(line) {
					cursor++
					e.writeString("\x1b[C")
				}
			case 'D': // Left
				if cursor > 0 {
					cursor--
					e.writeString("\x1b[D")
				}
			case 'H': // Home
				cursor = 0
				e.redrawLine(prompt, line, cursor)
			case 'F': // End
				cursor = len(line)
				e.redrawLine(prompt, line, cursor)
			case '3': // Delete (\x1b[3~)
				if tilde, err := e.r.ReadByte(); err == nil && tilde == '~' {
					if cursor < len(line) {
						line = append(line[:cursor], line[cursor+1:]...)
						e.redrawLine(prompt, line, cursor)
					}
				}
			}
		default:
			if b >= 0x20 && b < 0x7f && len(line) < maxLineLen {
				if cursor == len(line) {
					line = append(line, b)
					cursor++
					_, _ = e.w.Write([]byte{b})
				} else {
					line = append(line, 0)
					copy(line[cursor+1:], line[cursor:])
					line[cursor] = b
					cursor++
					e.redrawLine(prompt, line, cursor)
				}
			}
		}
	}
}

type crlfWriter struct {
	w io.Writer
}

func (c crlfWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var out bytes.Buffer
	out.Grow(len(p) + bytes.Count(p, []byte{'\n'}))
	for i, b := range p {
		if b == '\n' && (i == 0 || p[i-1] != '\r') {
			out.WriteByte('\r')
		}
		out.WriteByte(b)
	}
	if _, err := c.w.Write(out.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}
