package rooms

import (
	"strings"

	lua "github.com/yuin/gopher-lua"
	"rsc.io/qr"
)

// maxQRText bounds room.qr's text; a games page address is far shorter.
const maxQRText = 256

// room.qr(text) returns the QR code for text as {size = n, rows = {...}},
// each row a string of n "1" (dark) and "0" (light) modules, for a room to
// draw a phone-scannable code such as the games page's address. It
// returns nil for empty or overlong text.
func (r *Instance) luaQR(L *lua.LState) int {
	text := L.CheckString(1)
	if text == "" || len(text) > maxQRText {
		L.Push(lua.LNil)
		return 1
	}
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		L.Push(lua.LNil)
		return 1
	}
	rows := L.NewTable()
	var b strings.Builder
	for y := 0; y < code.Size; y++ {
		b.Reset()
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		rows.Append(lua.LString(b.String()))
	}
	t := L.NewTable()
	t.RawSetString("size", lua.LNumber(code.Size))
	t.RawSetString("rows", rows)
	L.Push(t)
	return 1
}
