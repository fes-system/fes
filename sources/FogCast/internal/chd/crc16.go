package chd

// Every decompressed hunk is checked before use. crc16Tables[k][b] is the
// remainder of byte b followed by k zero bytes, so eight bytes take one step.
var crc16Tables = func() (tables [8][256]uint16) {
	for i := range tables[0] {
		v := uint16(i) << 8
		for range 8 {
			if v&0x8000 != 0 {
				v = v<<1 ^ 0x1021
			} else {
				v <<= 1
			}
		}
		tables[0][i] = v
	}
	for k := 1; k < len(tables); k++ {
		for i, v := range tables[k-1] {
			tables[k][i] = v<<8 ^ tables[0][v>>8]
		}
	}
	return
}()

// crc16CCITT computes CRC-16-CCITT (polynomial 0x1021, initial value 0xFFFF,
// MSB-first, no final XOR), matching MAME's crc16_creator.
func crc16CCITT(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	t := &crc16Tables
	for len(data) >= 8 {
		d := data[:8:8]
		crc = t[7][d[0]^byte(crc>>8)] ^ t[6][d[1]^byte(crc)] ^ t[5][d[2]] ^ t[4][d[3]] ^
			t[3][d[4]] ^ t[2][d[5]] ^ t[1][d[6]] ^ t[0][d[7]]
		data = data[8:]
	}
	for _, b := range data {
		crc = crc<<8 ^ t[0][byte(crc>>8)^b]
	}
	return crc
}
