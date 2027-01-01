"""Host-only tests of DOSBox-X tap framing and the receipt protocol."""
import io
from types import SimpleNamespace
import struct
import sys
import unittest
from unittest import mock

from boards.de25nano.voodoo import sst1_guest as guest, sst1_live, sst1_send as stream


class BridgeTests(unittest.TestCase):
    def test_guest_stops_at_checkpoint(self):
        def rec(addr):
            return guest.RECORD.pack(addr, 1, 0xffffffff)

        keep = rec(0x110) + rec(0x800000) + rec(0x928)
        discard = rec(0x400000) + rec(0x80) + rec(0x124) + rec(0x528)
        warm = rec(0x124) + rec(0x128) + rec(0x80) + rec(0x128)
        bar = keep + discard + warm + rec(0x104) + rec(0x128)
        self.assertEqual(guest.setup(io.BytesIO(bar), 3), keep+warm)
        for data, n in [(bar, 1), (bar, 5), (bar[:-1], 4), (rec(3)+bar, 3)]:
            with self.assertRaises(ValueError):
                guest.setup(io.BytesIO(data), n)

    def test_guest_setup_retains_last_parameters_in_order(self):
        def rec(addr, data=1, mask=0xffffffff):
            return guest.RECORD.pack(addr, data, mask)

        swap = rec(0x128)
        # The same upper-aperture parameter selects a different slot
        # after fbiInit3. Palette and texture writes can have side effects.
        xy = 0x200024
        prior = rec(xy, 2) + rec(0x21c, 1)
        palette = rec(0x334, 9) + rec(0x334, 10)
        uploads = rec(0x800000) + rec(0x800000, 2)
        other = rec(0x88) + rec(0x824) + rec(0x424)
        tail = rec(8) * 2 + rec(0x80) + swap + rec(8) * 2 + rec(0x100) + swap
        # Cross an input block and a discarded swap. Only the original
        # draw commands and overwritten parameter values may disappear.
        bar = (rec(xy) * 16385 + prior + rec(8, 3) + palette + rec(xy, 4) + swap +
               other + rec(xy, 5) + uploads + rec(8, 6) + rec(0x124) + swap + tail)
        expected = prior + palette + other + rec(xy, 5) + uploads + rec(8, 6) + tail
        limit = len(expected) // guest.RECORD.size
        with mock.patch.object(guest, "MAX_SETUP", limit):
            self.assertEqual(guest.setup(io.BytesIO(bar), 4), expected)
            with self.assertRaisesRegex(ValueError, "overlaps checkpoint"):
                guest.setup(io.BytesIO(rec(0x110) + bar), 4)
        with self.assertRaisesRegex(ValueError, "non-dword"):
            guest.setup(io.BytesIO(rec(xy, 3, 0xff) + bar), 4)

    def test_guest_header_and_timer(self):
        raw = guest.CHECKPOINT.pack(0x31504358, 0x1010, 0x202, 0x28, *range(8), 0x037f, 2)
        bar = guest.RECORD.pack(0x128, 1, 0xffffffff) * 2
        text = (0x1000, 0x2000)
        data = raw + struct.pack("<I", 37) + bytes(guest.RAM-4)
        for mode in (False, True):
            prefix, header, ram = guest.pack(io.BytesIO(bar), io.BytesIO(data), text, 0, 13, mode)
            self.assertEqual(prefix, bar)
            self.assertEqual(guest.HEADER.unpack(header)[:19],
                             (0x32335846, 0x1010, 0x202, 0x28, *range(8), 0x037f, *text, 0, 37, 13, int(mode)))
            self.assertEqual(len(ram), guest.RAM)
        for bounds, addr in [(text, 0x1010), (text, 5), ((0, 0x1010), 0x2000)]:
            with self.assertRaises(ValueError):
                guest.pack(io.BytesIO(bar), io.BytesIO(data), bounds, addr, 13, False)
        with self.assertRaisesRegex(ValueError, "32 MiB"):
            guest.pack(io.BytesIO(bar), io.BytesIO(raw), text, 0, 13, False)

    def test_guest_mid_period_checkpoint(self):
        state = guest.CHECKPOINT.pack(0x31504358, 0x1010, 0x202, 0x28, *range(8), 0x037f, 2)
        bar = guest.RECORD.pack(0x128, 1, 0xffffffff) * 2
        text = (0x1000, 0x2000)
        with mock.patch.object(guest, "RAM", 16384):
            for ticks in (0, 1, 37, 0xffffffff):
                memory = struct.pack("<I", ticks) + bytes(guest.RAM-4)
                plain = guest.pack(io.BytesIO(bar), io.BytesIO(state + memory), text, 0, 13, True)
                prefix, header, ram = guest.pack(io.BytesIO(bar), io.BytesIO(state + memory),
                                                 text, 0, 13, True, phase=1)
                self.assertEqual((prefix, ram), (bar, memory))
                words = list(guest.HEADER.unpack(plain[1]))
                self.assertEqual(words[16], ticks)
                words[16] = (ticks - 1) & 0xffffffff
                self.assertEqual(header, guest.HEADER.pack(*words))
            for mode, phase in [(False, 1), (True, -1), (True, 2)]:
                with self.assertRaisesRegex(ValueError, "phase"):
                    guest.pack(io.BytesIO(bar), io.BytesIO(state + memory), text, 0, 13, mode, phase=phase)
        argv = ["pack", "bar", "state", "out", "--text", "0", "16", "--timer", "64", "--frames", "2"]
        for value in ("0", "1"):
            error = io.StringIO()
            with mock.patch.object(sys, "argv", argv + ["--throughput-phase", value]), \
                    mock.patch.object(sys, "stderr", error), self.assertRaises(SystemExit) as raised:
                guest.main()
            self.assertEqual(raised.exception.code, 2)
            self.assertIn("--throughput-phase requires --throughput", error.getvalue())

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
