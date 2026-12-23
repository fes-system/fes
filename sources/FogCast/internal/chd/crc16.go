package chd

// Every decompressed hunk is checked before use. Tabulate the eight
// polynomial steps per byte once, even for gigabyte GD-ROM imports.
var crc16Table = func() (table [256]uint16) {
	for i := range table {
		v := uint16(i) << 8
		for range 8 {
			if v&0x8000 != 0 {
				v = v<<1 ^ 0x1021
			} else {
				v <<= 1
			}
		}
		table[i] = v
	}
	return
}()

// crc16CCITT computes CRC-16-CCITT (polynomial 0x1021, initial value 0xFFFF,
// MSB-first, no final XOR), matching MAME's crc16_creator.
func crc16CCITT(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc = crc<<8 ^ crc16Table[byte(crc>>8)^b]
	}
	return crc
}
