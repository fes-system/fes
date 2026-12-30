"""Host-only tests of DOSBox-X tap framing and the receipt protocol."""
import io
from types import SimpleNamespace
import struct
import sys
import unittest

from boards.de25nano.voodoo import sst1_live, sst1_send as stream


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

    def test_mode_profile(self):
        words = [(0x514, 0x8f), (0x914, 0), (0x432100, 123),
                 (0xb00, 0x501), (0x700, 0), (0x800000, 456),
                 (0x104, 1 << 27), (0x100, 0), (0x880, 0), (0x80, 0),
                 (0x104, 0), (0x80, 0)]
        raw = b"".join(stream.RECORD.pack(a, v, 0xffffffff) for a, v in words)
        result = stream.inspect(io.BytesIO(raw + stream.RECORD.pack(0x300, 0, 0xff)
                                           + stream.RECORD.pack(0x800004, 0, 0xffffffff)))
        self.assertEqual(result["modes"]["lfb_mode"], {"0x8f": dict(first=2, count=1)})
        self.assertEqual(result["modes"]["upload_format"], {
            "5": dict(first=5, count=1), "unknown": dict(first=13, count=1)})
        self.assertEqual(result["modes"]["draw_format"], {"5": dict(first=7, count=2)})
        self.assertEqual(result["counts"]["perspective_enabled"], 2)
        for key in ("lfb", "texture"):
            self.assertNotIn("value", result["first"][key])

    def test_duplex(self):
        class Sink(io.BytesIO):
            def close(self):
                pass

        write = stream.RECORD.pack(0x128, 1, 0xffffffff)
        query = stream.RECORD.pack(0xffffffff, 0, 0)
        read = stream.RECORD.pack(0xffffffff, 0x400000, 1)
        word = stream.COUNT.pack
        status = word(0x1ffff23f)
        peer = SimpleNamespace(stdin=Sink(), stdout=io.BytesIO(status + b"1\n"), wait=lambda: 0)
        replies, capture = [], io.BytesIO()
        stats = sst1_live.relay(io.BytesIO(write + read + query), replies.append, peer, capture)
        self.assertEqual(replies, [status])
        self.assertEqual(peer.stdin.getvalue(), b"FES2" + word(1) + write + word(0xffffffff) + word(0))
        self.assertEqual(capture.getvalue(), write)
        for key in ("busy_reads", "status_reads", "pending_reads", "software_memory_reads", "swaps", "writes"):
            self.assertEqual(stats[key], 1)
        with self.assertRaisesRegex(ValueError, "lost card status"):
            sst1_live.relay(io.BytesIO(query), replies.append, peer)

    def test_receipt(self):
        raw = struct.pack("<III", 0x120, 0, 0xffffffff)
        peer = "import sys; assert sys.stdin.buffer.read()==%r; print(1)" % (
            b"FES1" + struct.pack("<I", 1) + raw + bytes(4),)
        self.assertEqual(stream.transfer(io.BytesIO(raw), [sys.executable, "-c", peer]), 1)
        for reply in ("print(0)", "print(1);sys.exit(1)"):
            with self.assertRaises(ValueError):
                stream.transfer(io.BytesIO(raw), [sys.executable, "-c", "import sys;sys.stdin.buffer.read();" + reply])
