"""Independent checks of the bounded core-data record and GP wire fixtures."""
import hashlib
import json
from pathlib import Path
import struct
import unittest

ROOT = Path(__file__).resolve().parents[1]
FIXTURES = ROOT / "testdata/core-persistence-v1"


def decode_record(data, core_id):
    if not 81 <= len(data) <= 688 or data[:8] != b"FESDATA1":
        raise ValueError("invalid envelope")
    if hashlib.sha256(data[:-32]).digest() != data[-32:]:
        raise ValueError("checksum")
    if data[8:40] != hashlib.sha256(core_id.encode()).digest():
        raise ValueError("core identity")
    length, major, minor, count = struct.unpack_from("<HHHH", data, 40)
    if not 1 <= length <= 96 or not 1 <= count <= 256:
        raise ValueError("length")
    if len(data) != 48 + length + count * 2 + 32:
        raise ValueError("length")
    if data[48:48+length] != b"fes.pong.progress" or (major, minor, count) != (1, 0, 2):
        raise ValueError("layout")
    words = list(struct.unpack_from("<HH", data, 48 + length))
    if words[0] > 2:
        raise ValueError("setting")
    return words


def decode_game_record(data, core_id, game_id):
    """fes.computer record keyed by core and game, layout fes.pc386.machine 1.0."""
    if not 113 <= len(data) <= 720 or data[:8] != b"FESGAME1":
        raise ValueError("invalid envelope")
    if hashlib.sha256(data[:-32]).digest() != data[-32:]:
        raise ValueError("checksum")
    if data[8:40] != hashlib.sha256(core_id.encode()).digest():
        raise ValueError("core identity")
    if data[40:72] != hashlib.sha256(game_id.encode()).digest():
        raise ValueError("game identity")
    length, major, minor, count = struct.unpack_from("<HHHH", data, 72)
    if not 1 <= length <= 96 or not 1 <= count <= 256 or len(data) != 112 + length + count * 2:
        raise ValueError("length")
    if data[80:80+length] != b"fes.pc386.machine" or (major, minor, count) != (1, 0, 72):
        raise ValueError("layout")
    words = list(struct.unpack_from("<72H", data, 80 + length))
    preset, frequency, profile, turbo, base, irq, dma, gameport = words[:8]
    if preset > 7 or profile > 1 or turbo > 1 or gameport > 2 or dma != 1:
        raise ValueError("setting")
    if frequency and (not preset or not 10 <= frequency <= 1000):
        raise ValueError("frequency")
    if base not in (0x220, 0x240) or irq not in (2, 3, 5, 7):
        raise ValueError("sound blaster")
    return words


def decode_settings_record(data, core_id, game_id, layout, limits):
    """fes.computer record keyed by core and game: two settings words, then two reserved."""
    if not 113 <= len(data) <= 720 or data[:8] != b"FESGAME1":
        raise ValueError("invalid envelope")
    if hashlib.sha256(data[:-32]).digest() != data[-32:]:
        raise ValueError("checksum")
    if data[8:40] != hashlib.sha256(core_id.encode()).digest():
        raise ValueError("core identity")
    if data[40:72] != hashlib.sha256(game_id.encode()).digest():
        raise ValueError("game identity")
    length, major, minor, count = struct.unpack_from("<HHHH", data, 72)
    if not 1 <= length <= 96 or not 1 <= count <= 256 or len(data) != 112 + length + count * 2:
        raise ValueError("length")
    if data[80:80+length] != layout.encode() or (major, minor, count) != (1, 0, 4):
        raise ValueError("layout")
    words = list(struct.unpack_from("<4H", data, 80 + length))
    if words[0] > limits[0] or words[1] > limits[1] or words[2] or words[3]:
        raise ValueError("setting")
    return words


class CorePersistenceFixtures(unittest.TestCase):
    def test_settings_records(self):
        for name, layout, limits in (("pcxt-machine.json", "fes.pcxt.machine", (2, 2)),
                                     ("machine-model.json", "fes.machine.model", (15, 15))):
            with self.subTest(fixture=name):
                self.check_settings_records(name, layout, limits)

    def check_settings_records(self, name, layout, limits):
        fixture = json.loads((FIXTURES / name).read_text())
        core, game = fixture["core_id"], fixture["game_id"]
        self.assertEqual(fixture["namespace"], hashlib.sha256(
            b"fes-core-game-data-v1\0" + core.encode() + b"\0" + game.encode()).hexdigest())
        for row in fixture["valid"]:
            data = bytes.fromhex(row["hex"])
            with self.subTest(name=row["name"]):
                self.assertEqual(decode_settings_record(data, core, game, layout, limits), row["words"])
                self.assertEqual(hashlib.sha256(data).hexdigest(), row["revision"])
        self.assertEqual(fixture["valid"][0]["words"], [0, 0, 0, 0])
        for row in fixture["invalid"]:
            with self.subTest(name=row["name"]), self.assertRaises(ValueError):
                decode_settings_record(bytes.fromhex(row["hex"]), core, game, layout, limits)
        self.assertGreaterEqual(len(fixture["invalid"]), 15)

    def test_pc386_machine_records(self):
        fixture = json.loads((FIXTURES / "pc386-machine.json").read_text())
        core, game = fixture["core_id"], fixture["game_id"]
        self.assertEqual(fixture["namespace"], hashlib.sha256(
            b"fes-core-game-data-v1\0" + core.encode() + b"\0" + game.encode()).hexdigest())
        for row in fixture["valid"]:
            data = bytes.fromhex(row["hex"])
            with self.subTest(name=row["name"]):
                self.assertEqual(decode_game_record(data, core, game), row["words"])
                self.assertEqual(hashlib.sha256(data).hexdigest(), row["revision"])
        self.assertEqual(fixture["valid"][0]["words"][:8], [0, 0, 0, 0, 0x220, 7, 1, 0])
        for row in fixture["invalid"]:
            with self.subTest(name=row["name"]), self.assertRaises(ValueError):
                decode_game_record(bytes.fromhex(row["hex"]), core, game)
        self.assertGreaterEqual(len(fixture["invalid"]), 20)

    def test_records_match_independent_decoder(self):
        fixture = json.loads((FIXTURES / "records.json").read_text())
        self.assertEqual(fixture["core_id"], "fes.pong")
        names = set()
        for row in fixture["valid"]:
            names.add(row["name"])
            data = bytes.fromhex(row["hex"])
            with self.subTest(name=row["name"]):
                self.assertEqual(decode_record(data, fixture["core_id"]), row["words"])
                self.assertEqual(hashlib.sha256(data).hexdigest(), row["revision"])
        self.assertEqual(names, {"defaults", "fast-rally", "saturated-rally"})
        for row in fixture["invalid"]:
            with self.subTest(name=row["name"]), self.assertRaises(ValueError):
                decode_record(bytes.fromhex(row["hex"]), fixture["core_id"])
        self.assertGreaterEqual(len(fixture["invalid"]), 10)

    def test_wire_fields_and_toggle_sequence(self):
        fixture = json.loads((FIXTURES / "exchanges.json").read_text())
        toggle = fixture["initial_request_toggle"]
        self.assertFalse(toggle)
        names = set()
        for row in fixture["exchanges"]:
            with self.subTest(name=row["name"]):
                names.add(row["name"])
                fields = row["opcode"] << 24 | row["index"] << 16 | row["argument"]
                self.assertEqual(row["gpo"], [fields | (int(toggle) << 31), fields | (int(not toggle) << 31)])
                toggle = not toggle
                self.assertEqual(row["gpi"], 0xf5000000 | (int(toggle) << 23) | (int(row["error"]) << 22) | row["data"])
        self.assertTrue({"incomplete-commit", "invalid-speed-commit", "freeze", "freeze-again", "snapshot-rally", "resume", "read-after-resume"} <= names)


if __name__ == "__main__":
    unittest.main()
