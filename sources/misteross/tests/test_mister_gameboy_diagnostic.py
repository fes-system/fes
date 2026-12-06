"""Pin the diagnostic cartridges used by Game Boy kit acceptance."""
import hashlib
import unittest

from scripts.mister_gameboy_diagnostic import diagnostic


class MisterGameBoyDiagnosticTests(unittest.TestCase):
    def test_monochrome_roms_remain_byte_identical(self):
        cases = (
            (False, "ea6460bae69d21700eb90301b4352643b30c74170e427a20bce9b4fae2529a9f"),
            (True, "070d8f9aafa450d2b513474634b3b4697d25003bfeb214206b47ff5645b256f7"),
        )
        for battery, digest in cases:
            with self.subTest(battery=battery):
                self.assertEqual(hashlib.sha256(diagnostic(battery=battery)).hexdigest(), digest)

    def test_cgb_only_header_and_checksums(self):
        rom = diagnostic(color=True)
        self.assertEqual(len(rom), 32 * 1024)
        self.assertEqual(rom[0x143], 0xC0)
        self.assertEqual(rom[0x147:0x14A], bytes(3))
        self.assertEqual((sum(rom[0x134:0x14E]) + 25) & 255, 0)
        checksum = (sum(rom[:0x14E]) + sum(rom[0x150:])) & 65535
        self.assertEqual(int.from_bytes(rom[0x14E:0x150], "big"), checksum)


if __name__ == "__main__":
    unittest.main()
