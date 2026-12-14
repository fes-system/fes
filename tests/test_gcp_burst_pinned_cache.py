"""Pin selection for the GCP burst toolchain sync.

The helper prints ``tools/<tool>/<key>`` directories whose ready.json pin is
in a checkout toolchain.lock. These tests build a fake cache and a fake
checkout; they do not copy a real toolchain tree.
"""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import time
import tomllib
from pathlib import Path
import unittest


REPO = Path(__file__).resolve().parents[1]
HELPER = REPO / "scripts/gcp-burst/pinned_cache_paths.py"
REAL_LOCK = REPO / "sources/misteross/toolchain.lock"
SYNC = REPO / "scripts/gcp-burst/sync-from-powerboat.sh"
PROBE_PATH = REPO / "scripts/gcp-burst/cache_prune_probe.py"
DISPLAY_LOCK = REPO / "sources/misteross/boards/de25nano/display/vendor.lock.toml"


def load_probe():
    spec = importlib.util.spec_from_file_location("cache_prune_probe", PROBE_PATH)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def run_helper(repo, cache, *args):
    return subprocess.run(
        [sys.executable, str(HELPER), "--repo", str(repo), "--cache", str(cache), *args],
        capture_output=True, text=True)


def tool_pin(lock_text, tool):
    section = tomllib.loads(lock_text)["tool"][tool]
    return {"repo": section["repo"], "commit": section["commit"]}


def write_ready(directory, tool, key, pin, sources=None):
    directory.mkdir(parents=True)
    manifest = {
        "schema": 2,
        "key": key,
        "tool": tool,
        "directory": "/opt/tool",
        "install": "/opt/tool/install",
        "evidence": "/opt/tool/evidence",
        "build": {"pin": pin, "sources": sources or {}},
        "record": {},
        "files": {},
    }
    (directory / "ready.json").write_text(json.dumps(manifest), encoding="utf-8")


class PinnedCacheTests(unittest.TestCase):
    def run_sync_with_remote_snapshot(self, mode, extra_env=None):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_bin = root / "bin"
            fake_bin.mkdir()
            fake_home = root / "home"
            fake_home.mkdir()
            key = "a" * 64
            ssh_log = root / "ssh.log"
            ssh = fake_bin / "ssh"
            ssh.write_text("""#!/usr/bin/env bash
set -eu
remote=${!#}
printf '%s\\n' "$remote" >> "$FAKE_SSH_LOG"
case "$remote" in
  true) exit 0 ;;
  *"python3 -"*)
    cat >/dev/null
    if [ -n "${FAKE_PROBE_LINE:-}" ]; then
      printf '%s\\n' "$FAKE_PROBE_LINE"
    else
      printf 'tools/yosys/%s\\n' "$FAKE_CACHE_KEY"
    fi
    ;;
  *"tar --null"*)
    tar --null -czf - -T /dev/null
    ;;
  *"ready.json"*)
    if [ "$FAKE_SNAPSHOT_MODE" = "failed-listing" ]; then
      printf 'tools/yosys/%s/ready.json\\n' "$FAKE_CACHE_KEY"
      exit 23
    fi
    if [ "$FAKE_SNAPSHOT_MODE" = "no-ready" ]; then
      exit 0
    fi
    printf 'tools/yosys/%s/ready.json\\0' "$FAKE_CACHE_KEY"
    ;;
  *"mkdir"*|*"chmod"*|*"rm -f /tmp/fes-keepawake"*|*"touch /tmp/fes-keepawake"*)
    echo "remote write: $remote" >&2
    exit 97
    ;;
  *) exit 0 ;;
esac
""", encoding="utf-8")
            ssh.chmod(0o755)
            for name, body in {
                "rsync": "#!/usr/bin/env bash\nprintf '%s\\n' \"rsync $*\" >> \"$FAKE_SSH_LOG\"\necho 'remote write: rsync' >&2\nexit 97\n",
                "sha256sum": "#!/usr/bin/env bash\ncat >/dev/null\nexit 0\n",
            }.items():
                command = fake_bin / name
                command.write_text(body, encoding="utf-8")
                command.chmod(0o755)
            env = os.environ.copy()
            env.update({
                "PATH": str(fake_bin) + os.pathsep + env.get("PATH", ""),
                "HOME": str(fake_home),
                "FES_DE25_VENDOR_ARCHIVE": str(root / "unused-vendor.zip"),
                "FAKE_CACHE_KEY": key,
                "FAKE_SNAPSHOT_MODE": mode,
                "FAKE_SSH_LOG": str(ssh_log),
            })
            if extra_env:
                env.update(extra_env)
            command = ["bash", str(SYNC), "--dry-run"]
            if mode != "sync":
                command.insert(2, "--prune")
            result = subprocess.run(
                command, cwd=REPO, env=env, capture_output=True, text=True, timeout=60)
            log = ssh_log.read_text(encoding="utf-8") if ssh_log.exists() else ""
            for forbidden in ("mkdir", "chmod", "rm -f /tmp/fes-keepawake",
                              "touch /tmp/fes-keepawake", "rsync "):
                self.assertNotIn(forbidden, log, result.stdout + result.stderr)
            return result

    def test_only_locked_pins_are_selected(self):
        lock_text = REAL_LOCK.read_text(encoding="utf-8")
        yosys = tool_pin(lock_text, "yosys")
        nextpnr = tool_pin(lock_text, "nextpnr")
        mistral = tool_pin(lock_text, "mistral")
        current = "a" * 64
        stale = "b" * 64
        routed = "c" * 64
        wrong_source = "d" * 64
        bare = "e" * 64
        other = "f" * 64
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            (repo / "cores" / "other").mkdir(parents=True)
            (repo / "toolchain.lock").write_text(lock_text, encoding="utf-8")
            other_lock = lock_text.replace(yosys["commit"], "0123456789abcdef" * 2 + "01234567", 1)
            self.assertNotEqual(other_lock, lock_text)
            (repo / "cores" / "other" / "toolchain.lock").write_text(other_lock, encoding="utf-8")
            cache = root / "cache"
            write_ready(cache / "tools" / "yosys" / current, "yosys", current, yosys)
            write_ready(cache / "tools" / "yosys" / stale, "yosys", stale,
                        {"repo": yosys["repo"], "commit": "f" * 40})
            write_ready(cache / "tools" / "nextpnr" / routed, "nextpnr", routed, nextpnr,
                        {"mistral": mistral})
            write_ready(cache / "tools" / "nextpnr" / wrong_source, "nextpnr", wrong_source, nextpnr,
                        {"mistral": {"repo": mistral["repo"], "commit": "e" * 40}})
            (cache / "tools" / "verilator" / bare).mkdir(parents=True)
            write_ready(cache / "slots" / "yosys" / current, "yosys", current, yosys)
            (cache / "tools" / "yosys" / "not-a-key").mkdir()
            (cache / "tools" / "openfpgaloader").mkdir()
            (cache / "tools" / "openfpgaloader" / ("9" * 64)).symlink_to(cache / "tools" / "yosys" / current)
            other_pin = tool_pin(other_lock, "yosys")
            write_ready(cache / "tools" / "yosys" / other, "yosys", other, other_pin)
            # A listed remote directory with no ready.json is unpinned. A
            # listed directory whose ready.json matches a lock is not.
            listed = root / "dirs.txt"
            listed.write_text(
                f"tools/yosys/{current}\n"
                f"tools/mistral/{'1' * 64}\n"
                "slots/legacy\n"
                f"tools/yosys/{'../' + current}\n",
                encoding="utf-8")
            selected = run_helper(repo, cache)
            self.assertEqual(selected.returncode, 0, selected.stderr)
            pinned = set(selected.stdout.splitlines())
            self.assertEqual(pinned, {
                f"tools/yosys/{current}",
                f"tools/yosys/{other}",
                f"tools/nextpnr/{routed}",
            })
            unpinned = run_helper(repo, cache, "--unpinned", "--dirs-from", str(listed))
            self.assertEqual(unpinned.returncode, 0, unpinned.stderr)
            dropped = set(unpinned.stdout.splitlines())
            self.assertIn(f"tools/yosys/{stale}", dropped)
            self.assertIn(f"tools/nextpnr/{wrong_source}", dropped)
            self.assertIn(f"tools/verilator/{bare}", dropped)
            self.assertIn(f"tools/mistral/{'1' * 64}", dropped)
            self.assertNotIn(f"tools/yosys/{current}", dropped)
            self.assertFalse(any(path.startswith("slots/") for path in pinned | dropped))
            self.assertFalse(any("not-a-key" in path or ".." in path for path in pinned | dropped))

    def test_no_locks_and_an_invalid_lock_fail_closed(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cache = root / "cache"
            cache.mkdir()
            (cache / "tools" / "yosys" / ("a" * 64)).mkdir(parents=True)
            missing = run_helper(root / "empty", cache)
            self.assertEqual(missing.returncode, 1)
            self.assertEqual(missing.stdout, "")
            self.assertIn("pinned-cache:", missing.stderr)
            self.assertIn("no toolchain.lock", missing.stderr)
            repo = root / "bad"
            repo.mkdir()
            (repo / "toolchain.lock").write_text("tool = 1\n", encoding="utf-8")
            invalid = run_helper(repo, cache)
            self.assertEqual(invalid.returncode, 1)
            self.assertEqual(invalid.stdout, "")
            self.assertIn("pinned-cache:", invalid.stderr)

    def test_the_checkout_locks_parse_without_copying(self):
        with tempfile.TemporaryDirectory() as cache:
            result = run_helper(REPO, cache)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "")

    def test_the_sync_script_copies_pins_and_the_locked_vendor_archive(self):
        script = SYNC.read_text(encoding="utf-8")
        digest = tomllib.loads(DISPLAY_LOCK.read_text(encoding="utf-8"))["archive"]["sha256"]
        self.assertNotIn(digest, script)
        self.assertIn("load_de25_vendor_archive", script)
        self.assertIn("--files-from", script)
        self.assertIn("--prune", script)
        self.assertIn("--prune-min-age", script)
        self.assertIn("cache_prune_probe.py", script)
        self.assertIn("--dry-run", script)
        self.assertIn("--vendor-archive", script)
        self.assertIn("FES_DE25_VENDOR_ARCHIVE", script)
        self.assertIn("/data/fes-vendor/de25", script)
        self.assertIn("chmod 444", script)
        self.assertIn("sha256sum -c", script)
        self.assertIn("/home/deano/hil-assets/de25-kit-software-base/build-20261121/cache", script)
        self.assertIn("slots/", script)
        self.assertLess(script.index("pinned_cache_paths.py"), script.index("Syncing Quartus"))
        self.assertLess(script.index("sha256sum -c"), script.index("Syncing Quartus"))
        self.assertLess(
            script.index("not touching /tmp/fes-keepawake"),
            script.index("touch /tmp/fes-keepawake"))
        cache_line = next(line for line in script.splitlines() if line.startswith("RSYNC_CACHE="))
        quartus_line = next(line for line in script.splitlines() if line.startswith("RSYNC_QUARTUS="))
        self.assertNotIn("--delete", cache_line)
        self.assertIn("--delete", quartus_line)
        self.assertIn("install-quartus-prune-timer.sh", script)
        self.assertIn("would install fes-quartus-prune.timer", script)
        installer = REPO / "scripts/gcp-burst/install-quartus-prune-timer.sh"
        provision = (REPO / "scripts/gcp-burst/provision-cloud-shell.sh").read_text(encoding="utf-8")
        self.assertIn("fes-quartus-prune.timer", provision)
        self.assertIn("Persistent=true", provision)
        for script_path in (SYNC, installer, REPO / "scripts/gcp-burst/provision-cloud-shell.sh"):
            checked = subprocess.run(["bash", "-n", str(script_path)], capture_output=True, text=True)
            self.assertEqual(checked.returncode, 0, checked.stderr)

    def test_prune_stops_when_remote_ready_listing_fails(self):
        result = self.run_sync_with_remote_snapshot("failed-listing")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertNotIn("would remove:", result.stdout)

    def test_prune_stops_when_ready_snapshot_is_partial(self):
        result = self.run_sync_with_remote_snapshot("partial-snapshot")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("incomplete remote ready.json snapshot", result.stderr)
        self.assertNotIn("would remove:", result.stdout)

    def test_prune_is_prune_only_and_skips_young_or_busy_entries(self):
        key = "a" * 64
        young = self.run_sync_with_remote_snapshot("no-ready", {
            "FAKE_PROBE_LINE": f"tools/yosys/{key}\t{time.time():.6f}\t0",
        })
        self.assertEqual(young.returncode, 0, young.stderr)
        self.assertIn("Prune-only", young.stdout)
        self.assertIn("not touching /tmp/fes-keepawake", young.stdout)
        self.assertNotIn("would rsync", young.stdout)
        self.assertNotIn("keepawake", young.stdout.replace("not touching /tmp/fes-keepawake", ""))
        self.assertNotIn("would remove:", young.stdout)
        self.assertIn("days old", young.stderr)

        busy = self.run_sync_with_remote_snapshot("no-ready", {
            "FAKE_PROBE_LINE": f"tools/yosys/{key}\t1.000000\t1",
        })
        self.assertEqual(busy.returncode, 0, busy.stderr)
        self.assertNotIn("would remove:", busy.stdout)
        self.assertIn("in use", busy.stderr)

        old = self.run_sync_with_remote_snapshot("no-ready", {
            "FAKE_PROBE_LINE": f"tools/yosys/{key}\t1.000000\t0",
        })
        self.assertEqual(old.returncode, 0, old.stderr)
        self.assertIn(f"would remove: tools/yosys/{key}", old.stdout)
        self.assertNotIn("would rsync", old.stdout)
        self.assertNotIn("would touch", old.stdout)

    def test_sync_dry_run_still_reports_rsync_and_keepawake(self):
        result = self.run_sync_with_remote_snapshot("sync")
        self.assertEqual(result.returncode, 0, result.stderr)
        for phrase in ("dry-run: would rsync", "mkdir -p /data/fes-vendor/de25",
                       "would touch /tmp/fes-keepawake", "would rm -f /tmp/fes-keepawake"):
            self.assertIn(phrase, result.stdout, result.stderr)
        self.assertNotIn("Prune-only", result.stdout)

    def test_prune_min_age_rejects_a_negative_value_before_ssh(self):
        result = subprocess.run(
            ["bash", str(SYNC), "--prune", "--prune-min-age", "-1"],
            cwd=REPO, capture_output=True, text=True, timeout=60)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn("non-negative", result.stderr)
        self.assertNotIn("Checking SSH", result.stdout)


class CachePruneProbeTests(unittest.TestCase):
    def test_select_requires_age_and_a_known_idle_state(self):
        probe = load_probe()
        now = 1_700_000_000.0
        old = now - 20 * 86400
        young = now - 2 * 86400
        records = probe.parse_records(
            f"tools/yosys/{'4' * 64}\t{old:.6f}\t0\n"
            f"tools/yosys/{'d' * 64}\t{young:.6f}\t0\n"
            f"tools/yosys/{'e' * 64}\t{old:.6f}\t1\n"
            f"tools/yosys/{'a' * 64}\t\t0\n"
            f"tools/yosys/{'b' * 64}\t{old:.6f}\n"
        )
        eligible, kept = probe.select_prunable(
            [f"tools/yosys/{'4' * 64}", f"tools/yosys/{'d' * 64}",
             f"tools/yosys/{'e' * 64}", f"tools/yosys/{'a' * 64}",
             f"tools/yosys/{'b' * 64}", f"tools/yosys/{'c' * 64}"],
            records, min_age_days=14, now=now)
        self.assertEqual(eligible, [f"tools/yosys/{'4' * 64}"])
        reasons = dict(kept)
        self.assertIn("min age", reasons[f"tools/yosys/{'d' * 64}"])
        self.assertEqual(reasons[f"tools/yosys/{'e' * 64}"], "in use")
        self.assertEqual(reasons[f"tools/yosys/{'a' * 64}"], "age unknown")
        self.assertEqual(reasons[f"tools/yosys/{'b' * 64}"], "open state unknown")
        self.assertEqual(reasons[f"tools/yosys/{'c' * 64}"], "not in the remote probe")

    def test_newest_mtime_uses_the_newest_file_and_ignores_symlinks(self):
        probe = load_probe()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "tools" / "yosys" / ("a" * 64)
            nested = root / "result" / "package-out"
            nested.mkdir(parents=True)
            old = nested / "manifest.toml"
            old.write_text("old\n", encoding="utf-8")
            recent = root / "ready.json"
            recent.write_text("{}\n", encoding="utf-8")
            now = time.time()
            os.utime(old, (now - 40 * 86400, now - 40 * 86400))
            os.utime(root, (now - 40 * 86400, now - 40 * 86400))
            os.utime(recent, (now - 3600, now - 3600))
            (root / "escape").symlink_to("/tmp")
            newest = probe.newest_mtime(root)
            self.assertIsNotNone(newest)
            self.assertGreater(newest, now - 7200)

    def test_path_in_use_sees_another_process_open_file(self):
        probe = load_probe()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "held.txt").write_text("open\n", encoding="utf-8")
            child = subprocess.Popen(
                [sys.executable, "-c",
                 "import os,sys,time; os.read(0,1); time.sleep(30)"],
                stdin=subprocess.PIPE, cwd=root)
            try:
                deadline = time.time() + 5
                seen = False
                while time.time() < deadline:
                    if probe.path_in_use(root) is True:
                        seen = True
                        break
                    time.sleep(0.05)
                self.assertTrue(seen)
            finally:
                if child.stdin is not None:
                    child.stdin.close()
                child.kill()
                child.wait(timeout=5)
            self.assertIs(probe.path_in_use(root), False)

    def test_delete_rechecks_age_and_refuses_an_unexpected_path(self):
        probe = load_probe()
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            cache = home / "fes-toolchain-cache"
            old_dir = cache / "tools" / "yosys" / ("4" * 64)
            young_dir = cache / "tools" / "yosys" / ("d" * 64)
            old_dir.mkdir(parents=True)
            young_dir.mkdir(parents=True)
            now = time.time()
            os.utime(old_dir, (now - 30 * 86400, now - 30 * 86400))
            os.utime(young_dir, (now - 3600, now - 3600))
            previous = os.environ.get("HOME")
            os.environ["HOME"] = str(home)
            try:
                code = probe.delete_paths(
                    [f"tools/yosys/{'4' * 64}", f"tools/yosys/{'d' * 64}"],
                    min_age_days=14, now=now)
                refused = probe.delete_paths(["../fes-toolchain-cache"],
                                              min_age_days=14, now=now)
            finally:
                if previous is None:
                    os.environ.pop("HOME", None)
                else:
                    os.environ["HOME"] = previous
            self.assertEqual(code, 0)
            self.assertEqual(refused, 1)
            self.assertFalse(old_dir.exists())
            self.assertTrue(young_dir.exists())


if __name__ == "__main__":
    unittest.main()
