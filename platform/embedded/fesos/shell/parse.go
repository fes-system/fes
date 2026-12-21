// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"errors"
	"strings"
)

// parseCommand splits a single command line into tokens supporting whitespace
// separation, single quotes, double quotes (with \" and \\ escapes), and
// backslash escapes outside quotes. No pipes, redirects, globs, or subshells.
func parseCommand(line string) ([]string, error) {
	var args []string
	var buf strings.Builder
	inToken := false
	quote := byte(0)

	for i := 0; i < len(line); i++ {
		c := line[i]
		switch quote {
		case '\'':
			if c == '\'' {
				quote = 0
			} else {
				buf.WriteByte(c)
			}
		case '"':
			if c == '"' {
				quote = 0
			} else if c == '\\' && i+1 < len(line) {
				next := line[i+1]
				if next == '"' || next == '\\' {
					buf.WriteByte(next)
					i++
				} else {
					buf.WriteByte(c)
				}
			} else {
				buf.WriteByte(c)
			}
		default:
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				if inToken {
					args = append(args, buf.String())
					buf.Reset()
					inToken = false
				}
			} else if c == '\'' || c == '"' {
				quote = c
				inToken = true
			} else if c == '\\' && i+1 < len(line) {
				i++
				buf.WriteByte(line[i])
				inToken = true
			} else {
				buf.WriteByte(c)
				inToken = true
			}
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inToken {
		args = append(args, buf.String())
	}
	return args, nil
}
