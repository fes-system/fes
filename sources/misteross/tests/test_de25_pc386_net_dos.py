"""Assemble DE25 pc386 DOS network drivers (FESPKT.COM, NETTEST.COM) with pinned NASM."""
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
DOS_DIR = ROOT / "boards/de25nano/pc386/dos"


def find_nasm() -> str | None:
    found = shutil.which("nasm")
    if found:
        return found
    for candidate in Path("/home/deano/.gemini/antigravity/worktrees").glob(
            "**/nasm-2.16.03/nasm"):
        if candidate.is_file():
            return str(candidate)
    return None


class De25Pc386NetDosTest(unittest.TestCase):
    def test_assemble_fespkt_and_nettest(self):
        nasm = find_nasm()
        if nasm is None:
            self.skipTest("nasm not available in environment")
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            fespkt = tmp_path / "FESPKT.COM"
            nettest = tmp_path / "NETTEST.COM"
            for src, out in ((DOS_DIR / "fespkt.asm", fespkt), (DOS_DIR / "nettest.asm", nettest)):
                res = subprocess.run([nasm, "-Werror", "-f", "bin", "-o", str(out), str(src)],
                                     capture_output=True, text=True, check=False)
                self.assertEqual(res.returncode, 0, f"{src.name} failed:\n{res.stdout}\n{res.stderr}")
            data = fespkt.read_bytes()
            # Entry jumps past init_main (3 bytes), followed immediately by
            # pkt_entry: jmp short (2 bytes) + nop (1 byte) + "PKT DRVR\0".
            self.assertEqual(data[0], 0xE9)
            self.assertEqual(data[3:5], b"\xEB\x0A")
            self.assertEqual(data[5], 0x90)
            self.assertEqual(data[6:15], b"PKT DRVR\x00")
            self.assertLess(len(data), 4096)
            self.assertLess(len(nettest.read_bytes()), 8192)


if __name__ == "__main__":
    unittest.main()
