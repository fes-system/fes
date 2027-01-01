"""The kit board (kit_status.py): pool holds, refused joins, and nothing when there is nothing to say."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
TARGET = "6fcaf081-9c70-4690-b9b3-2ad46b0ed1ab"
FREE = "## KIT D25 FREE (baseline verified) — de25-e96; joined 2026-12-30T17:41:46+00:00."


def load():
    spec = importlib.util.spec_from_file_location("kit_status_under_test", ROOT / "scripts/powerboat/kit_status.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module  # its dataclasses look their module up
    try:
        spec.loader.exec_module(module)
    finally:
        del sys.modules[spec.name]
    return module


class KitStatusTests(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory(prefix="fes-kit-status-")
        self.addCleanup(tmp.cleanup)
        self.ks = load()
        self.ledger = Path(tmp.name) / "joined-de25-NETDDEE96-STATUS.md"
        self.journal = ""
        self.kits = [{"key": "A", "name": "Kit A", "ledger": "kitA-STATUS.md", "ssh": "A", "host": "192.168.10.84",
                      "locks": []}]
        for name, value in {"LEDGERS": tmp.name, "HOME": tmp.name, "KITS": self.kits, "lock_holders": dict,
                            "pool_queue": list, "hilq_queue": list, "_quartus_safe": lambda: "skipped",
                            "_verilator_safe": lambda: "skipped"}.items():
            patcher = patch.object(self.ks, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)

    def run_tool(self, command, **_kwargs):
        if command[0] == "systemctl":
            return SimpleNamespace(stdout="c0ffee\n")
        self.assertEqual(command[0], "journalctl")
        self.assertIn("_SYSTEMD_INVOCATION_ID=c0ffee", command)
        return SimpleNamespace(stdout=self.journal)

    def page(self, *headings: str) -> str:
        self.ledger.write_text("# DE25 kit E96\n\n" + "\n\n".join(headings) + "\n")
        with patch.object(self.ks.subprocess, "run", self.run_tool):
            data = self.ks.collect(SimpleNamespace(no_ssh=True, history=10))
        return self.ks.render_html(data, 45)

    def held(self, owner: str, reason: str, until: str = "none", at: str = "2026-12-31T22:45:54+02:00") -> str:
        return f"## KIT D25 HELD (de25-e96) — owner {owner}; reason {reason}; until {until}; held {at}."

    def refusal(self, reason: str, address: str = "192.168.10.160", kit: str = TARGET) -> str:
        return f"kit_join: {kit} at {address} left as it is: {reason}\n"

    def test_a_held_kit_shows_who_holds_it_and_why(self) -> None:
        card = self.page(FREE, self.held("claude-fes-card", "waits for a clean install"))
        row = re.search(r"<dt>Held in the pool</dt><dd class='bad'>(.*?)</dd>", card).group(1)
        self.assertIn("by claude-fes-card: waits for a clean install", row)
        self.assertIn("The hold button on the kit does not end this one.", row)
        self.assertNotIn("<dt>Holder</dt><dd>claude-fes-card", card)

    def test_a_hold_taken_over_shows_its_new_owner_and_its_own_start(self) -> None:
        self.page(FREE, self.held("alice", "bench work"),
                  self.held("bob", "card swap", until="2030-01-02T08:00:00+02:00", at="2026-12-31T23:10:00+02:00"))
        info = self.ks.analyse_kit({"ledger": self.ledger.name, "locks": []}, {}, None, 10)
        self.assertEqual((info["holder"], info["last_bad"]["reason"]), ("bob", "card swap; until 2030-01-02T08:00:00+02:00"))
        self.assertEqual(info["since"].timestamp(), 1798751400)

    def test_a_refused_join_shows_the_address_and_the_reason(self) -> None:
        self.journal = self.refusal("it may be de25-e96 set up again, which is held and silent")
        page = self.page(FREE)
        self.assertIn("Kits that want to join the pool", page)
        self.assertIn("192.168.10.160 (ID 6fcaf081) wants to join; refused because "
                      "it may be de25-e96 set up again, which is held and silent", page)

    def test_nothing_to_say_shows_nothing(self) -> None:
        self.journal = (
            "Starting lander-kitjoin.service\n"
            + self.refusal("a job has it", kit="de25-e96")  # in the pool already: it has a card
            + self.refusal("it may be de25-e96 set up again", "192.168.10.84")  # Kit A
            + self.refusal("it is not a DE25 kit running Linux")
            + self.refusal("developer mode is off")
            + f"kit_join: {TARGET} at 192.168.10.160 joined the pool\n")
        page = self.page(FREE)
        self.assertNotIn("want to join", page)
        self.assertNotIn("wants to join", page)
        self.assertNotIn("Held in the pool", page)
        self.assertIn("<dt>Holder</dt>", page)

    def test_no_join_service_shows_nothing(self) -> None:
        with patch.object(self, "run_tool", lambda *_args, **_kwargs: SimpleNamespace(stdout="\n")):
            self.assertNotIn("want to join", self.page(FREE))

    def test_an_unreadable_journal_is_said_and_does_not_stop_the_page(self) -> None:
        def fail(*_args, **_kwargs):
            raise subprocess.TimeoutExpired("journalctl", 10)
        with patch.object(self, "run_tool", fail):
            page = self.page(FREE)
        self.assertIn("unknown (TimeoutExpired)", page)
        self.assertIn("E96 (NETDDEE96)", page)

    def test_text_from_outside_is_escaped(self) -> None:
        bad = "<script>alert('x')</script><img src=x>"
        self.journal = self.refusal(bad, address="<b>here</b>")
        page = self.page(FREE, self.held("<i>me</i>", bad))
        for raw in ("<script>alert", "<img", "<b>here", "<i>me"):
            self.assertNotIn(raw, page)
        self.assertIn("&lt;script&gt;alert(&#x27;x&#x27;)&lt;/script&gt;", page)
        self.assertIn("by &lt;i&gt;me&lt;/i&gt;: &lt;script&gt;", page)
        self.assertIn("&lt;b&gt;here&lt;/b&gt; (ID 6fcaf081) wants to join", page)

    def test_the_kit_login_comes_from_its_file_only(self) -> None:
        login = Path(self.ks.LEDGERS) / "kit-login"
        commands = []

        def run(command, **_kwargs):
            commands.append(command)
            return SimpleNamespace(returncode=255, stdout="", stderr="no")
        with patch.object(self.ks, "KIT_LOGIN", str(login)), patch.object(self.ks.subprocess, "run", run), \
                patch.object(self.ks.shutil, "which", return_value="/usr/bin/sshpass"):
            self.ks.ssh_check(self.kits[0])
            self.assertEqual([command[0] for command in commands], ["ssh"])
            login.write_text("not-the-real-one\n")
            commands.clear()
            self.ks.ssh_check(self.kits[0])
        self.assertEqual(commands[0][:3], ["sshpass", "-f", str(login)])
        self.assertNotIn("not-the-real-one", " ".join(" ".join(command) for command in commands))


if __name__ == "__main__":
    unittest.main()
