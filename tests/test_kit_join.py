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
        self.target = TARGET

    def native(self) -> str:
        return f"boot_id={self.boot}\n\nkernel={self.kernel}\n\nmac={self.mac}\n\nmounts\n/dev/loop0 / ext4 ro 0 0\n"

    def output(self) -> str:
        parts = {
            "machine": self.machine + "\n", "dev_mode": json.dumps(self.mode), "target_id": self.target + "\n",
            "kit_sw": self.software + "\n",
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

    def set_up_again(self) -> None:
        """The same board after a clean install: everything it reports is new."""
        self.kit = Kit()
        self.kit.target, self.kit.mac = NEW_TARGET, "02:93:68:dd:ee:96"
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

    def test_no_new_kit_joins_while_a_held_one_is_silent(self) -> None:
        self.join()
        files = self.pool_files()
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        self.set_up_again()
        self.assertIn("it may be de25-461 set up again", self.join())
        self.assertEqual(list(pool.discover_boards()), ["NET254461"])
        self.assertEqual(self.pool_files(), files)
        self.assertEqual(self.job(joined_kits=True)[0], 3)
        pool._append_status(self.status, "\n## KIT D25 FREE (baseline verified) — released\n")
        self.assertIn("joined the pool", self.join())

    def test_a_new_kit_joins_beside_a_held_one_that_answers(self) -> None:
        self.join()
        pool._append_status(self.status, "\n## KIT D25 HELD — test\n")
        self.set_up_again()
        # The held kit is announced too; its address here is not a private one, so nobody asks it.
        self.assertIn("joined the pool", self.join(**{TARGET: "8.8.8.8"}))
        self.assertEqual(sorted(pool.discover_boards()), ["NET254461", "NETDDEE96"])

    def test_a_silent_kit_that_is_not_held_stops_nobody(self) -> None:
        self.join()
        self.set_up_again()
        self.assertIn("joined the pool", self.join())

    def test_preserves_and_validates_usb_serial_binding(self) -> None:
        by_id = self.root / "by-id"
        by_id.mkdir()
        uart_dev = by_id / "usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0"
        uart_dev.write_text("")
        with patch.dict(os.environ, {"DE25_SERIAL_BY_ID_DIR": str(by_id)}):
            (self.root / "answer").write_text(self.kit.output())
            (self.root / "dev-mode.json").write_text(json.dumps(self.kit.mode))
            (self.root / "mac").write_text(self.kit.mac + "\n")
            self.assertEqual(
                kit_join.join(TARGET, "192.0.2.46", kit_join._records(), {TARGET: "192.0.2.46"}, usb_serial="TRWJP4P7"),
                "joined the pool",
            )
            record = json.loads(self.record_file.read_text())
            self.assertEqual(record["usb_serial"], "TRWJP4P7")
            self.assertEqual(record["uart_dev"], str(uart_dev))
            self.assertEqual(record["capabilities"], ["ssh", "serial"])

            # A subsequent daemon refresh on the same boot preserves the verified serial binding.
            self.kit.software = "c" * 64
            (self.root / "answer").write_text(self.kit.output())
            kit_join.run({TARGET: "192.0.2.46"})
            refreshed = json.loads(self.record_file.read_text())
            self.assertEqual(refreshed["usb_serial"], "TRWJP4P7")
            self.assertEqual(refreshed["uart_dev"], str(uart_dev))
            self.assertEqual(refreshed["capabilities"], ["ssh", "serial"])

            # Colliding with another kit's bound serial or a missing device is refused.
            with self.assertRaises(kit_join.Unusable):
                kit_join._validate_serial_binding(
                    "NETDDEE96", "other-target", kit_join._records(), pool.discover_boards(), usb_serial="TRWJP4P7"
                )
            with self.assertRaises(kit_join.Unusable):
                kit_join._validate_serial_binding(
                    "NETDDEE96", "other-target", kit_join._records(), pool.discover_boards(), usb_serial="TRWMISSING"
                )
            # Mismatched usb_serial and uart_dev must be refused (even if the device exists).
            j8g_dev = by_id / "usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0"
            j8g_dev.write_text("")
            with self.assertRaises(kit_join.Unusable):
                kit_join._validate_serial_binding(
                    "NETDDEE96", "other-target", kit_join._records(), pool.discover_boards(),
                    usb_serial="TRWJP4P7", uart_dev=str(j8g_dev),
                )
            # Non-matching by-id path must be refused.
            bad_dev = by_id / "ttyUSB2"
            bad_dev.write_text("")
            with self.assertRaises(kit_join.Unusable):
                kit_join._validate_serial_binding(
                    "NETDDEE96", "other-target", kit_join._records(), pool.discover_boards(),
                    usb_serial="TRWJP4P7", uart_dev=str(bad_dev),
                )

    def test_auto_matches_usb_serial_console_via_nonce_and_clears_on_unplug(self) -> None:
        by_id = self.root / "by-id"
        by_id.mkdir()
        reg_dev = by_id / "usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0"
        other_dev = by_id / "usb-TERASIC_DE25-Nano_TRWOTHER-if02-port0"
        match_dev = by_id / "usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0"
        locked_dev = by_id / "usb-TERASIC_DE25-Nano_TRWLOCKD-if02-port0"
        for dev in (reg_dev, other_dev, match_dev, locked_dev):
            os.mkfifo(dev)
        # Register J8G and bind TRWOTHER to another joined kit so neither is probed.
        (self.root / "status/de25-TRWU8J8G-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
        (self.root / "baselines/current-restore-de25-NETBBBBBB.json").write_text(json.dumps({
            "serial": "NETBBBBBB", "target_id": "other-target", "usb_serial": "TRWOTHER",
            "uart_dev": str(other_dev), "joined": {"mac": "02:00:00:bb:bb:bb"},
        }))
        # Route the simulated kssh /dev/ttyS0 write to match_dev only.
        kssh = self.root / "kssh"
        kssh.write_text(
            f"#!/bin/bash\ncd {self.root}\n"
            f"if [[ \"$2\" == *\"/dev/ttyS0\"* ]]; then [[ -p {match_dev} ]] && exec bash -c \"${{2//\\/dev\\/ttyS0/{match_dev}}}\"; exit 0; fi\n"
            "case $1 in *.*) [ -e answer ] && exec cat answer; exit 255;; esac\n"
            "[ -e \"joined/$1\" ] || exit 2\n"
            f"command=$(printf '%s' \"$2\" | sed 's|/media/fat/fogcast|{self.root}|g; "
            f"s|/sys/class/net/eth0/address|{self.root}/mac|; s|/run/fogcast|{self.root}/run|g')\n"
            "exec bash -c \"$command\"\n"
        )
        kssh.chmod(0o755)
        with patch.dict(os.environ, {"DE25_SERIAL_BY_ID_DIR": str(by_id)}):
            lock_path = self.root / "status/de25-TRWLOCKD-UART.lock"
            with open(lock_path, "w") as held:
                fcntl.flock(held, fcntl.LOCK_EX)
                # Ensure auto-match skips the locked candidate and binds TRWJP4P7.
                self.assertIn("joined the pool", self.join())
            record = json.loads(self.record_file.read_text())
            self.assertEqual(record["usb_serial"], "TRWJP4P7")
            self.assertEqual(record["uart_dev"], str(match_dev))
            self.assertEqual(record["capabilities"], ["ssh", "serial"])
            picked = self.root / "uart-env.txt"
            code = f"import os, pathlib; pathlib.Path({str(picked)!r}).write_text(os.environ['DE25_SERIAL'] + '|' + os.environ['DE25_UART_DEV'])"
            self.assertEqual(self.job(False, code=code, joined_kits=True, needs_serial=True)[0], 0)
            self.assertEqual(picked.read_text(), f"NET254461|{match_dev}")

            # If TRWJP4P7 disappears, has_serial_console immediately turns False and refresh clears the binding.
            match_dev.unlink()
            self.assertFalse(pool.has_serial_console("NET254461"))
            self.assertIn("refreshed", self.join())
            cleared = json.loads(self.record_file.read_text())
            self.assertNotIn("usb_serial", cleared)
            self.assertNotIn("uart_dev", cleared)
            self.assertEqual(cleared["capabilities"], ["ssh"])

            # If TRWJP4P7 is reattached and the kit reboots, re-probing binds it again cleanly.
            os.mkfifo(match_dev)
            self.kit.boot = "boot-2"
            self.assertIn("refreshed", self.join())
            rebound = json.loads(self.record_file.read_text())
            self.assertEqual(rebound["usb_serial"], "TRWJP4P7")
            self.assertEqual(rebound["uart_dev"], str(match_dev))
            self.assertEqual(rebound["capabilities"], ["ssh", "serial"])

    def test_match_serial_console_skips_held_lock(self) -> None:
        by_id = self.root / "by-id"
        by_id.mkdir()
        locked_dev = by_id / "usb-TERASIC_DE25-Nano_TRWLOCKD-if02-port0"
        os.mkfifo(locked_dev)
        lock_path = self.root / "status/de25-TRWLOCKD-UART.lock"
        with open(lock_path, "w") as held:
            fcntl.flock(held, fcntl.LOCK_EX)
            self.assertEqual(
                kit_join.match_serial_console(ADDRESS, {"TRWLOCKD": locked_dev}, status_dir=self.root / "status"),
                ("", ""),
            )


if __name__ == "__main__":
    unittest.main()
