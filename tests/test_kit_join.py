from __future__ import annotations

from contextlib import redirect_stderr, redirect_stdout
import fcntl
import io
import json
import os
from pathlib import Path
import struct
import sys
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/powerboat"))
sys.path.insert(0, str(ROOT / "scripts"))

import de25_pool as pool  # noqa: E402
import de25_restore  # noqa: E402
import kit_join  # noqa: E402

TARGET = "376d5779-20bc-472d-aa51-a918d0aec229"
MAC = "02:63:08:25:44:61"
ADDRESS = "192.168.10.13"
NEW_TARGET = "d35f9beb-6969-4f16-841a-1334e70d31d5"
BOARD, OTHER_BOARD = "0123456789abcdef", "fedcba9876543210"


def answer(target: str) -> bytes:
    """A DNS-SD answer: PTR, SRV and TXT, with a compressed name."""
    name = b"\x08_fogcast\x04_tcp\x05local\x00"
    texts = b"".join(bytes([len(t)]) + t.encode() for t in ("protocol=1", f"target_id={target}", "mesh=1.0"))
    record = lambda kind, data: b"\xc0\x0c" + struct.pack("!HHIH", kind, 1, 120, len(data)) + data  # noqa: E731
    return (struct.pack("!6H", 0, 0x8400, 1, 1, 0, 2) + name + struct.pack("!2H", 12, 1)
            + record(12, b"\x03kit\xc0\x0c") + record(33, b"\0\0\0\0\x1f\xf6\xc0\x0c") + record(16, texts))


class Kit:
    """What one kit answers to the probe."""

    def __init__(self) -> None:
        self.mode = {"enabled": True, "hold": False}
        self.machine, self.mac, self.boot = "aarch64", MAC, "boot-1"
        self.image, self.software, self.kernel = "a" * 64, "b" * 64, "6.12"
        self.state, self.lease = "idle", "free"
        self.target, self.board_id = TARGET, ""

    def native(self) -> str:
        return f"boot_id={self.boot}\n\nkernel={self.kernel}\n\nmac={self.mac}\n\nmounts\n/dev/loop0 / ext4 ro 0 0\n"

    def output(self) -> str:
        parts = {
            "machine": self.machine + "\n", "dev_mode": json.dumps(self.mode), "target_id": self.target + "\n",
            "board_id": self.board_id, "kit_sw": self.software + "\n",
            "health": json.dumps({"ready": True, "boot_id": self.boot, "artifacts": {"image_sha256": self.image}}),
            "status": json.dumps({"state": self.state}), "lease": json.dumps({"state": self.lease}),
            "native": self.native(),
        }
        return "".join(f"\n@@{key}\n{value}" for key, value in parts.items())


class KitJoinTest(unittest.TestCase):
    def setUp(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for name in ("status", "locks", "baselines"):
            (self.root / name).mkdir()
        kssh = self.root / "kssh"
        # An address gives the probe's answer; a short name runs the pool's command.
        kssh.write_text(f"#!/bin/bash\ncd {self.root}\n"
                        "case $1 in *.*) [ -e answer ] && exec cat answer; exit 255;; esac\n"
                        "[ -e \"joined/$1\" ] || exit 2\n"
                        f"command=$(printf '%s' \"$2\" | sed 's|/media/fat/fogcast|{self.root}|g; "
                        f"s|/sys/class/net/eth0/address|{self.root}/mac|; s|/run/fogcast|{self.root}/run|g')\n"
                        "exec bash -c \"$command\"\n")
        kssh.chmod(0o755)
        environ = patch.dict(os.environ, {
            "DE25_KIT_STATUS_DIR": str(self.root / "status"), "DE25_LOCKS_DIR": str(self.root / "locks"),
            "DE25_BASELINES_DIR": str(self.root / "baselines"), "DE25_JOINED_DIR": str(self.root / "joined"),
            "DE25_KSSH": str(kssh), "DE25_CONDITIONS_DIR": str(self.root / "conditions")})
        environ.start()
        self.addCleanup(environ.stop)
        self.kit = Kit()
        self.status = self.root / "status/joined-de25-NET254461-STATUS.md"
        self.record_file = self.root / "baselines/current-restore-de25-NET254461.json"

    def join(self, address: str = ADDRESS, **others: str) -> str:
        (self.root / "answer").write_text(self.kit.output())
        (self.root / "dev-mode.json").write_text(json.dumps(self.kit.mode))
        (self.root / "mac").write_text(self.kit.mac + "\n")
        out = io.StringIO()
        with redirect_stdout(out):
            self.assertEqual(kit_join.run({self.kit.target: address, **others}), 0)
        return out.getvalue()

    def set_up_again(self, board_id: str) -> None:
        """The same board after a clean install: everything but the board ID is new."""
        self.kit = Kit()
        self.kit.target, self.kit.mac, self.kit.board_id = NEW_TARGET, "02:93:68:dd:ee:96", board_id
        self.kit.boot, self.kit.image, self.kit.software = "boot-9", "d" * 64, "e" * 64

    def pool_files(self) -> list[str]:
        return sorted(path.name for folder in ("status", "baselines", "joined") for path in (self.root / folder).iterdir()
                      if path.suffix != ".lock")

    def job(self, needs_video=False, code: str = "pass", **kwargs) -> tuple[int, str]:
        errors = io.StringIO()
        with redirect_stderr(errors), patch.dict(pool._KEEP_OUT_SEEN, clear=True):
            status = pool.run_job(needs_video, [sys.executable, "-c", code],
                                  queue_dir_override=self.root / "queue", **kwargs)
        return status, errors.getvalue()

    def test_reads_the_id_from_an_announcement(self) -> None:
        data = answer(TARGET)
        self.assertEqual(kit_join.announced_target(data), TARGET)
        self.assertIsNone(kit_join.announced_target(answer("no-id")))
        for size in range(len(data)):
            kit_join.announced_target(data[:size])

    def test_a_kit_in_developer_mode_joins_and_takes_jobs(self) -> None:
        self.assertIn("joined the pool", self.join())
        self.assertEqual((self.root / "joined/461").read_text(), ADDRESS + "\n")
        self.assertEqual(self.join(), "")
        self.assertEqual(self.job()[0], 3)
        code = "import os; assert os.environ['DE25_SERIAL'] == 'NET254461'"
        self.assertEqual(self.job(code=code, joined_kits=True)[0], 0)
        self.assertEqual(self.job("network", only="461")[0], 0)
        self.assertEqual(self.job(True, joined_kits=True)[0], 3)

    def test_known_kits_go_first_and_only_they_have_a_console(self) -> None:
        self.join()
        (self.root / "status/de25-TRWU8CBL-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
        self.assertEqual(pool.eligible_boards(False, joined_kits=True), ("TRWU8CBL", "NET254461"))
        self.assertEqual(pool.eligible_boards(False), ("TRWU8CBL",))
        boards = pool.discover_boards()
        self.assertNotIn("serial", boards["NET254461"]["capabilities"])
        with patch.dict(os.environ, {"DE25_CAPTURE_KITS": "461"}):
            self.assertFalse(pool.is_capture_capable("NET254461"))

    def test_older_pool_copies_do_not_see_it_and_a_lost_record_keeps_jobs_away(self) -> None:
        self.join()
        self.assertEqual(list((self.root / "status").glob("de25-*-STATUS.md")), [])
        self.record_file.unlink()
        self.assertEqual(self.job()[0], 3)
        self.assertIn("it does not answer", self.job(joined_kits=True)[1])

    def test_the_record_passes_the_restore_check(self) -> None:
        self.join()
        record = json.loads(self.record_file.read_text())
        native = self.kit.native()
        state = {
            "kit": "de25-461", "serial": "NET254461", "target_id": TARGET, "boot_id": self.kit.boot,
            "host_health": {"target": {"artifacts": {"image_sha256": self.kit.image},
                                       "software": {"active_bundle": self.kit.software}}},
            "agent_health": {"ready": True}, "agent_status": {"state": "idle"}, "lease": {"state": "free"},
            "native_readonly": native, "native_sha256": record["baseline_state_sha256"],
        }
        self.assertTrue(de25_restore.verify(record, state, state)["passed"])

    def test_hold_silence_and_another_board_keep_jobs_away(self) -> None:
        self.kit.mode["hold"] = True
        self.assertIn("joined the pool", self.join())
        self.assertIn("held by the person at the kit", self.job(joined_kits=True)[1])
        (self.root / "dev-mode.json").unlink()
        self.assertIn("developer mode is off", self.job(joined_kits=True)[1])
        self.kit.mode["hold"] = False
        self.join()
        (self.root / "mac").write_text("02:00:00:00:00:01\n")
        self.assertIn("it does not answer", self.job(joined_kits=True)[1])
        self.join()
        (self.root / "joined/461").unlink()
        self.assertEqual(self.job(joined_kits=True)[0], 3)

    def test_kits_that_must_not_join(self) -> None:
        for key, value, reason in (
                ("mode", {"enabled": False, "hold": False}, "developer mode is off"),
                ("machine", "armv7l", "not a DE25 kit"), ("state", "running", "in use"), ("lease", "held", "in use"),
                ("image", "", "identity is missing"), ("software", "software", "identity is missing")):
            with self.subTest(key):
                self.kit = Kit()
                setattr(self.kit, key, value)
                self.assertIn(reason, self.join())
                self.assertEqual(list((self.root / "status").iterdir()), [])
                self.assertEqual(list((self.root / "baselines").iterdir()), [])
        self.kit = Kit()
        self.assertEqual(self.join("8.8.8.8"), "")

    def test_a_kit_registered_by_hand_is_left_alone(self) -> None:
        record = self.root / "baselines/current-restore-de25-TRWU8CBL.json"
        record.write_text(json.dumps({"target_id": TARGET, "serial": "TRWU8CBL"}))
        before = record.read_text()
        self.assertEqual(self.join(), "")
        self.assertEqual(record.read_text(), before)
        self.assertFalse(self.status.exists())

    def test_a_taken_short_name_is_refused(self) -> None:
        (self.root / "status/de25-TRWU8461-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
        self.assertIn("the short name 461 is taken", self.join())
        self.assertFalse(self.status.exists())

    def test_the_record_follows_what_the_person_does(self) -> None:
        self.join()
        self.kit.boot, self.kit.software = "boot-2", "c" * 64
        self.assertIn("refreshed kit_sw, boot_id, baseline_state_sha256, address", self.join("192.168.10.77"))
        self.assertEqual(json.loads(self.record_file.read_text())["kit_sw"], "c" * 64)
        self.assertEqual((self.root / "joined/461").read_text(), "192.168.10.77\n")
        self.kit.mac = "02:00:00:00:00:01"
        self.assertIn("is not the recorded", self.join())

    def test_a_job_gets_a_record_of_the_kit_as_it_is_now(self) -> None:
        self.join()
        code = f"import json, os; print(json.load(open(os.environ['DE25_RESTORE_BASELINE']))['kit_sw'], file=open({str(self.root / 'seen')!r}, 'w'))"
        self.kit.software = "c" * 64  # its person updated it after the last pass, and released it
        (self.root / "answer").write_text(self.kit.output())
        status, errors = self.job(joined_kits=True, code=code)
        self.assertEqual(status, 0)
        self.assertIn("de25-461: renewed its record: kit_sw", errors)
        self.assertEqual((self.root / "seen").read_text(), "c" * 64 + "\n")
        self.assertNotIn("renewed", self.job(joined_kits=True)[1])

    def test_a_kit_that_cannot_be_read_keeps_its_record_and_the_job_decides(self) -> None:
        self.join()
        before = self.record_file.read_text()
        self.kit.software, self.kit.lease = "c" * 64, "held"
        (self.root / "answer").write_text(self.kit.output())
        status, errors = self.job(joined_kits=True)
        self.assertEqual(status, 0)
        self.assertIn("its record stays as it was: it is in use", errors)
        self.kit.lease, self.kit.mac = "free", "02:00:00:00:00:01"
        (self.root / "answer").write_text(self.kit.output())
        self.assertIn("is not the recorded", self.job(joined_kits=True)[1])
        (self.root / "answer").unlink()
        self.assertIn("does not answer over SSH", self.job(joined_kits=True)[1])
        self.assertEqual(self.record_file.read_text(), before)

    def test_a_kit_in_use_keeps_its_record(self) -> None:
        self.join()
        before = self.record_file.read_text()
        self.kit.boot = "boot-2"
        with open(self.root / "locks/de25-461.lock") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.assertIn("a job has it", self.join())
        self.assertEqual(self.record_file.read_text(), before)

    def test_a_failed_restore_keeps_it_out_until_the_state_matches(self) -> None:
        self.join()
        pool._append_status(self.status, "\n## KIT D25 RESTORE_INCOMPLETE — test\n")
        self.kit.software = "c" * 64
        self.assertIn("another state than the record", self.join())
        self.assertEqual(self.job(joined_kits=True)[0], 3)
        self.kit.software, self.kit.boot, self.kit.kernel = "b" * 64, "boot-2", "6.13"
        before = self.record_file.read_text()
        self.assertIn("another state than the record", self.join())
        self.assertEqual(self.record_file.read_text(), before)
        self.kit.kernel = "6.12"
        self.assertIn("is free again", self.join())
        self.assertEqual(self.job(joined_kits=True)[0], 0)
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        self.assertIn("its status file holds it", self.join())

    def test_a_hold_stays_on_the_board_after_a_clean_install(self) -> None:
        self.kit.board_id = BOARD
        self.join()
        files = self.pool_files()
        pool._append_status(self.status, "\n## KIT D25 HELD (de25-461) — owner deano; reason mine; until none; held now.\n")
        old = json.loads(self.record_file.read_text())
        self.set_up_again(BOARD)
        self.assertIn("it is de25-461 set up again; its status file holds it", self.join("192.168.10.160"))
        self.assertEqual(self.pool_files(), files)
        self.assertEqual(list(pool.discover_boards()), ["NET254461"])
        self.assertEqual(self.job(joined_kits=True)[0], 3)
        self.assertEqual((self.root / "joined/461").read_text(), "192.168.10.160\n")
        record = json.loads(self.record_file.read_text())
        self.assertEqual((record["target_id"], record["mac"], record["joined"]["mac"]), (NEW_TARGET, self.kit.mac, self.kit.mac))
        self.assertEqual(record["kit_sw"], old["kit_sw"])
        self.assertIn("left as it is: its status file holds it", self.join("192.168.10.160"))
        pool._append_status(self.status, "\n## KIT D25 FREE (baseline verified) — released\n")
        self.assertIn("refreshed", self.join("192.168.10.160"))
        self.assertEqual(self.job(joined_kits=True)[0], 0)
        self.assertEqual(self.pool_files(), files)

    def test_a_free_kit_keeps_its_name_after_a_clean_install(self) -> None:
        self.kit.board_id = BOARD
        self.join()
        self.set_up_again(BOARD)
        self.assertIn("it is de25-461 set up again; refreshed", self.join())
        self.assertEqual(list(pool.discover_boards()), ["NET254461"])
        self.assertEqual(self.job(joined_kits=True)[0], 0)

    def test_a_held_kit_gets_its_board_id_on_record(self) -> None:
        self.join()
        self.assertNotIn("board_id", json.loads(self.record_file.read_text()))
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        self.kit.board_id = BOARD
        self.assertIn("its status file holds it", self.join())
        self.assertEqual(json.loads(self.record_file.read_text())["board_id"], BOARD)
        self.kit.board_id = ""  # not read this time: the record keeps it
        self.join()
        self.assertEqual(json.loads(self.record_file.read_text())["board_id"], BOARD)

    def test_without_board_ids_no_new_kit_joins_while_a_held_one_is_silent(self) -> None:
        self.join()
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        for board_id in ("", BOARD, "0" * 16, "not an ID"):
            with self.subTest(board_id):
                self.set_up_again(board_id)
                self.assertIn("it may be de25-461 set up again", self.join())
                self.assertEqual(list(pool.discover_boards()), ["NET254461"])
        # The held kit answers too, so this is another one. It has its own address, which here gives the same answer.
        self.assertIn("de25-e96", self.join(**{TARGET: "8.8.8.8"}) + str(pool.discover_boards()["NETDDEE96"]["kit_id"]))

    def test_another_board_joins_beside_a_silent_held_one(self) -> None:
        self.kit.board_id = BOARD
        self.join()
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        self.set_up_again(OTHER_BOARD)
        self.assertIn("joined the pool", self.join())
        self.assertEqual(sorted(pool.discover_boards()), ["NET254461", "NETDDEE96"])

    def test_a_silent_kit_that_is_not_held_stops_nobody(self) -> None:
        self.join()
        self.set_up_again("")
        self.assertIn("joined the pool", self.join())

    def test_two_kits_with_one_board_id_and_a_moved_card_stay_out(self) -> None:
        self.kit.board_id = BOARD
        self.join()
        before = self.record_file.read_text()
        first = self.kit
        self.set_up_again(BOARD)
        self.assertIn("it has the board ID of de25-461", self.join(**{TARGET: "8.8.8.8"}))
        self.kit = first
        self.kit.board_id = OTHER_BOARD
        self.assertIn("its card is in another board", self.join())
        (self.root / "answer").write_text(self.kit.output())
        self.assertIn("its card is in another board", self.job(joined_kits=True)[1])
        self.assertEqual(self.record_file.read_text(), before)


if __name__ == "__main__":
    unittest.main()
