"""Host-only tests of DOSBox-X tap framing and the receipt protocol."""
import io
import struct
import sys
import unittest

from boards.de25nano.voodoo import sst1_send as stream


class BridgeTests(unittest.TestCase):
    def test_fragmentation(self):
        class Pieces(io.BytesIO):
            def read1(self, n):
                return self.read(min(7, n))

        raw = stream.RECORD.pack(0x128, 1, 0xffffffff) * 4097
        self.assertEqual(b"".join(stream.batches(Pieces(raw))), raw)
        self.assertEqual([len(b) // 12 for b in stream.batches(io.BytesIO(raw))], [2048, 2048, 1])
        with self.assertRaises(ValueError):
            list(stream.batches(Pieces(raw[:-1])))

    def test_inspect(self):
        words = [(0x110, 0x600), (0x124, 0), (0x510, 0x4000), (0x80, 0),
                 (0x400000, 1), (0x800000, 2), (0x128, 0)]
        raw = b"".join(struct.pack("<III", a, v, 0xffffffff) for a, v in words)
        result = stream.inspect(io.BytesIO(raw))
        self.assertEqual(result["counts"]["front_draw"], 1)
        self.assertEqual(result["first"]["lfb"]["record"], 4)
        self.assertEqual(result["counts"]["immediate_swap"], 1)
        self.assertEqual(result["counts"]["triangle"], 1)

    def test_receipt(self):
        raw = struct.pack("<III", 0x120, 0, 0xffffffff)
        peer = "import sys; assert sys.stdin.buffer.read()==%r; print(1)" % (
            b"FES1" + struct.pack("<I", 1) + raw + bytes(4),)
        self.assertEqual(stream.transfer(io.BytesIO(raw), [sys.executable, "-c", peer]), 1)
        for reply in ("print(0)", "print(1);sys.exit(1)"):
            with self.assertRaises(ValueError):
                stream.transfer(io.BytesIO(raw), [sys.executable, "-c", "import sys;sys.stdin.buffer.read();" + reply])
