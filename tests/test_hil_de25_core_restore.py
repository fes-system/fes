from __future__ import annotations

import ast
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import textwrap
import time
import tomllib
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[1]
DRIVER = ROOT / "scripts/powerboat/hil-de25-core.sh"
RESTORE_MARKER = 'RESTORE_TOOL="$FES_SOURCE/scripts/de25_restore.py"'
# One successful share per menu start. Back and a fogcast-tenfoot restart each
# begin a new start. A later share in the same start prints the reader error.
ONE_SHARE_READER = r"""#!/bin/sh
echo capture >> "$D/logs/driver.log"
log=$D/logs/driver.log
backs=$(grep -c '^back$' "$log" 2>/dev/null || true)
restarts=$(grep -c '^restart ' "$log" 2>/dev/null || true)
key="$backs:$restarts"
prev=$(cat "$D/share-key" 2>/dev/null || true)
count=0
if [ "$key" = "$prev" ]; then
  count=$(cat "$D/share-count" 2>/dev/null || echo 0)
fi
count=$((count + 1))
printf '%s\n' "$key" > "$D/share-key"
printf '%s\n' "$count" > "$D/share-count"
refuse() {
  echo "DE25 MENU cannot share an unready allocation" >&2
  exit 1
}
if [ "$restarts" = 0 ] && [ "$backs" = 0 ] && [ "${FAIL_FIRST_SHARE:-0}" = 1 ]; then
  refuse
fi
if [ "${FAIL_EVERY_SHARE:-0}" = 1 ]; then
  refuse
fi
if [ "$count" -gt 1 ]; then
  refuse
fi
if [ "$restarts" != 0 ]; then
  printf '%s\n' "$AFTER_RESTART_OCR"
elif [ "$backs" != 0 ]; then
  printf '%s\n' "$AFTER_BACK_OCR"
else
  printf '%s\n' "$START_OCR"
fi
"""
READER_ERROR = "DE25 MENU cannot share an unready allocation"


def ready_status(seq: int = 4) -> str:
    return json.dumps({
        "menu_display": {
            "available": True,
            "displayed_sequence": seq,
            "package_id": "ab" * 32,
            "live": {
                "enabled": True,
                "faulted": False,
                "displayed_sequence": seq,
                "scanout_frame": "matching",
                "recovery_abandoned": False,
            },
        }
    })


class De25CoreRestoreTests(unittest.TestCase):
    def test_copied_runner_resolves_menu_back_source(self) -> None:
        source = DRIVER.read_text()
        function = source[source.index("press_menu_back(){"):source.index("\nrestart_tenfoot(){")]
        with tempfile.TemporaryDirectory(prefix="fes-de25-menu-back-") as temporary:
            root = Path(temporary)
            policy = root / "lander-hilq"
            fes_source = root / "exact-head"
            retained = root / "wt"
            tools = root / "bin"
            for directory in (policy, tools):
                directory.mkdir()
            go = tools / "go"
            go.write_text('#!/bin/sh\npwd\nexit 1\n')
            go.chmod(0o755)
            candidates = [policy / "de25_menu_back", fes_source / "scripts/powerboat/de25_menu_back",
                          retained / "scripts/powerboat/de25_menu_back"]
            for candidate in candidates:
                candidate.mkdir(parents=True)
                (candidate / "go.mod").touch()
                (candidate / "main.go").touch()
            env = {**os.environ, "PATH": str(tools) + os.pathsep + os.environ.get("PATH", ""),
                   "POLICY_DIR": str(policy), "FES_SOURCE": str(fes_source), "ROOT": str(root),
                   "D": str(root), "MENU_BACK_CMD": ""}
            for candidate in candidates:
                result = subprocess.run(["bash", "-c", function + "\npress_menu_back"],
                                        env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 1)
                self.assertEqual(result.stdout.strip(), str(candidate))
                shutil.rmtree(candidate)
            result = subprocess.run(["bash", "-c", function + "\npress_menu_back"],
                                    env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 1)
            self.assertEqual(result.stdout, "")

    def test_nightly_smoke_tools_come_from_this_scripts_checkout(self) -> None:
        source = DRIVER.read_text()
        selection = next(line for line in source.splitlines() if line.startswith("SMOKE_TOOLS="))
        for tool in ("BOOT_SCREEN", "CONFORMANCE"):
            self.assertIn(f'C_{tool}_TOOL="$SMOKE_TOOLS/de25_{tool.lower()}.py"', source)
        script = f'set -euo pipefail\nPOLICY_DIR=/policy/powerboat FES_SOURCE=/head\n{selection}\necho "$SMOKE_TOOLS"'
        for core, tools in (("", "/head/scripts"), ("fes.c64", "/policy/powerboat/..")):
            result = subprocess.run(["bash", "-c", script], env=dict(os.environ, FES_NIGHTLY_CORE=core),
                                    check=True, capture_output=True, text=True)
            self.assertEqual(result.stdout.strip(), tools)

    def test_host_config_names_the_staged_games(self) -> None:
        source = DRIVER.read_text()
        generator = source[source.index('"$SWAP_HOME/.config/fogcast/config.toml" <<'):]
        generator = generator.split("\n", 1)[1].split("\nPY\n", 1)[0]
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            config = root / "config.toml"

            def generated() -> dict:
                subprocess.run([sys.executable, "-c", generator, str(config)], check=True, env=dict(
                    os.environ, FOGCAST_AGENT_TOKEN="a" * 32, FOGCAST_BUNDLED_DIR="/fw", ADDR="192.0.2.1",
                    TARGET_ID="t", HIL_GAMES=str(root)))
                return tomllib.loads(config.read_text())

            other = generated()
            self.assertEqual(other["firmware"], {"bundled_dir": "/fw"})
            self.assertNotIn("libraries", other)
            library = {"id": "smoke-neogeo", "system": "neogeo", "root": "/run/games"}
            (root / "config.json").write_text(json.dumps(dict(
                firmware={"neogeo_bios": "/bios/Neo Geo"}, mister={"svi328_basic": "/bios/svi.rom"}, libraries=[library])))
            games = generated()
            self.assertEqual(games["firmware"], {"bundled_dir": "/fw", "neogeo_bios": "/bios/Neo Geo",
                                                 "mister": {"svi328_basic": "/bios/svi.rom"}})
            self.assertEqual(games["libraries"], [library])

    def test_missing_game_stops_the_job_before_the_claim(self) -> None:
        source = DRIVER.read_text()
        staging = source[source.index('if [[ " ${CORE_IDS[*]}"'):]
        staging = staging[:staging.index("\nfi\n") + 4]
        self.assertLess(source.index(staging), source.index("CLAIMED=1"))
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "logs").mkdir()
            for core, code in (("fes.c64", 0), ("mister.nes", 0), ("mister.neogeo", 3), ("fes.model3", 3)):
                run = subprocess.run(
                    ["bash", "-c", f"CORE_IDS=({core}); HIL_GAMES=$D/{core}; {staging}"], capture_output=True, text=True,
                    env=dict(os.environ, D=str(root), SMOKE_TOOLS=str(ROOT / "scripts"),
                             FES_DE25_GAMES=str(root), FES_DE25_BIOS=str(root)))
                self.assertEqual(run.returncode, code, run.stdout + run.stderr)
            self.assertIn("vf3.zip", run.stdout)
            self.assertEqual((root / "verdict").read_text(), "NOTSTARTED\n")

    def test_model3_smoke_scans_and_selects_staged_game(self) -> None:
        source = DRIVER.read_text()
        start = source.index('python3 - "$SMOKE_DRIVER" <<\'PY\'')
        start = source.index("\n", start) + 1
        patcher = source[start:source.index("\nPY\n", start)]
        base_hilcore = "\n".join((
            "import json, os, subprocess, sys, time",
            "from pathlib import Path",
            'ORIGIN = "http://127.0.0.1:8787"',
            "R = {'checks': {}}",
            "PKG = Path('/tmp/core.fcore')",
            "TARGET = 'de25'",
            "VID = '/dev/null'",
            "FOGCAST = '/bin/false'",
            "OUT = Path(os.environ['TEST_OUT'])",
            "FR = OUT / 'fr'; FR.mkdir(parents=True, exist_ok=True)",
            "EVENTS = []",
            "def grab(name, attempts=1, settle_bad_shas=None): return {'w': 496, 'h': 384, 'center_sha': name, 'bright_frac': 0.5}",
            "def core_video_ready(frame, bad, home): return bool(frame)",
            "def check(name, ok, detail=''): R['checks'][name] = bool(ok)",
            "def cli(name, *args): EVENTS.append(('cli', name, list(args))); return {'package_id': 'a' * 64}",
            "def req(path, label, data=None):",
            "    EVENTS.append(('req', path, label, data))",
            "    if path.startswith('/api/v1/games?'):",
            "        return {'games': [{'id': 'clone-id', 'system': 'model3', 'relative_path': 'vf3.zip#vf3a'},",
            "                          {'id': 'parent-id', 'system': 'model3', 'relative_path': 'vf3.zip'}]}",
            "    if path == '/api/v1/library/core-entries': return {'game_id': 'bare-id', 'core_id': os.environ['C_CORE_ID']}",
            "    return {'state': 'idle'}",
            "def kit(cmd): return 0, '\"phase\":\"idle\"'",
            "def run():",
            "    title = 'HILQ'; bad = []",
            '    s = HOME = grab("00-home", 3); check("home_renders", s and s["bright_frac"] > 0.01, str(s))',
            '    inst = cli("core-install", "core-install", str(PKG)); pid = inst.get("package_id"); R["package_id"] = pid',
            '    if False:\n        pass\n    else:\n        entry = req("/api/v1/library/core-entries", "entry", {"title": title, "package_id": pid}); game = entry["game_id"]',
            '    for rom in []:',
            '        plan = hil_rom.rom_plan({"rom": rom}, entry.get("core_id"), current)',
            '    s1 = grab("10-core", 1, settle_bad_shas=bad); s2 = grab("11-core", 10, settle_bad_shas=bad)',
            '    ok = core_video_ready(s1, bad, {(HOME or {}).get("center_sha")})',
            '    check("core_video", ok, f"{s1} / {s2} (bright_frac info only)")',
            '    rc, lc = kit("curl -s -m5 --unix-socket /run/fogcast/local-control.sock http://local-control/v1/local/status")',
            '    check("idle_after_stop", \'"phase":"idle"\' in lc, lc[:160])',
            '    if True:',
            '        s = grab("20-home-after-stop", 2); check("home_after_stop", s and s["bright_frac"] > 0.01, str(s))',
            "    R['game_id'] = game; R['events'] = EVENTS",
            "run()",
            "(OUT / 'result.json').write_text(json.dumps(R))",
        )) + "\n"
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            driver = root / "hil-de25-core.py"
            driver.write_text(base_hilcore)
            subprocess.run(["python3", "-c", patcher, str(driver)], check=True)
            for core_id, expect_game, expect_scan in (("fes.model3", "parent-id", True), ("fes.zx81", "bare-id", False)):
                with self.subTest(core_id=core_id):
                    out = root / core_id
                    out.mkdir()
                    env = {**os.environ, "C_API": "http://127.0.0.1:19789", "C_CORE_ID": core_id,
                           "C_KIT": "D25", "C_PKG": "/tmp/core.fcore", "TEST_OUT": str(out)}
                    subprocess.run(["python3", str(driver)], check=True, env=env)
                    result = json.loads((out / "result.json").read_text())
                    self.assertEqual(result["game_id"], expect_game)
                    self.assertEqual(any(e[0] == "cli" and e[2] == ["scan"] for e in result["events"]), expect_scan)

    def test_only_a_native_package_asks_its_family_for_a_smoke_rom(self) -> None:
        source = DRIVER.read_text()
        staging = source[source.index("SMOKE_ROMS="):]
        staging = staging[:staging.index("\ndone\n") + 6]
        self.assertLess(source.index(staging), source.index("CLAIMED=1"))
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "logs").mkdir()
            tool = root / "native_core.py"
            for repository, code, calls in (("fes", 0, 0), ("fes-demo", 0, 1), ("fes-demo", 1, 1)):
                called = root / "called"
                called.unlink(missing_ok=True)
                tool.write_text(f"import sys\nopen({str(called)!r}, 'w').write(' '.join(sys.argv[1:]))\nsys.exit({code})\n")
                (root / "manifest.toml").write_text(
                    f'[source]\nrepository = "https://github.com/fes-system/{repository}"\n')
                package = root / "demo.fcore"
                subprocess.run(["tar", "-cf", package, "-C", root, "manifest.toml"], check=True)
                run = subprocess.run(
                    ["bash", "-c", f"set -euo pipefail; CORE_IDS=(fes.demo); PKGS=({package}); {staging}"],
                    capture_output=True, text=True,
                    env=dict(os.environ, D=str(root), SMOKE_TOOLS=str(root), TMPDIR_PATH=str(root)))
                with self.subTest(repository=repository, code=code):
                    self.assertEqual(run.returncode, 3 if code else 0, run.stdout + run.stderr)
                    self.assertEqual(called.exists(), bool(calls))
            self.assertEqual((root / "verdict").read_text(), "NOTSTARTED\n")
            self.assertEqual(called.read_text(), f"smoke-rom --package {package} --output {root}/smoke-roms/fes.demo")

    def test_pc386_smoke_prefers_policy_checkout_then_falls_back_to_retained_source(self) -> None:
        source = DRIVER.read_text()
        selection = next(line for line in source.splitlines() if line.startswith("PC386_SMOKE="))
        self.assertIn('python3 "$PC386_SMOKE" --preflight', source)

        with tempfile.TemporaryDirectory(prefix="fes-de25-smoke-selection-") as temporary:
            root = Path(temporary)
            policy_dir = root / "policy/scripts/powerboat"
            policy_dir.mkdir(parents=True)
            policy_smoke = root / "policy/scripts/de25_pc386_smoke.py"
            policy_smoke.write_text("# policy smoke adapter\n")
            fes_source = root / "retained"
            old_smoke = fes_source / "scripts/de25_pc386_smoke.py"
            old_smoke.parent.mkdir(parents=True)
            old_smoke.write_text("# retained smoke adapter\n")
            script = (
                'set -euo pipefail\nPOLICY_DIR="$1"\nFES_SOURCE="$2"\n'
                + selection
                + '\nprintf "%s\\n" "$PC386_SMOKE"\n'
            )

            def selected_smoke() -> Path:
                result = subprocess.run(
                    ["bash", "-c", script, "select-smoke", str(policy_dir), str(fes_source)],
                    check=True, capture_output=True, text=True,
                )
                return Path(result.stdout.strip())

            self.assertEqual(selected_smoke().resolve(), policy_smoke.resolve())
            policy_smoke.unlink()
            self.assertEqual(selected_smoke().resolve(), old_smoke.resolve())

    def test_menu_smoke_uses_exact_head_source_outside_nightly_runs(self) -> None:
        source = DRIVER.read_text()
        start = source.index('    MENU_SMOKE="$FES_SOURCE/scripts/powerboat/hil-de25-menu.py"')
        end = source.index("\n    C_KIT=", start)
        selection = source[start:end]

        with tempfile.TemporaryDirectory(prefix="fes-de25-menu-smoke-selection-") as temporary:
            root = Path(temporary)
            policy_dir = root / "policy"
            policy_dir.mkdir()
            policy_smoke = policy_dir / "hil-de25-menu.py"
            policy_smoke.write_text("# policy smoke adapter\n")
            fes_source = root / "exact-head"
            head_smoke = fes_source / "scripts/powerboat/hil-de25-menu.py"
            head_smoke.parent.mkdir(parents=True)
            head_smoke.write_text("# exact-head smoke adapter\n")
            script = (
                'set -euo pipefail\nPOLICY_DIR="$1"\nFES_SOURCE="$2"\n'
                + selection
                + '\nprintf "%s\\n" "$MENU_SMOKE"\n'
            )

            def selected_smoke(*, nightly: bool = False) -> Path:
                env = os.environ.copy()
                if nightly:
                    env["FES_NIGHTLY_CORE"] = "fes.menu"
                else:
                    env.pop("FES_NIGHTLY_CORE", None)
                result = subprocess.run(
                    ["bash", "-c", script, "select-menu-smoke", str(policy_dir), str(fes_source)],
                    check=True, capture_output=True, text=True, env=env,
                )
                return Path(result.stdout.strip())

            self.assertEqual(selected_smoke().resolve(), head_smoke.resolve())
            self.assertEqual(selected_smoke(nightly=True).resolve(), policy_smoke.resolve())

    def test_result_binding_gives_pass_smokes_a_verdict(self) -> None:
        source = DRIVER.read_text()
        start = source.index("import json\nimport os\nfrom pathlib import Path\nimport re\n")
        binder = source[start:source.index("\nPY\n", start)]
        package_id = "a" * 64
        cases = (({"pass": True, "head": "h"}, "PASS"), ({"pass": False}, "FAIL"),
                 ({"verdict": "FAIL", "pass": True}, "FAIL"), ({"verdict": "PASS"}, "PASS"))
        for raw, verdict in cases:
            with self.subTest(raw=raw), tempfile.TemporaryDirectory(prefix="fes-de25-bind-") as temporary:
                result = Path(temporary) / "result.json"
                result.write_text(json.dumps(raw))
                subprocess.run(["python3", "-c", binder], check=True, env={
                    **os.environ, "C_RESULT": str(result), "C_CORE_ID": "fes.pc386", "C_PACKAGE_ID": package_id})
                bound = json.loads(result.read_text())
                self.assertEqual((bound["verdict"], bound["core_id"], bound["package_id"]),
                                 (verdict, "fes.pc386", package_id))

    def test_smoke_driver_patch_accepts_menu_splash_and_rejects_black_frames(self) -> None:
        source = DRIVER.read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = source.index("\n", source.index(marker)) + 1
        patcher = source[start:source.index("\nPY\n", start)]

        base_hilcore = "\n".join((
            "import json, os, subprocess, sys, time",
            "from pathlib import Path",
            'ORIGIN = "http://127.0.0.1:8787"',
            "R = {'checks': {}}",
            "PKG = Path('/tmp/core.fcore')",
            "TARGET = 'de25'",
            "VID = '/dev/null'",
            "FOGCAST = '/bin/false'",
            "OUT = Path(os.environ['TEST_OUT'])",
            "FR = OUT / 'fr'",
            "FR.mkdir(parents=True, exist_ok=True)",
            "FRAMES_BY_NAME = json.loads(os.environ['TEST_FRAMES'])",
            "def grab(name, attempts=1, settle_bad_shas=None):",
            "    frame = FRAMES_BY_NAME.get(name)",
            "    if frame and 'lit' in frame:",
            "        x, y, w, h = frame['lit']",
            "        draw = f'drawbox=x={x}:y={y}:w={w}:h={h}:color=white:t=fill' if w else 'null'",
            "        subprocess.run(['ffmpeg', '-nostdin', '-loglevel', 'error', '-y', '-f', 'lavfi', '-i',",
            "                        f\"color=black:s={frame['w']}x{frame['h']},format=rgb24,{draw}\",",
            "                        '-frames:v', '1', str(FR / (name + '.png'))], check=True)",
            "    return frame",
            "def core_video_ready(frame, bad, home): return bool(frame)",
            "def check(name, ok, detail=''):",
            "    R['checks'][name] = bool(ok)",
            "def cli(*args): return {'package_id': 'a' * 64}",
            "def req(path, label): return {'state': 'idle'}",
            "def kit(cmd): return 0, ''",
            "def run():",
            "    ss = {'session_id': 's1'}",
            "    game = {'id': 'g1'}",
            "    bad = []",
            '    s = HOME = grab("00-home", 3); check("home_renders", s and s["bright_frac"] > 0.01, str(s))',
            '    inst = cli("core-install", "core-install", str(PKG)); pid = inst.get("package_id"); R["package_id"] = pid',
            '    entry = {"core_id": os.environ.get("C_CORE_ID")}',
            '    for rom in json.loads(os.environ.get("TEST_ROMS", "[]")):',
            '        current = json.loads(os.environ.get("TEST_ROM_SELECTION", "{}"))',
            '        plan = hil_rom.rom_plan({"rom": rom}, entry.get("core_id"), current)',
            '    s1 = grab("10-core", 1, settle_bad_shas=bad); s2 = grab("11-core", 10, settle_bad_shas=bad)',
            '    ok = core_video_ready(s1, bad, {(HOME or {}).get("center_sha")})',
            '    check("core_video", ok, f"{s1} / {s2} (bright_frac info only)")',
            '    rc, lc = kit("curl -s -m5 --unix-socket /run/fogcast/local-control.sock http://local-control/v1/local/status")',
            '    check("idle_after_stop", \'"phase":"idle"\' in lc, lc[:160])',
            '    if True:',
            '        s = grab("20-home-after-stop", 2); check("home_after_stop", s and s["bright_frac"] > 0.01, str(s))',
            "run()",
            "(OUT / 'checks.json').write_text(json.dumps(R['checks']))",
        )) + "\n"

        with tempfile.TemporaryDirectory(prefix="fes-de25-smoke-patch-") as temporary:
            root = Path(temporary)
            driver = root / "hil-de25-core.py"
            driver.write_text(base_hilcore)
            # This minimal driver lacks the game-entry anchor. Other cores may
            # still use it, but Rush'n Attack must fail rather than skip media.
            missing = subprocess.run(["python3", "-c", patcher, str(driver)],
                                     env={**os.environ, "FES_HIL_PATCH_CORES": "mister.rshnatk"},
                                     capture_output=True, text=True)
            self.assertNotEqual(missing.returncode, 0)
            self.assertIn("HIL smoke core-entry declaration changed", missing.stderr)
            subprocess.run(["python3", "-c", patcher, str(driver)], check=True)

            splash = {"w": 1920, "h": 1080, "center_sha": "df04564b8abaa67f", "bright_frac": 0.0073, "lit": [900, 500, 120, 60]}
            full_menu = {"w": 1920, "h": 1080, "center_sha": "aef856d4318483c5", "bright_frac": 0.9927, "lit": [0, 0, 1920, 1080]}
            # Home on the Systems tab without machines: a lit tab bar above a page
            # whose middle half is black.
            empty_page = {"w": 1920, "h": 1080, "center_sha": "e6da5040cd854e91", "bright_frac": 0.0, "lit": [0, 40, 1920, 60]}
            black = {"w": 1920, "h": 1080, "center_sha": "e6da5040cd854e91", "bright_frac": 0.0, "lit": [0, 0, 0, 0]}
            unsaved = {"w": 1920, "h": 1080, "center_sha": "aef856d4318483c5", "bright_frac": 0.9927}
            core = {"w": 1920, "h": 1080, "center_sha": "7eb3680242523250", "bright_frac": 0.0754}

            cases = (
                ("splash", splash, splash, True, True),
                ("full_menu", full_menu, full_menu, True, True),
                ("empty_page", empty_page, empty_page, True, True),
                ("frame_not_saved", unsaved, unsaved, False, False),
                ("black_frames", black, black, False, False),
                ("black_after_stop", splash, black, True, False),
                ("capture_failed", None, None, False, False),
            )
            for label, home_frame, after_frame, expect_home, expect_after in cases:
                with self.subTest(label=label):
                    out = root / label
                    out.mkdir()
                    frames = {"00-home": home_frame, "10-core": core, "11-core": core, "20-home-after-stop": after_frame}
                    env = {
                        **os.environ,
                        "C_API": "http://127.0.0.1:19789",
                        "C_CORE_ID": "fes.zx81",
                        "C_KIT": "D25",
                        "C_PKG": "/tmp/core.fcore",
                        "TEST_OUT": str(out),
                        "TEST_FRAMES": json.dumps(frames),
                    }
                    subprocess.run(["python3", str(driver)], check=True, env=env)
                    checks = json.loads((out / "checks.json").read_text())
                    self.assertIs(checks["home_renders"], expect_home)
                    self.assertIs(checks["home_after_stop"], expect_after)

            # The deployed driver runs at module scope and uses delay, not
            # attempts, for the positional capture argument.
            top_level = base_hilcore.replace("FOGCAST = '/bin/false'\n", "")
            top_level = top_level.replace("def grab(name, attempts=1, settle_bad_shas=None):",
                                          "def grab(name, delay=2, settle_bad_shas=None):")
            top_level = top_level.replace("def run():", 'FOGCAST = os.environ.get("C_FOGCAST") or "/bin/false"\nif True:')
            top_level = top_level.replace("\nrun()\n", "\n")
            deployed = root / "deployed.py"
            deployed.write_text(top_level)
            subprocess.run(["python3", "-c", patcher, str(deployed)], check=True)
            generated = deployed.read_text()
            self.assertLess(generated.index("_fes_orig_grab = grab"), generated.index("FOGCAST ="))
            self.assertIn("_fes_orig_grab(name, delay, settle_bad_shas=settle_bad_shas)", generated)
            out = root / "top-level"
            out.mkdir()
            env = {**os.environ, "C_API": "http://127.0.0.1:19789", "C_CORE_ID": "fes.zx81",
                   "C_KIT": "D25", "C_PKG": "/tmp/core.fcore", "TEST_OUT": str(out),
                   "TEST_FRAMES": json.dumps({"00-home": splash, "10-core": core,
                                              "11-core": core, "20-home-after-stop": splash})}
            subprocess.run(["python3", str(deployed)], check=True, env=env)
            self.assertTrue(json.loads((out / "checks.json").read_text())["home_renders"])

            # Exercise the actual generated ROM-plan block against the host
            # response contract, including rejecting a saved/legacy choice.
            digest = "a" * 64
            for selection, expected in (
                ({"media_id": "", "bundled_default": True, "bundled_media_id": digest}, True),
                ({"media_id": "", "bundled_default": True, "bundled_media_id": "b" * 64}, False),
                ({"media_id": digest, "bundled_default": True, "bundled_media_id": digest}, False),
            ):
                with self.subTest(selection=selection):
                    out = root / ("rom-" + str(len(list(root.glob("rom-*")))))
                    out.mkdir()
                    env = {
                        **os.environ,
                        "C_API": "http://127.0.0.1:19789",
                        "C_CORE_ID": "fes.pcxt-dos",
                        "C_KIT": "D25",
                        "C_BOOT_SCREEN_TOOL": str(DRIVER.parents[1] / "de25_boot_screen.py"),
                        "C_PCXT_BIOS_SHA256": digest,
                        "C_PKG": "/tmp/core.fcore",
                        "TEST_OUT": str(out),
                        "TEST_FRAMES": json.dumps({"00-home": splash, "10-core": core, "11-core": core,
                                                   "20-home-after-stop": splash}),
                        "TEST_ROMS": json.dumps([{"id": "pcxt-firmware"}]),
                        "TEST_ROM_SELECTION": json.dumps(selection),
                    }
                    result = subprocess.run(["python3", str(driver)], env=env, capture_output=True, text=True)
                    if expected:
                        self.assertEqual(result.returncode, 0, result.stderr)
                        checks = json.loads((out / "checks.json").read_text())
                        self.assertTrue(checks["fes_xt_default"])
                    else:
                        self.assertNotEqual(result.returncode, 0)
                        self.assertIn("FES XT firmware default missing", result.stderr)

            # A native family's smoke ROM joins hil_rom's table for its own
            # core. Without one, or with an entry there, the table is as it was.
            image = root / "smoke.rom"
            image.write_bytes(b"diag")
            theirs = ["/bios/other.rom", "b" * 64]
            ours = [str(image), hashlib.sha256(b"diag").hexdigest()]
            for name, path, table, expected in (
                ("none", root / "absent", {"fes.other": theirs}, {"fes.other": theirs}),
                ("added", image, {"fes.other": theirs}, {"fes.other": theirs, "fes.demo": ours}),
                ("kept", image, {"fes.demo": theirs}, {"fes.demo": theirs}),
            ):
                with self.subTest(smoke_rom=name):
                    out = root / ("smoke-rom-" + name)
                    out.mkdir()
                    (root / "hil_rom.py").write_text(
                        f"import json\nSOURCES = {table!r}\ndef rom_plan(entry, core_id, current):\n"
                        f"    open({str(out / 'table.json')!r}, 'w').write(json.dumps(SOURCES))\n")
                    env = {**os.environ, "C_API": "http://127.0.0.1:19789", "C_CORE_ID": "fes.demo", "C_KIT": "D25",
                           "C_PKG": "/tmp/core.fcore", "C_SMOKE_ROM": str(path), "TEST_OUT": str(out),
                           "TEST_FRAMES": json.dumps({"00-home": splash, "10-core": core, "11-core": core,
                                                      "20-home-after-stop": splash}),
                           "TEST_ROMS": json.dumps([{"id": "demo"}])}
                    loader = "import builtins,runpy,sys; sys.path.insert(0, sys.argv[1]); import hil_rom; " \
                             "builtins.hil_rom = hil_rom; runpy.run_path(sys.argv[2], run_name='__main__')"
                    subprocess.run(["python3", "-B", "-c", loader, str(root), str(driver)], check=True, env=env)
                    self.assertEqual(json.loads((out / "table.json").read_text()), expected)

            for missing_line in (
                's = HOME = grab("00-home", 3); check("home_renders", s and s["bright_frac"] > 0.01, str(s))',
                's = grab("20-home-after-stop", 2); check("home_after_stop", s and s["bright_frac"] > 0.01, str(s))',
            ):
                with self.subTest(missing=missing_line):
                    broken = root / "broken.py"
                    broken.write_text(base_hilcore.replace(missing_line, "# removed"))
                    failed = subprocess.run(
                        ["python3", "-c", patcher, str(broken)],
                        check=False, capture_output=True, text=True,
                    )
                    self.assertNotEqual(failed.returncode, 0)

    def test_exact_head_runner_rejects_measurement_before_preflight(self) -> None:
        for flag in ("FES_DE25_QUAKE_PAIR", "FES_DE25_QUAKE_CONSOLE_TIMING"):
            with self.subTest(flag=flag), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                tools = root / "bin"
                tools.mkdir()
                for tool in ("dirname", "mkdir"):
                    (tools / tool).symlink_to(shutil.which(tool))
                evidence = root / "evidence"
                result = subprocess.run(
                    ["/bin/bash", str(DRIVER), "D25", "2665", "a" * 40, str(root / "build"), str(evidence)],
                    capture_output=True, text=True, timeout=5,
                    env={"PATH": str(tools), flag: "1"},
                )
                self.assertEqual(result.returncode, 3, result.stderr)
                self.assertIn("Quake measurement options are not valid for exact-head HIL acceptance", result.stdout)
                self.assertEqual((evidence / "verdict").read_text(), "NOTSTARTED\n")
                self.assertEqual(list((evidence / "logs").iterdir()), [])
                self.assertEqual(list((evidence / "out").iterdir()), [])

    def run_restore_epilogue(
        self, verifier_rc: int, *, status: str | None = None, serial: str = "", status_rc: int = 0,
        package: str = "", ocr_script: str | None = None,
        extra_env: dict[str, str] | None = None,
    ) -> tuple[subprocess.CompletedProcess[str], str, str, str]:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER) :]

        with tempfile.TemporaryDirectory(prefix="fes-de25-restore-") as temporary:
            run_dir = Path(temporary)
            earlier_capture = run_dir / "out/restore-menu.previous"
            earlier_capture.mkdir(parents=True)
            (earlier_capture / "1.png").write_text("stale frame\n")
            (run_dir / "logs").mkdir()
            (run_dir / "out/menu-baseline-package.txt").write_text(package + "\n")
            ledger_path = run_dir / "kit-status.md"
            ledger_path.write_text("## KIT D25 IN USE\n")
            status_cmd = run_dir / "menu-status"
            status_cmd.write_text(
                "#!/bin/sh\n"
                'echo status >> "$D/logs/driver.log"\n'
                '[ "$STATUS_RC" = 0 ] || exit "$STATUS_RC"\n'
                'printf "%s\\n" "$STATUS_JSON"\n'
            )
            status_cmd.chmod(0o755)
            serial_cmd = run_dir / "menu-serial"
            serial_cmd.write_text(
                "#!/bin/sh\n"
                'echo serial >> "$D/logs/driver.log"\n'
                'printf "%s\\n" "$SERIAL_TEXT"\n'
            )
            serial_cmd.chmod(0o755)
            back = run_dir / "menu-back"
            back.write_text('#!/bin/sh\necho back >> "$D/logs/driver.log"\n')
            back.chmod(0o755)
            ocr_cmd = run_dir / "menu-ocr"
            ocr_cmd.write_text(ocr_script or "#!/bin/sh\nexit 1\n")
            ocr_cmd.chmod(0o755)
            restart = run_dir / "menu-restart"
            restart.write_text('#!/bin/sh\necho "restart $1" >> "$D/logs/driver.log"\n')
            restart.chmod(0o755)

            harness = "\n".join(
                (
                    "set -euo pipefail",
                    'D="${D:?}"',
                    'STATUS="${STATUS:?}"',
                    'FES_SOURCE="$D/source"',
                    'ROOT="$D"',
                    'BASE="$D/baseline.json"',
                    f'POLICY_DIR={ROOT / "scripts/powerboat"}',
                    f'MENU_SCRIPTS={ROOT / "scripts"}',
                    'KIT=D25',
                    'KIT_ID=de25-j8g',
                    'SERIAL=TRWU8J8G',
                    'PR=2246',
                    'HEAD=0123456789abcdef',
                    'PASS=1',
                    'RESTORE=0',
                    'BASE_SW=bundle',
                    'software_settled() { :; }',
                    'PKGS=(/tmp/test.fcore)',
                    'PKG_SHAS=(deadbeef)',
                    'fail() { printf "%s\\n" "$*" >> "$D/logs/driver.log"; }',
                    'python3() { return "$VERIFY_RC"; }',
                    'sleep() { :; }',
                    'timeout() { shift 3; "$@"; }',
                    epilogue,
                )
            )
            environment = os.environ.copy()
            environment.update(
                {
                    "D": str(run_dir),
                    "STATUS": str(ledger_path),
                    "VERIFY_RC": str(verifier_rc),
                    "STATUS_RC": str(status_rc),
                    "STATUS_JSON": "" if status is None else status,
                    "SERIAL_TEXT": serial,
                    "HIL_DE25_MENU_STATUS_CMD": str(status_cmd),
                    "HIL_DE25_MENU_SERIAL_CMD": str(serial_cmd),
                    "HIL_DE25_RESTORE_RECHECK_SECS": "1",
                    "HIL_DE25_RESTORE_RECHECK_INTERVAL": "1",
                }
            )
            for key in (
                "HIL_DE25_MENU_OCR_CMD",
                "HIL_DE25_MENU_BACK_CMD",
                "HIL_DE25_MENU_RESTART_CMD",
                "HIL_DE25_FRAMEBUFFER_READER",
                "HIL_DE25_UNREADY_READS",
                "MENU_READER",
                "SDK_CXX",
            ):
                environment.pop(key, None)
            if ocr_script is not None:
                environment.update(
                    {
                        "HIL_DE25_MENU_OCR_CMD": str(ocr_cmd),
                        "HIL_DE25_MENU_BACK_CMD": str(back),
                        "HIL_DE25_MENU_RESTART_CMD": str(restart),
                    }
                )
            if extra_env:
                environment.update(extra_env)
            result = subprocess.run(
                ["bash", "-c", harness],
                check=False,
                capture_output=True,
                text=True,
                env=environment,
            )

            ledger = ledger_path.read_text()
            log_path = run_dir / "logs/driver.log"
            if not log_path.exists():
                self.fail(
                    "restore epilogue did not write its driver log; "
                    f"rc={result.returncode}, stdout={result.stdout!r}, stderr={result.stderr!r}"
                )
            log = log_path.read_text()
            verdict = (run_dir / "verdict").read_text()
            return result, ledger, log, verdict

    def test_failed_verification_keeps_kit_claimed_for_recovery(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=1)

        self.assertEqual(result.returncode, 1)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("DE25 restore verification failed", log)
        self.assertNotIn("capture", log)
        self.assertNotIn("restore verified; TRWU8J8G released FREE", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_successful_verification_and_ready_status_release_kit(self) -> None:
        # Screen text is not the gate. First-run wording used to be misread.
        result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=0, status=ready_status())

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("restored MENU verified from runtime status", log)
        self.assertNotIn("serial", log.splitlines())
        self.assertEqual(log.splitlines().count("status"), 2)
        self.assertEqual(verdict, "PASS\n")

    def test_serial_marker_releases_when_status_does_not_settle(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, status=ready_status().replace('"displayed_sequence": 4', '"displayed_sequence": 0'),
            serial="FES_MENU_READY seq=3 package=menu\n", package="menu")
        self.assertIn("restored MENU verified from serial marker", log)
        self.assertIn("FREE", ledger)

    def test_serial_marker_releases_when_status_is_unavailable(self) -> None:
        # The first-run screen is valid. The line is the marker, not the OCR words around it.
        serial = "Step 1 of 4\nSome computers have their built-in software\nFES_MENU_READY seq=3 package=menu\n"
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, status_rc=1, serial=serial, package="menu")

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("restored MENU verified from serial marker", log)
        self.assertIn("seq=3", log)
        self.assertEqual(verdict, "PASS\n")

    def test_candidate_package_marker_keeps_kit_claimed(self) -> None:
        serial = "FES_MENU_READY seq=8 package=candidate\n"
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, status_rc=1, serial=serial, package="baseline-menu")

        self.assertEqual(result.returncode, 1, log)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("restored MENU verified", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_missing_marker_keeps_kit_claimed(self) -> None:
        for serial in ("", "FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE\nRoom failed: Controllers\n"):
            with self.subTest(serial=serial):
                result, ledger, log, verdict = self.run_restore_epilogue(
                    verifier_rc=0, status_rc=1, serial=serial)

                self.assertEqual(result.returncode, 1, log)
                self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
                self.assertIn("DE25 restored MENU not verified", log)
                self.assertIn("restored MENU marker not ready", log)
                self.assertNotIn("restarting fogcast-tenfoot", log)
                self.assertEqual(verdict, "FAIL\n")

    def test_unhealthy_status_does_not_pass_on_screen_words(self) -> None:
        unhealthy = json.dumps({
            "menu_display": {
                "available": True,
                "displayed_sequence": 4,
                "live": {
                    "enabled": True,
                    "faulted": True,
                    "displayed_sequence": 4,
                    "scanout_frame": "matching",
                    "recovery_abandoned": False,
                },
            }
        })
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0, status=unhealthy, serial="FES SETUP 1 CONTROLS 2 NETWORK\nHome\n")

        self.assertEqual(result.returncode, 1, log)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("restored MENU verified", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_one_share_opening_menu_is_a_single_read(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            status_rc=1,
            ocr_script=ONE_SHARE_READER,
            extra_env={"START_OCR": "Home\n\n= FES", "AFTER_BACK_OCR": "unused", "AFTER_RESTART_OCR": "unused"},
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertEqual(log.splitlines().count("capture"), 1)
        self.assertNotIn("back", log.splitlines())
        self.assertNotIn("restarting fogcast-tenfoot", log)
        self.assertNotIn(READER_ERROR, log)
        self.assertEqual(verdict, "PASS\n")

    def test_one_share_room_failed_reads_again_only_after_back(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            status_rc=1,
            ocr_script=ONE_SHARE_READER,
            extra_env={
                "START_OCR": "Room failed: Controllers",
                "AFTER_BACK_OCR": "FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE",
                "AFTER_RESTART_OCR": "unused",
            },
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertEqual(log.splitlines().count("back"), 1)
        self.assertEqual(log.splitlines().count("capture"), 2)
        self.assertNotIn("restarting fogcast-tenfoot", log)
        self.assertNotIn(READER_ERROR, log)
        self.assertIn("(setup)", log)
        self.assertEqual(verdict, "PASS\n")

    def test_unready_opening_share_restarts_tenfoot_once(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            status_rc=1,
            ocr_script=ONE_SHARE_READER,
            extra_env={
                "FAIL_FIRST_SHARE": "1",
                "START_OCR": "unused",
                "AFTER_BACK_OCR": "unused",
                "AFTER_RESTART_OCR": "FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE",
                "HIL_DE25_UNREADY_READS": "3",
            },
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("restored MENU not visible", ledger)
        self.assertNotIn("DE25 restored MENU not verified", log)
        self.assertEqual(log.splitlines().count("capture"), 2)
        self.assertEqual(sum(line.startswith("restart ") for line in log.splitlines()), 1)
        self.assertIn(READER_ERROR, log)
        self.assertIn("(setup)", log)
        self.assertEqual(verdict, "PASS\n")

    def test_unready_after_the_restart_names_the_reader_error(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            status_rc=1,
            ocr_script=ONE_SHARE_READER,
            extra_env={
                "FAIL_EVERY_SHARE": "1",
                "START_OCR": "unused",
                "AFTER_BACK_OCR": "unused",
                "AFTER_RESTART_OCR": "unused",
                "HIL_DE25_UNREADY_READS": "2",
            },
        )

        self.assertEqual(result.returncode, 1, log)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("restored MENU not visible", ledger)
        self.assertNotIn("could not verify restore", ledger)
        self.assertIn(f"MENU reader failed: {READER_ERROR}", ledger)
        self.assertIn(f"DE25 MENU reader failed: {READER_ERROR}", log)
        self.assertNotIn("DE25 restored MENU not verified", log)
        self.assertEqual(sum(line.startswith("restart ") for line in log.splitlines()), 1)
        self.assertEqual(log.splitlines().count("capture"), 3)
        self.assertEqual(verdict, "FAIL\n")

    def test_ready_status_does_not_share_the_framebuffer(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(
            verifier_rc=0,
            status=ready_status(),
            ocr_script=ONE_SHARE_READER,
            extra_env={"START_OCR": "Room failed: Controllers", "AFTER_BACK_OCR": "unused", "AFTER_RESTART_OCR": "unused"},
        )

        self.assertEqual(result.returncode, 0, log)
        self.assertIn("restored MENU verified from runtime status", log)
        self.assertEqual(log.splitlines().count("capture"), 0)
        self.assertNotIn("restarting fogcast-tenfoot", log)
        self.assertEqual(verdict, "PASS\n")
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)

    def test_rejected_status_and_marker_are_not_replaced_by_a_share(self) -> None:
        setup = {"START_OCR": "FES SETUP 1 CONTROLS 2 NETWORK 3 UPDATE", "AFTER_BACK_OCR": "unused", "AFTER_RESTART_OCR": "unused"}
        unhealthy = json.dumps({
            "menu_display": {
                "available": True,
                "displayed_sequence": 4,
                "live": {
                    "enabled": True,
                    "faulted": True,
                    "displayed_sequence": 4,
                    "scanout_frame": "matching",
                    "recovery_abandoned": False,
                },
            }
        })
        cases = (
            {"status": unhealthy, "status_rc": 0, "serial": "", "package": ""},
            {
                "status": None,
                "status_rc": 1,
                "serial": "FES_MENU_READY seq=8 package=candidate\n",
                "package": "baseline-menu",
            },
        )
        for case in cases:
            with self.subTest(**case):
                result, ledger, log, verdict = self.run_restore_epilogue(
                    verifier_rc=0,
                    status=case["status"],
                    status_rc=case["status_rc"],
                    serial=case["serial"],
                    package=case["package"],
                    ocr_script=ONE_SHARE_READER,
                    extra_env=setup,
                )
                self.assertEqual(result.returncode, 1, log)
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
                self.assertNotIn("restored MENU verified", log)
                self.assertEqual(log.splitlines().count("capture"), 0)
                self.assertNotIn("restarting fogcast-tenfoot", log)
                self.assertEqual(verdict, "FAIL\n")

    def test_smoke_boundaries_are_taken_before_the_activation(self) -> None:
        source = DRIVER.read_text()
        activate = source.index('--action activate --candidate "$SW_BUNDLE_ID"')
        recorded = source.index("live menu boundary before activation")
        self.assertLess(recorded, activate)
        menu = (ROOT / "scripts/powerboat/hil-de25-menu.py").read_text()
        run = menu[menu.index("def run():"):]
        self.assertLess(run.index("refresh_live_boundary()"), run.index("session/stop"))
        self.assertEqual(run.count("refresh_boundary=False"), 2)
        self.assertNotIn("wait_for_structured_menu()", run)

    def test_menu_smoke_receives_the_pool_capture_mode(self) -> None:
        source = DRIVER.read_text()
        menu = source[source.index('elif [ "$CORE_ID" = fes.menu ]'):]
        self.assertIn('EFFECTIVE_VIDEO_MODE="${DE25_CAPTURE_MODE:-${DE25_VIDEO_MODE:-auto}}"', menu)
        self.assertIn('C_VIDEO_MODE="$EFFECTIVE_VIDEO_MODE"', menu)

    def test_pr_menu_smoke_runs_the_exact_head_script(self) -> None:
        source = DRIVER.read_text()
        menu = source[source.index('elif [ "$CORE_ID" = fes.menu ]'):]
        self.assertIn('MENU_SMOKE="$FES_SOURCE/scripts/powerboat/hil-de25-menu.py"', menu)
        self.assertIn('if [ -n "${FES_NIGHTLY_CORE:-}" ]; then MENU_SMOKE="$POLICY_DIR/hil-de25-menu.py"; fi', menu)
        self.assertNotIn('MENU_SMOKE="$Q/hil-de25-menu.py"', menu)

    def test_restore_menu_check_does_not_open_hdmi(self) -> None:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER):]
        self.assertNotIn("fes-ms2109-hil", epilogue)
        self.assertNotIn("ffmpeg", epilogue)
        self.assertNotIn("tesseract", epilogue)
        self.assertIn("de25_menu_ready.py", epilogue)
        self.assertIn("capture_menu_ocr", epilogue)
        self.assertIn("menu_label", epilogue)
        self.assertIn("de25_menu_back", epilogue)
        self.assertIn("fes-kit-software restart-service fogcast-tenfoot --request-id", epilogue)
        self.assertLess(
            epilogue.index("capture_restored_menu || menu_rc"),
            epilogue.index("check_restored_menu && RESTORE=1"),
        )
        self.assertIn("FES_MENU_READY", epilogue)
        self.assertIn("--package", epilogue)
        self.assertLess(source.index("capture_baseline_menu_marker || true"), source.index("MUTATED=1"))
        self.assertLess(
            source.index("record_menu_restore_boundary || true"),
            source.index('--requester "lander-hilq-$PR-restore"'))
        self.assertNotIn("grep -h FES_MENU_READY", source)
        self.assertIn("HIL_DE25_MENU_SCRIPTS", source)
        self.assertIn("resolve_menu_scripts", source)
        self.assertLess(source.index("resolve_menu_scripts"), source.index("CLAIMED=1"))

    def _marker_shell(self) -> str:
        source = DRIVER.read_text()
        start = source.index("menu_log_since_boundary(){")
        end = source.index("# end install_menu_marker_cmds")
        return source[start:end]

    def _bin_without_stat(self) -> str:
        root = Path(tempfile.mkdtemp(prefix="fes-no-stat-"))
        self.addCleanup(shutil.rmtree, root, True)
        bindir = root / "bin"
        bindir.mkdir()
        for name in ("ls", "wc", "tail", "cat"):
            os.symlink(shutil.which(name), bindir / name)
        return str(bindir)

    def test_log_boundary_drops_bytes_from_before_the_restore(self) -> None:
        fn = self._marker_shell().split("# end menu_log_since_boundary", 1)[0]
        bindir = self._bin_without_stat()

        def read(directory: Path, present: str, inode: str, offset: int) -> str:
            result = subprocess.run(
                ["/bin/bash", "-c", fn + "\nmenu_log_since_boundary\n"],
                check=False, capture_output=True, text=True,
                env={
                    **os.environ, "PATH": bindir, "LOG_DIR": str(directory),
                    "BOUNDARY_PRESENT": present, "BOUNDARY_INODE": inode,
                    "BOUNDARY_OFFSET": str(offset),
                },
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            return result.stdout

        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            log = directory / "supervisor.log"
            log.write_text("FES_MENU_READY seq=4 package=baseline\n")
            inode = str(log.stat().st_ino)
            offset = log.stat().st_size
            with log.open("a") as handle:
                handle.write("FES_MENU_READY seq=1 package=baseline\n")
            fresh = read(directory, "1", inode, offset)
            self.assertNotIn("seq=4", fresh)
            self.assertIn("seq=1", fresh)

            rotated = Path(tempfile.mkdtemp())
            self.addCleanup(shutil.rmtree, rotated, True)
            previous = rotated / "supervisor.log"
            previous.write_text("FES_MENU_READY seq=4 package=candidate\n")
            old_inode = str(previous.stat().st_ino)
            old_size = previous.stat().st_size
            previous.rename(rotated / "supervisor.log.1")
            (rotated / "supervisor.log").write_text("FES_MENU_READY seq=1 package=baseline\n")
            after_rotation = read(rotated, "1", old_inode, old_size)
            self.assertNotIn("candidate", after_rotation)
            self.assertIn("seq=1", after_rotation)

            absent = Path(tempfile.mkdtemp())
            self.addCleanup(shutil.rmtree, absent, True)
            (absent / "supervisor.log.1").write_text("FES_MENU_READY seq=9 package=ancient\n")
            (absent / "supervisor.log").write_text("FES_MENU_READY seq=2 package=baseline\n")
            created = read(absent, "0", "", 0)
            self.assertNotIn("ancient", created)
            self.assertIn("seq=2", created)

    def test_boundary_fields_run_without_stat(self) -> None:
        source = DRIVER.read_text()
        start = source.index("menu_log_boundary_fields(){")
        end = source.index("# end menu_log_boundary_fields")
        fn = source[start:end]
        self.assertNotIn("stat", fn)
        since = source[source.index("menu_log_since_boundary(){"):source.index("# end menu_log_since_boundary")]
        self.assertNotIn("stat", since)
        bindir = self._bin_without_stat()
        hidden = subprocess.run(
            ["/bin/sh", "-c", "command -v stat"], check=False, capture_output=True, text=True,
            env={**os.environ, "PATH": bindir})
        self.assertNotEqual(hidden.returncode, 0)
        with tempfile.TemporaryDirectory() as temporary:
            log = Path(temporary) / "supervisor.log"
            log.write_text("FES_MENU_READY seq=1 package=baseline\n")
            result = subprocess.run(
                ["/bin/sh", "-c", fn + "\nmenu_log_boundary_fields \"$1\"\n", "sh", str(log)],
                check=False, capture_output=True, text=True,
                env={**os.environ, "PATH": bindir})
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout.strip(), f"{log.stat().st_ino} {log.stat().st_size}")
            absent = subprocess.run(
                ["/bin/sh", "-c", fn + "\nmenu_log_boundary_fields \"$1\"\n", "sh", str(Path(temporary) / "missing")],
                check=False, capture_output=True, text=True,
                env={**os.environ, "PATH": bindir})
            self.assertEqual(absent.returncode, 0, absent.stderr)
            self.assertEqual(absent.stdout.strip(), "absent")

    def test_absent_log_boundary_accepts_an_empty_inode(self) -> None:
        body = self._marker_shell() + "\ninstall_menu_marker_cmds\n"
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            evidence = root / "run"
            (evidence / "logs").mkdir(parents=True)
            (evidence / "out").mkdir()
            policy = root / "policy"
            policy.mkdir()
            env = {**os.environ, "D": str(evidence), "KIT": "D25", "POLICY_DIR": str(policy)}
            generated = subprocess.run(
                ["bash", "-c", body], check=False, capture_output=True, text=True, env=env)
            self.assertEqual(generated.returncode, 0, generated.stdout + generated.stderr)
            script = (evidence / "out/menu-serial.sh").read_text()
            self.assertNotIn("%q", script)
            self.assertTrue(script.startswith("#!/bin/sh\n"))
            preamble = script.split("\nexec ", 1)[0]
            boundary = evidence / "out/menu-log-boundary"
            boundary.write_text("present=0\ninode=\noffset=0\n")
            absent = subprocess.run(
                ["sh", "-c", preamble], check=False, capture_output=True, text=True)
            self.assertEqual(absent.returncode, 0, absent.stderr)
            self.assertNotIn("inode is not a number", absent.stderr)
            boundary.write_text("present=1\ninode=\noffset=0\n")
            recorded = subprocess.run(
                ["sh", "-c", preamble], check=False, capture_output=True, text=True)
            self.assertNotEqual(recorded.returncode, 0)
            self.assertIn("inode is not a number", recorded.stderr)
            boundary.write_text("present=0\ninode=1;echo\noffset=0\n")
            injected = subprocess.run(
                ["sh", "-c", preamble], check=False, capture_output=True, text=True)
            self.assertNotEqual(injected.returncode, 0)
            self.assertIn("inode is not a number", injected.stderr)

    def test_baseline_package_comes_from_the_current_log(self) -> None:
        source = DRIVER.read_text()
        start = source.index("baseline_menu_package_line(){")
        end = source.index("# Last FES_MENU_READY package while the kit")
        fn = source[start:end]
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            (directory / "supervisor.log.1").write_text(
                "FES_MENU_READY seq=3 package=rotated-baseline\n")
            (directory / "supervisor.log").write_text(
                "noise\nFES_MENU_READY seq=8 package=current-baseline\n")
            current = subprocess.run(
                ["bash", "-c", fn + "\nbaseline_menu_package_line \"$1\"\n", "bash", str(directory)],
                check=False, capture_output=True, text=True)
            self.assertEqual(current.returncode, 0, current.stderr)
            self.assertEqual(current.stdout.strip(), "FES_MENU_READY seq=8 package=current-baseline")
            (directory / "supervisor.log").write_text("tenfoot started\n")
            rotated = subprocess.run(
                ["bash", "-c", fn + "\nbaseline_menu_package_line \"$1\"\n", "bash", str(directory)],
                check=False, capture_output=True, text=True)
            self.assertEqual(rotated.stdout.strip(), "FES_MENU_READY seq=3 package=rotated-baseline")

    def test_serial_reader_is_installed_when_the_status_reader_cannot_be_built(self) -> None:
        body = self._marker_shell() + "\ninstall_menu_marker_cmds\n"
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            evidence = root / "run"
            (evidence / "logs").mkdir(parents=True)
            (evidence / "out").mkdir()
            policy = root / "policy"
            policy.mkdir()
            env = {**os.environ, "D": str(evidence), "KIT": "D25", "POLICY_DIR": str(policy)}
            missing = subprocess.run(
                ["bash", "-c", body], check=False, capture_output=True, text=True, env=env)
            self.assertEqual(missing.returncode, 0, missing.stdout + missing.stderr)
            serial = evidence / "out/menu-serial.sh"
            live = evidence / "out/menu-serial-live.sh"
            self.assertTrue(os.access(serial, os.X_OK))
            self.assertTrue(os.access(live, os.X_OK))
            live_text = live.read_text()
            self.assertIn("menu-live-boundary", live_text)
            self.assertNotIn("menu-log-boundary", live_text)
            self.assertNotIn("grep", live_text)
            self.assertNotIn("stat", live_text)
            boundary_cmd = evidence / "out/menu-live-boundary.sh"
            self.assertTrue(os.access(boundary_cmd, os.X_OK))
            boundary_text = boundary_cmd.read_text()
            self.assertIn("ls -i", boundary_text)
            self.assertIn("wc -c", boundary_text)
            self.assertNotIn("stat", boundary_text)
            subprocess.run(["bash", "-n", str(live)], check=True)
            subprocess.run(["bash", "-n", str(boundary_cmd)], check=True)
            script = serial.read_text()
            self.assertIn("menu-log-boundary", script)
            self.assertNotIn("grep", script)
            self.assertFalse((evidence / "out/menu-status.sh").exists())
            subprocess.run(["bash", "-n", str(serial)], check=True)
            self.assertIn("menu_log_since_boundary", (evidence / "out/menu-log-since.sh").read_text())

            serial.unlink()
            (evidence / "out/menu-log-since.sh").unlink()
            source = policy / "de25_menu_status"
            source.mkdir()
            (source / "go.mod").write_text("module example.com/broken\n\ngo 1.22\n")
            (source / "main.go").write_text("package main\nfunc main( {\n")
            built = subprocess.run(
                ["bash", "-c", body], check=False, capture_output=True, text=True, env=env)
            self.assertEqual(built.returncode, 0, built.stdout + built.stderr)
            self.assertIn("restore marker will use the serial line only", built.stdout)
            self.assertTrue(os.access(serial, os.X_OK))
            self.assertFalse((evidence / "out/menu-status.sh").exists())

            # The deployed runner's directory has no tool. The exact-head checkout does.
            serial.unlink()
            (evidence / "out/menu-log-since.sh").unlink()
            shutil.rmtree(source)
            checkout = root / "wt/scripts/powerboat/de25_menu_status"
            checkout.mkdir(parents=True)
            (checkout / "go.mod").write_text("module fes/de25menustatus\n\ngo 1.22\n")
            (checkout / "main.go").write_text("package main\nimport \"os\"\nfunc main() { os.Stdout.Write([]byte(\"ok\\n\")) }\n")
            found = subprocess.run(
                ["bash", "-c", body], check=False, capture_output=True, text=True,
                env={**env, "FES_SOURCE": str(root / "wt"), "ROOT": str(root)})
            self.assertEqual(found.returncode, 0, found.stdout + found.stderr)
            self.assertNotIn("tool is missing", found.stdout)
            self.assertTrue((evidence / "out/de25-menu-status").is_file(), found.stdout + found.stderr)
            self.assertTrue(os.access(evidence / "out/menu-status.sh", os.X_OK))

    def test_status_read_failure_cannot_reuse_a_missing_marker(self) -> None:
        result, ledger, log, verdict = self.run_restore_epilogue(verifier_rc=0, status_rc=1)

        self.assertEqual(result.returncode, 1)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("OCR", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_menu_helper_is_not_taken_from_the_runner_parent(self) -> None:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER):]
        self.assertNotIn("POLICY_DIR/..", epilogue)
        self.assertIn("MENU_SCRIPTS", epilogue)
        self.assertIn("HIL_DE25_MENU_SCRIPTS", source)
        self.assertIn("resolve_menu_scripts", source)
        self.assertLess(source.index("resolve_menu_scripts"), source.index("CLAIMED=1"))

    def test_owned_checkout_and_scratch_are_checked_before_a_kit_claim(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            checkout = root / "checkout"
            head = _commit_checkout(checkout, {
                "scripts/de25_menu_ready.py": (ROOT / "scripts/de25_menu_ready.py").read_text(),
            })
            (checkout / "OWNER").write_text("owner: test\nexpires: 2027-01-16\n")
            deployed = root / "runner"
            deployed.mkdir()
            script = deployed / "hil-de25-core.sh"
            shutil.copy(DRIVER, script)
            (deployed / "de25_sw_base.py").write_text(f"print({str(root / 'no-base')!r})\n")

            def run(case: str, *, dirty: bool = False, extra_tmp: bool = False,
                    requested_head: str = head) -> subprocess.CompletedProcess[str]:
                scratch = root / f"scratch-{case}"
                scratch.mkdir()
                (scratch / "OWNER").write_text("owner: test\nexpires: 2027-01-16\n")
                if extra_tmp:
                    (scratch / "unexpected").write_text("not empty\n")
                if dirty:
                    (checkout / "untracked").write_text("not clean\n")
                evidence = root / f"evidence-{case}"
                env = dict(os.environ, HIL_DE25_EXISTING_SOURCE=str(checkout),
                           HIL_DE25_WORK_TMP=str(scratch), PYTHONDONTWRITEBYTECODE="1")
                result = subprocess.run(["bash", str(script), "D25", "398", requested_head,
                                         str(root / "build"), str(evidence)],
                                        capture_output=True, text=True, timeout=30, env=env)
                self.assertEqual((evidence / "verdict").read_text(), "NOTSTARTED\n")
                self.assertTrue((scratch / "OWNER").is_file())
                self.assertTrue((checkout / "OWNER").is_file())
                return result

            valid = run("valid")
            self.assertEqual(valid.returncode, 3, valid.stdout + valid.stderr)
            self.assertIn("exact-head managed DE25 kit-software build failed", valid.stdout)
            self.assertIn(str(checkout / "scripts"), (root / "evidence-valid/out/menu-scripts.txt").read_text())
            self.assertIn("clean exact-head", run("wrong-head", requested_head="0" * 40).stdout)
            self.assertIn("empty owned directory", run("nonempty", extra_tmp=True).stdout)
            self.assertIn("clean exact-head", run("dirty", dirty=True).stdout)

    def test_copied_lander_hilq_runner_resolves_helper_before_claim(self) -> None:
        # hil-de25-watch.sh runs a copy at
        # ~/lander-hilq/hil-de25-core.sh. POLICY_DIR/.. is then the home
        # directory, not scripts/. The copy must find the checkout helper
        # and refuse a missing one before the kit claim.
        ready = (ROOT / "scripts/de25_menu_ready.py").read_text()
        restore = (ROOT / "scripts/de25_restore.py").read_text()
        modules = {
            "scripts/de25_menu_ready.py": ready,
            "scripts/de25_restore.py": restore,
        }
        kit_status = Path("/home/deano/kit-status")
        status_before = kit_status.exists()

        def run(case: str, files: dict[str, str], *, override: Path | None = None,
                broken_checkout: bool = False,
                package_head: str | None = None, clone: bool = False) -> subprocess.CompletedProcess[str]:
            root = Path(tempfile.mkdtemp(prefix=f"fes-de25-deployed-{case}-"))
            self.addCleanup(shutil.rmtree, root, True)
            checkout = root / "wt"
            head = _commit_checkout(checkout, {} if broken_checkout else files)
            if broken_checkout:
                dest = checkout / "scripts/de25_menu_ready.py"
                dest.parent.mkdir(parents=True)
                dest.write_text("this is not a module\n")
            deployed_dir = root / "lander-hilq"
            deployed_dir.mkdir()
            # Nothing beside the copy, and nothing in its parent, is the helper.
            self.assertFalse((deployed_dir.parent / "de25_menu_ready.py").exists())
            old_root = "ROOT=/home/deano/hil-assets/de25-source"
            script = DRIVER.read_text()
            self.assertIn(old_root, script)
            (deployed_dir / "hil-de25-core.sh").write_text(script.replace(old_root, f"ROOT={root}", 1))
            shutil.copy(DRIVER.with_name("de25-source-clone.sh"), deployed_dir)
            # The base choice has its own test; these checkouts have no kernel record.
            (deployed_dir / "de25_sw_base.py").write_text(f"print({str(root / 'no-base')!r})\n")
            tools = root / "bin"
            tools.mkdir()
            tesseract = tools / "tesseract"
            tesseract.write_text("#!/bin/sh\nexit 0\n")
            tesseract.chmod(0o755)
            reader = root / "de25-framebuffer"
            reader.write_bytes(b"reader\n")
            evidence = root / "evidence"
            env = os.environ.copy()
            env["PATH"] = str(tools) + os.pathsep + env.get("PATH", "")
            env["HIL_DE25_FRAMEBUFFER_READER"] = str(reader)
            if override is not None:
                env["HIL_DE25_MENU_SCRIPTS"] = str(override)
            if package_head is not None:
                env["FES_NIGHTLY_SOFTWARE_HEAD"] = head
            if clone:
                # The source clone is gone: GitHub is this checkout, moved aside.
                checkout.rename(root / "github")
                env.update(GIT_CONFIG_COUNT="1", GIT_CONFIG_KEY_0=f"url.{root / 'github'}.insteadOf",
                           GIT_CONFIG_VALUE_0="https://github.com/fes-system/fes.git")
            result = subprocess.run(
                ["/bin/bash", str(deployed_dir / "hil-de25-core.sh"),
                 "D25", "398", package_head or head, str(root / "build"), str(evidence)],
                check=False, capture_output=True, text=True, timeout=30, env=env,
            )
            result.evidence = evidence  # type: ignore[attr-defined]
            result.root = root  # type: ignore[attr-defined]
            return result

        found = run("checkout", modules)
        self.assertEqual(found.returncode, 3, found.stdout + found.stderr)
        self.assertIn("exact-head managed DE25 kit-software build failed", found.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", found.stdout + found.stderr)
        self.assertNotIn("ModuleNotFoundError", found.stdout + found.stderr)
        self.assertEqual((found.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        recorded = (found.evidence / "out/menu-scripts.txt").read_text().strip()  # type: ignore[attr-defined]
        self.assertEqual(Path(recorded.split("=", 1)[1]), (found.root / "wt/scripts").resolve())  # type: ignore[attr-defined]
        self.assertTrue((found.evidence / "logs/kit-software-build.log").is_file())  # type: ignore[attr-defined]

        # A cleanup took the source clone away: the runner makes it again.
        again = run("cloned", modules, clone=True)
        self.assertIn("exact-head managed DE25 kit-software build failed", again.stdout)
        self.assertTrue((again.root / "wt/.git").exists())  # type: ignore[attr-defined]
        self.assertEqual(list(again.root.glob("clone.*")), [])  # type: ignore[attr-defined]

        # A nightly's older package: the software comes from the named newer commit.
        older = run("older-package", modules, package_head="b" * 40)
        self.assertIn("exact-head managed DE25 kit-software build failed", older.stdout)
        recorded = (older.evidence / "out/menu-scripts.txt").read_text().strip()  # type: ignore[attr-defined]
        self.assertEqual(Path(recorded.split("=", 1)[1]), (older.root / "wt/scripts").resolve())  # type: ignore[attr-defined]

        missing = run("missing", {})
        self.assertEqual(missing.returncode, 3, missing.stdout + missing.stderr)
        self.assertIn("needs scripts/de25_menu_ready.py", missing.stdout)
        self.assertNotIn("exact-head managed DE25 kit-software build failed", missing.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", missing.stdout + missing.stderr)
        self.assertEqual((missing.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((missing.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertFalse((missing.evidence / "logs/kit-software-build.log").exists())  # type: ignore[attr-defined]

        override = Path(tempfile.mkdtemp(prefix="fes-de25-helper-override-"))
        self.addCleanup(shutil.rmtree, override, True)
        (override / "de25_menu_ready.py").write_text(ready)
        (override / "de25_restore.py").write_text(restore)
        chosen = run("override", {}, override=override)
        self.assertEqual(chosen.returncode, 3, chosen.stdout + chosen.stderr)
        self.assertIn("exact-head managed DE25 kit-software build failed", chosen.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", chosen.stdout + chosen.stderr)
        recorded = (chosen.evidence / "out/menu-scripts.txt").read_text().strip()  # type: ignore[attr-defined]
        self.assertEqual(Path(recorded.split("=", 1)[1]), override.resolve())
        self.assertEqual((chosen.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]

        refused = run("override-missing", modules, override=override.parent)
        self.assertEqual(refused.returncode, 3, refused.stdout + refused.stderr)
        self.assertIn("HIL_DE25_MENU_SCRIPTS has no de25_menu_ready.py", refused.stdout)
        self.assertNotIn("exact-head managed DE25 kit-software build failed", refused.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", refused.stdout + refused.stderr)
        self.assertEqual((refused.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((refused.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertFalse((refused.evidence / "logs/kit-software-build.log").exists())  # type: ignore[attr-defined]

        broken = run("broken", {}, broken_checkout=True)
        self.assertEqual(broken.returncode, 3, broken.stdout + broken.stderr)
        self.assertIn("DE25 MENU helper failed to import", broken.stdout)
        self.assertNotIn("RESTORE_INCOMPLETE", broken.stdout + broken.stderr)
        self.assertEqual((broken.evidence / "verdict").read_text(), "NOTSTARTED\n")  # type: ignore[attr-defined]
        self.assertFalse((broken.evidence / "out/menu-scripts.txt").exists())  # type: ignore[attr-defined]
        self.assertEqual(kit_status.exists(), status_before)

    def test_claim_token_provenance_in_runner(self) -> None:
        source = DRIVER.read_text()
        epilogue = source[source.index(RESTORE_MARKER) :]
        token = "TRWU8J8G-123456-789-deadbeef"

        # 1. Restore epilogue stamps out/restore-verification.json and out/restore-menu.*/claim-token.txt
        with tempfile.TemporaryDirectory(prefix="fes-de25-claim-epilogue-") as temporary:
            run_dir = Path(temporary)
            (run_dir / "logs").mkdir()
            (run_dir / "out").mkdir()
            (run_dir / "out/menu-baseline-package.txt").write_text("menu\n")
            ledger_path = run_dir / "kit-status.md"
            ledger_path.write_text("## KIT D25 IN USE\n")
            status_cmd = run_dir / "menu-status"
            status_cmd.write_text('#!/bin/sh\nprintf "%s\\n" "$STATUS_JSON"\n')
            status_cmd.chmod(0o755)
            serial_cmd = run_dir / "menu-serial"
            serial_cmd.write_text("#!/bin/sh\nexit 1\n")
            serial_cmd.chmod(0o755)
            harness = "\n".join((
                "set -euo pipefail",
                'D="${D:?}"',
                'STATUS="${STATUS:?}"',
                'FES_SOURCE="$D/source"',
                'ROOT="$D"',
                'BASE="$D/baseline.json"',
                f'POLICY_DIR={ROOT / "scripts/powerboat"}',
                f'MENU_SCRIPTS={ROOT / "scripts"}',
                'KIT=D25',
                'KIT_ID=de25-j8g',
                'SERIAL=TRWU8J8G',
                'PR=481',
                'HEAD=0123456789abcdef',
                'PASS=1',
                'RESTORE=0',
                'BASE_SW=bundle',
                'software_settled() { :; }',
                'PKGS=(/tmp/test.fcore)',
                'PKG_SHAS=(deadbeef)',
                'fail() { printf "%s\\n" "$*" >> "$D/logs/driver.log"; }',
                'python3() { printf \'{"passed": true, "checks": {"baseline": true}, "boot_id_changed": false, "serial": "TRWU8J8G"}\n\'; return 0; }',
                'sleep() { :; }',
                'timeout() { shift 3; "$@"; }',
                epilogue,
            ))
            env = os.environ.copy()
            env.update({
                "D": str(run_dir),
                "STATUS": str(ledger_path),
                "STATUS_JSON": ready_status(),
                "HIL_DE25_MENU_STATUS_CMD": str(status_cmd),
                "HIL_DE25_MENU_SERIAL_CMD": str(serial_cmd),
                "HIL_DE25_RESTORE_RECHECK_SECS": "1",
                "HIL_DE25_RESTORE_RECHECK_INTERVAL": "1",
                "DE25_CLAIM_TOKEN": token,
            })
            res = subprocess.run(["/bin/bash", "-c", harness], check=False, capture_output=True, text=True, env=env)
            self.assertEqual(res.returncode, 0, res.stderr + res.stdout)
            ver = json.loads((run_dir / "out/restore-verification.json").read_text())
            self.assertEqual(ver.get("claim_token"), token)
            menu_dirs = list((run_dir / "out").glob("restore-menu.*"))
            self.assertEqual(len(menu_dirs), 1)
            self.assertEqual((menu_dirs[0] / "claim-token.txt").read_text().strip(), token)

        # 2. capture_baseline_menu_marker writes out/menu-baseline-package.claim
        cap_start = source.index("baseline_menu_package_line(){")
        cap_end = source.index("# Inode and size of one log file.")
        cap_fn = source[cap_start:cap_end]
        with tempfile.TemporaryDirectory(prefix="fes-de25-cap-claim-") as temporary:
            run_dir = Path(temporary)
            (run_dir / "logs").mkdir()
            (run_dir / "out").mkdir()
            kssh_dir = run_dir / "home/deano/lander-hilq/kits"
            kssh_dir.mkdir(parents=True)
            stub = kssh_dir / "kssh"
            stub.write_text('#!/bin/sh\necho "FES_MENU_READY seq=2 package=baseline-pkg"\n')
            stub.chmod(0o755)
            patched_cap = cap_fn.replace("/home/deano/lander-hilq/kits/kssh", str(stub))
            res = subprocess.run(
                ["/bin/bash", "-c", f'set -euo pipefail\nD={str(run_dir)!r}\nKIT=D25\n{patched_cap}\ncapture_baseline_menu_marker\n'],
                check=False, capture_output=True, text=True,
                env={**os.environ, "DE25_CLAIM_TOKEN": token},
            )
            self.assertEqual(res.returncode, 0, res.stderr + res.stdout)
            self.assertEqual((run_dir / "out/menu-baseline-package.txt").read_text().strip(), "baseline-pkg")
            self.assertEqual((run_dir / "out/menu-baseline-package.claim").read_text().strip(), token)

        # 3. CLAIMED=1 clears stale restore verification and menu-baseline-package files
        claim_idx = source.index("CLAIMED=1\n")
        start_idx = source.index('echo "START $TAG"', claim_idx)
        clear_block = source[claim_idx:start_idx]
        with tempfile.TemporaryDirectory(prefix="fes-de25-clear-stale-") as temporary:
            run_dir = Path(temporary)
            out_dir = run_dir / "out"
            out_dir.mkdir()
            stale = (
                "restore-verification.json",
                "restore-verification-first.json",
                "restore-verification-recheck.json",
                "menu-baseline-package.txt",
                "menu-baseline-package.claim",
            )
            for name in stale:
                (out_dir / name).write_text("stale\n")
            res = subprocess.run(
                ["/bin/bash", "-c", f'set -euo pipefail\nD={str(run_dir)!r}\n{clear_block}\n'],
                check=False, capture_output=True, text=True,
            )
            self.assertEqual(res.returncode, 0, res.stderr + res.stdout)
            for name in stale:
                self.assertFalse((out_dir / name).exists(), f"{name} should be removed at claim time")


def _commit_checkout(path: Path, files: dict[str, str]) -> str:
    path.mkdir(parents=True)
    env = os.environ.copy()
    env.update({
        "GIT_AUTHOR_NAME": "fes-test",
        "GIT_AUTHOR_EMAIL": "fes-test@example.com",
        "GIT_COMMITTER_NAME": "fes-test",
        "GIT_COMMITTER_EMAIL": "fes-test@example.com",
    })
    subprocess.run(["git", "init", "-b", "main"], cwd=path, check=True, capture_output=True, env=env)
    for name, text in files.items():
        dest = path / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_text(text)
    if not files:
        (path / "README").write_text("checkout\n")
    subprocess.run(["git", "add", "."], cwd=path, check=True, capture_output=True, env=env)
    subprocess.run(
        ["git", "-c", "commit.gpgsign=false", "commit", "-m", "checkout"],
        cwd=path, check=True, capture_output=True, env=env,
    )
    head = subprocess.run(
        ["git", "rev-parse", "HEAD"], cwd=path, check=True, capture_output=True, text=True, env=env,
    )
    return head.stdout.strip()


NATIVE = "boot_id=boot-1\nkernel=6.1\nmac=02:69:84:5a:00:43\nmounts\n"
NATIVE_SHA = hashlib.sha256(NATIVE.encode()).hexdigest()
BASELINE = {
    "schema": 1, "kit_id": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target", "image_sha256": "image",
    "kit_sw": "bundle", "boot_id": "boot-1", "baseline_state_sha256": NATIVE_SHA,
}
PRECHECK_MARKER = "# Check the kit against its recorded baseline"


def kit_state(*, lease: str = "free", boot_id: str = "boot-1", bundle: str = "bundle",
              native: str | None = None, core: str | None = None, image: str | None = "image") -> dict:
    if native is None and boot_id != "boot-1":
        native = NATIVE.replace("boot_id=boot-1", f"boot_id={boot_id}")
    native = NATIVE if native is None else native
    return {
        "kit": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target", "boot_id": boot_id,
        "host_health": {"target": {"artifacts": {"image_sha256": image}, "software": {"active_bundle": bundle}}},
        "agent_health": {"ready": True}, "agent_status": {"state": "idle", "observed_core": core},
        "lease": {"state": lease},
        "native_readonly": native, "native_sha256": hashlib.sha256(native.encode()).hexdigest(),
    }


class De25RestoreRecheckTests(unittest.TestCase):
    """Run the real verifier against snapshot sequences a settling kit produces."""

    def run_segment(self, segment: str, before: dict, afters: list[dict]) -> tuple[subprocess.CompletedProcess[str], str, str, str]:
        with tempfile.TemporaryDirectory(prefix="fes-de25-recheck-") as temporary:
            run_dir = Path(temporary)
            for sub in ("out", "logs", "seq", "source/scripts", "source/sources/FogCast"):
                (run_dir / sub).mkdir(parents=True)
            shutil.copy(ROOT / "scripts/de25_restore.py", run_dir / "source/scripts/de25_restore.py")
            (run_dir / "baseline.json").write_text(json.dumps(BASELINE))
            (run_dir / "out/baseline-before.json").write_text(json.dumps(before))
            if afters:
                (run_dir / "out/baseline-after.json").write_text(json.dumps(afters[0]))
            for index, state in enumerate(afters[1:]):
                (run_dir / f"seq/{index:03d}.json").write_text(json.dumps(state))
            # Each snapshot takes the next queued state; the last one repeats.
            (run_dir / "snapshot.py").write_text(
                "import pathlib, shutil, sys\n"
                f"queue = sorted(pathlib.Path({str(run_dir / 'seq')!r}).glob('*.json'))\n"
                "if not queue: sys.exit(1)\n"
                "shutil.copy(queue[0], sys.argv[3])\n"
                "if len(queue) > 1: queue[0].unlink()\n"
            )
            status = run_dir / "kit-status.md"
            status.write_text("## KIT D25 IN USE (de25-j8g) — owner HILQ, PR 2246\n")
            status_cmd = run_dir / "menu-status"
            status_cmd.write_text('#!/bin/sh\nprintf "%s\\n" "$STATUS_JSON"\n')
            status_cmd.chmod(0o755)
            self.menu_status_cmd = str(status_cmd)
            self.menu_status_json = ready_status()
            harness = "\n".join((
                "set -euo pipefail",
                f'D={run_dir}', f'STATUS={status}', f'FES_SOURCE={run_dir}/source', f'ROOT={run_dir}',
                f'BASE={run_dir}/baseline.json', f'POLICY_DIR={ROOT / "scripts/powerboat"}',
                f'MENU_SCRIPTS={ROOT / "scripts"}', "PR=2246", "HEAD=0123456789abcdef", "API=127.0.0.1:1",
                "KIT=D25", "KIT_ID=de25-j8g", "SERIAL=TRWU8J8G",
                "BASE_SW=bundle", "SOFTWARE_CLI=(true)", "PASS=1", "RESTORE=0", "CLAIMED=1",
                'software_settled() { :; }',
                "PKGS=(/tmp/test.fcore)", "PKG_SHAS=(deadbeef)",
                'fail() { printf "%s\\n" "$*" >> "$D/logs/driver.log"; }',
                'curl() { echo curl >> "$D/logs/calls.log"; }',
                'sleep() { :; }',
                'timeout() { shift 3; "$@"; }',
                segment,
                'echo "CLAIMED=$CLAIMED"',
            ))
            environment = dict(
                os.environ,
                HIL_DE25_RESTORE_RECHECK_SECS="4",
                HIL_DE25_RESTORE_RECHECK_INTERVAL="1",
                HIL_DE25_MENU_STATUS_CMD=self.menu_status_cmd,
                STATUS_JSON=self.menu_status_json,
                HIL_DE25_MENU_SERIAL_CMD="/bin/true",
            )
            result = subprocess.run(["bash", "-c", harness], capture_output=True, text=True, env=environment, timeout=60)
            log = (run_dir / "logs/driver.log").read_text() if (run_dir / "logs/driver.log").exists() else ""
            verdict = (run_dir / "verdict").read_text() if (run_dir / "verdict").exists() else ""
            self.record = json.loads((run_dir / "baseline.json").read_text())
            self.backups = sorted(p.name for p in run_dir.glob("baseline.before-boot-rerecord-*.json"))
            return result, status.read_text(), log, verdict

    def epilogue(self) -> str:
        source = DRIVER.read_text()
        return source[source.index(RESTORE_MARKER):]

    def precheck(self) -> str:
        source = DRIVER.read_text()
        start = source.index(PRECHECK_MARKER)
        last = source.index("if ! before_check; then", start)
        return source[start:source.index("\nfi\n", last) + 4]

    def test_restore_cannot_release_an_unconfirmed_selection(self) -> None:
        # Even with an active baseline, a clean snapshot and a ready MENU,
        # the supervisor could still have a replacement pending.
        segment = 'software_settled() { return 1; }\n' + self.epilogue()
        result, ledger, _, verdict = self.run_segment(segment, kit_state(), [kit_state()])
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("RESTORE_INCOMPLETE", ledger)
        self.assertIn("after_activation", ledger)
        self.assertEqual(verdict, "FAIL\n")

    def test_digest_alone_cannot_authorize_candidate_smoke(self) -> None:
        source = DRIVER.read_text()
        start = source.index("SW_READY=0")
        end = source.index("# MENU is a volatile development-core", start)
        # No kit or host operations. Exercise the real decision with one
        # poll and matching host health and runtime digest throughout.
        segment = source[start:end].replace("/home/deano/lander-hilq/kits/kssh", "runtime_sha")
        self.assertNotIn("/home/deano/", segment)
        fixtures = r"""
set -euo pipefail
D=$PWD FES_SOURCE=$PWD SW_BUNDLE_ID=candidate SW_RUNTIME_SHA=matching
SOFTWARE_CLI=(software) SW_BUNDLE=stub KIT=mock API=unused PR=1
mkdir -p out logs sources/FogCast
fail(){ echo "$*" >&2; }
seq(){ echo 1; }
sleep(){ :; }
timeout(){ shift; "$@"; }
runtime_sha(){ echo matching; }
software(){ if [ "$2" = status ]; then echo "$STATE"; fi; }
python3(){
  case "$1" in
    */snapshot.py) echo '{"host_health":{"target":{"software":{"active_bundle":"candidate"}}}}' >"$4";;
    */de25_kit_software.py) test "$(cat "$D/out/runtime-active.sha256")" = matching;;
    *) return 1;;
  esac
}
"""
        for selected, active, pending, want in (
            ("candidate", "candidate", None, "1"), ("other", "candidate", None, "0"),
            ("candidate", "other", None, "0"), ("candidate", "candidate", {"phase": "applying"}, "0"),
        ):
            with self.subTest(selected=selected, active=active, pending=pending), tempfile.TemporaryDirectory() as d:
                state = {"selected": selected, "pending": pending, "active_bundle": active}
                result = subprocess.run(["bash", "-c", fixtures + segment + '\necho "$SW_READY"'],
                                        env=dict(os.environ, STATE=json.dumps(state)), cwd=d,
                                        check=True, capture_output=True, text=True, timeout=5)
                self.assertEqual(result.stdout.strip(), want, result.stderr)

    def test_settling_lease_is_rechecked_and_released(self) -> None:
        # The SA2 and ZX81 runs: the first snapshot still saw a held lease.
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(lease="held"), kit_state(lease="held"), kit_state()])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("RESTORE_INCOMPLETE", ledger)
        self.assertIn("restore verified on read-only re-check", log)
        self.assertEqual(verdict, "PASS\n")

    def test_lease_that_never_frees_stays_blocked_with_reason(self) -> None:
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(lease="held"), kit_state(lease="held")])
        self.assertEqual(result.returncode, 1)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertIn("failed: after_lease_free", ledger)
        self.assertIn("repeating Stop and baseline activation once", log)
        self.assertEqual(verdict, "FAIL\n")

    def test_reboot_during_run_rerecords_boot_and_releases(self) -> None:
        # A clean Linux reboot changes only boot_id. That must not take the kit
        # out of dispatch, and the saved baseline moves to the new boot.
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(boot_id="boot-2"), kit_state()])
        self.assertEqual(result.returncode, 0, result.stderr + log)
        self.assertIn("KIT D25 FREE (baseline verified)", ledger)
        self.assertNotIn("RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("re-check ", log)
        self.assertIn("baseline boot ID re-recorded by PR 2246", ledger)
        self.assertIn("boot-1 -> boot-2", ledger)
        self.assertEqual(self.record["boot_id"], "boot-2")
        self.assertEqual(self.record["baseline_state_sha256"], kit_state(boot_id="boot-2")["native_sha256"])
        self.assertEqual(len(self.backups), 1)
        self.assertEqual(verdict, "PASS\n")

    def test_reboot_with_native_drift_stays_blocked(self) -> None:
        changed = NATIVE.replace("boot_id=boot-1", "boot_id=boot-2").replace("kernel=6.1", "kernel=6.2")
        result, ledger, log, verdict = self.run_segment(
            self.epilogue(), kit_state(), [kit_state(boot_id="boot-2", native=changed)])
        self.assertEqual(result.returncode, 1, result.stderr + log)
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", ledger)
        self.assertNotIn("re-check ", log)
        self.assertNotIn("re-recorded", ledger)
        self.assertEqual(self.record["boot_id"], "boot-1")
        self.assertEqual(self.backups, [])
        self.assertEqual(verdict, "FAIL\n")

    def test_reboot_alone_rerecords_boot_id_and_continues(self) -> None:
        # The 2026-12-03 12:45 case: a cold boot left the record on the old boot ID.
        result, ledger, log, verdict = self.run_segment(self.precheck(), kit_state(boot_id="boot-2"), [])
        self.assertEqual(result.returncode, 0, result.stderr + log)
        self.assertIn("CLAIMED=1", result.stdout)
        self.assertIn("baseline boot ID re-recorded by PR 2246", ledger)
        self.assertIn("boot-1 -> boot-2", ledger)
        self.assertNotIn("BASELINE_MISMATCH", ledger)
        self.assertEqual(self.record["boot_id"], "boot-2")
        self.assertEqual(self.record["baseline_state_sha256"], kit_state(boot_id="boot-2")["native_sha256"])
        self.assertEqual(len(self.backups), 1)
        self.assertEqual(verdict, "")

    def assert_blocked_without_rerecord(self, before: dict, failed: str) -> None:
        result, ledger, log, verdict = self.run_segment(self.precheck(), before, [])
        self.assertEqual(result.returncode, 3, result.stderr)
        self.assertIn("BASELINE_MISMATCH before any change", ledger)
        self.assertIn(failed, ledger)
        self.assertNotIn("re-recorded", ledger)
        self.assertNotIn("FREE (baseline verified)", ledger)
        self.assertEqual(self.record["boot_id"], "boot-1")
        self.assertEqual(self.backups, [])
        self.assertEqual(verdict, "NOTSTARTED\n")

    def test_reboot_with_changed_native_state_blocks(self) -> None:
        changed = NATIVE.replace("boot_id=boot-1", "boot_id=boot-2").replace("kernel=6.1", "kernel=6.2")
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", native=changed), "before_boot_id")

    def test_reboot_with_other_bundle_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", bundle="other"), "before_bundle")

    def test_reboot_with_unreported_image_and_no_receipt_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", image=None), "before_image")

    def test_reboot_with_lease_held_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", lease="held"), "before_lease_free")

    def test_reboot_with_a_core_running_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", core="fes.zx81"),
                                             "kit is not idle at the MENU")

    def test_boot_line_disagreeing_with_snapshot_blocks(self) -> None:
        self.assert_blocked_without_rerecord(kit_state(boot_id="boot-2", native=NATIVE), "before_boot_id")

    def test_matching_kit_passes_precheck(self) -> None:
        result, ledger, log, verdict = self.run_segment(self.precheck(), kit_state(), [])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("CLAIMED=1", result.stdout)
        self.assertNotIn("BASELINE_MISMATCH", ledger)

    def test_pool_held_claim_accepts_matching_parent_claim_and_rejects_mismatch(self) -> None:
        source = DRIVER.read_text()
        start = source.index('if [ "${DE25_POOL_HELD:-0}" = 1 ]; then')
        end = source.index('\npython3 - "$BASE"', start)
        claim_block = source[start:end]
        ok_env = kit_state()
        with mock.patch.dict(os.environ, {"DE25_POOL_HELD": "1", "DE25_SERIAL": "TRWU8J8G"}):
            result, _, _, verdict = self.run_segment(
                'printf "## KIT D25 IN USE (TRWU8J8G) — owner de25-pool-run\\n" > "$STATUS"\n' + claim_block,
                ok_env, [],
            )
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertEqual(verdict, "")

        with mock.patch.dict(os.environ, {"DE25_POOL_HELD": "1", "DE25_SERIAL": "TRWU8CBL"}):
            result, _, _, verdict = self.run_segment(claim_block, ok_env, [])
        self.assertEqual(result.returncode, 3)
        self.assertIn("DE25_POOL_HELD serial mismatch", result.stdout)
        self.assertEqual(verdict, "NOTSTARTED\n")

    def test_network_video_default_and_conformance_audio_url(self) -> None:
        source = DRIVER.read_text()
        self.assertIn('cf_cmd.extend(["--audio-url", ORIGIN + "/api/v1/session/audio/stream?format=wav"])', source)
        branch = source[source.index('  else\n    EFFECTIVE_VIDEO_MODE='):source.index('    if [ "$USE_NETWORK_VIDEO" = 1 ]; then')]
        self.assertIn("network|auto|\"\")\n        USE_NETWORK_VIDEO=1", branch)
        self.assertIn("hdmi)\n        USE_NETWORK_VIDEO=0", branch)
        self.assertIn('if [[ "$CORE_ID" = fes.menu || "$CORE_ID" = fes.ramtest ]] && [ "${DE25_CAPTURE_MODE:-}" != "network" ]; then', branch)

    def test_pong_conformance_uses_raw_frames_even_with_hdmi_selected(self) -> None:
        source = DRIVER.read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = source.index("\n", source.index(marker)) + 1
        patcher = ast.parse(source[start:source.index("\nPY\n", start)])
        assignment = next(n for n in patcher.body if isinstance(n, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == "new_video" for t in n.targets))
        code = ast.literal_eval(assignment.value)
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            tool = out / "conformance.py"
            tool.touch()
            for core, expected in (("mister.pong", "http://kit/api/v1/session/frame?source=raw&format=png"),
                                   ("mister.ultratank", "/dev/video0")):
                with self.subTest(core=core):
                    proc = mock.Mock()
                    proc.run.return_value = mock.Mock(returncode=3, stdout="", stderr="")
                    scope = {"os": os, "sys": sys, "subprocess": proc, "json": json,
                             "PKG": out / "test.fcore", "ORIGIN": "http://kit", "FOGCAST": "fogcast",
                             "VID": "/dev/video0", "OUT": out, "pid": "p1", "R": {},
                             "ok": True, "s1": {}, "s2": {}, "check": mock.Mock()}
                    exec("def invoke():\n" + code, scope)
                    with mock.patch.dict(os.environ, {"C_CORE_ID": core, "C_CONFORMANCE_TOOL": str(tool),
                                                     "C_KIT": "D25"}, clear=True):
                        scope["invoke"]()
                    argv = proc.run.call_args.args[0]
                    self.assertEqual(argv[argv.index("--video") + 1], expected)

    def test_rushn_raw_capture_with_hdmi_selected(self) -> None:
        import urllib.request

        source = DRIVER.read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = source.index("\n", source.index(marker)) + 1
        patcher = ast.parse(source[start:source.index("\nPY\n", start)])
        assignment = next(n for n in patcher.body if isinstance(n, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == "http_grab_wrapper" for t in n.targets))
        wrapper = ast.literal_eval(assignment.value)
        with tempfile.TemporaryDirectory() as tmp:
            physical_grab = mock.Mock(return_value="physical")
            scope = {"grab": physical_grab, "VID": "/dev/video0", "ORIGIN": "http://kit",
                     "FR": Path(tmp), "os": os, "time": time, "subprocess": subprocess,
                     "log": lambda *args: None}
            exec(wrapper, scope)
            opener = mock.Mock()
            opener.open.side_effect = OSError("capture unavailable")
            with mock.patch.dict(os.environ, {"C_CORE_ID": "mister.rshnatk"}), \
                    mock.patch.object(urllib.request, "build_opener", return_value=opener), \
                    mock.patch.object(time, "sleep"):
                self.assertEqual(scope["grab"]("00-home"), "physical")
                for name in ("10-core", "11-core"):
                    self.assertIsNone(scope["grab"](name))
                self.assertTrue(opener.open.called)
                for call in opener.open.call_args_list:
                    self.assertEqual(call.args[0].full_url, "http://kit/api/v1/session/frame?source=raw&format=png")
                self.assertEqual(physical_grab.call_count, 1)

    def test_network_core_video_ready_accepts_native_dimensions(self) -> None:
        source = DRIVER.read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = source.index("\n", source.index(marker)) + 1
        patcher = source[start:source.index("\nPY\n", start)]

        base_hilcore = "\n".join((
            "import json, os, subprocess, sys, time",
            "from pathlib import Path",
            'ORIGIN = "http://127.0.0.1:8787"',
            "R = {'checks': {}}",
            "PKG = Path('/tmp/core.fcore')",
            "TARGET = 'de25'",
            "VID = os.environ['TEST_VID']",
            "FOGCAST = '/bin/false'",
            "OUT = Path(os.environ['TEST_OUT'])",
            "FR = OUT / 'fr'",
            "FR.mkdir(parents=True, exist_ok=True)",
            "FRAMES_BY_NAME = json.loads(os.environ['TEST_FRAMES'])",
            "def grab(name, attempts=1, settle_bad_shas=None):",
            "    return FRAMES_BY_NAME.get(name)",
            "def core_video_ready(frame, bad, home):",
            "    return bool(frame) and frame.get('settled') is True and (frame.get('w'), frame.get('h')) == (1920, 1080) and frame.get('center_sha') not in bad and frame.get('center_sha') not in home",
            "def check(name, ok, detail=''):",
            "    R['checks'][name] = bool(ok)",
            "def cli(*args): return {'package_id': 'a' * 64}",
            "def req(path, label): return {'state': 'idle'}",
            "def kit(cmd): return 0, ''",
            "def run():",
            "    ss = {'session_id': 's1'}",
            "    game = {'id': 'g1'}",
            "    bad = {'0000000000000000'}",
            '    s = HOME = grab("00-home", 3); check("home_renders", s and s["bright_frac"] > 0.01, str(s))',
            '    inst = cli("core-install", "core-install", str(PKG)); pid = inst.get("package_id"); R["package_id"] = pid',
            '    entry = {"core_id": os.environ.get("C_CORE_ID")}',
            '    for rom in json.loads(os.environ.get("TEST_ROMS", "[]")):',
            '        current = json.loads(os.environ.get("TEST_ROM_SELECTION", "{}"))',
            '        plan = hil_rom.rom_plan({"rom": rom}, entry.get("core_id"), current)',
            '    s1 = grab("10-core", 1, settle_bad_shas=bad); s2 = grab("11-core", 10, settle_bad_shas=bad)',
            '    ok = core_video_ready(s1, bad, {(HOME or {}).get("center_sha")})',
            '    check("core_video", ok, f"{s1} / {s2} (bright_frac info only)")',
            '    rc, lc = kit("curl -s -m5 --unix-socket /run/fogcast/local-control.sock http://local-control/v1/local/status")',
            '    check("idle_after_stop", \'"phase":"idle"\' in lc, lc[:160])',
            '    if True:',
            '        s = grab("20-home-after-stop", 2); check("home_after_stop", s and s["bright_frac"] > 0.01, str(s))',
            "run()",
            "(OUT / 'checks.json').write_text(json.dumps(R['checks']))",
        )) + "\n"

        home = {"w": 1280, "h": 720, "center_sha": "home000000000000", "bright_frac": 0.6}
        net_vid = "http://127.0.0.1:19789/api/v1/session/video/frame?source=auto&format=png"
        hdmi_vid = "/dev/v4l/by-id/usb-hdmi-capture-video-index0"

        cases = (
            ("rushn_diagnostic", "mister.rshnatk", net_vid, {"w": 240, "h": 224, "center_sha": "0be79613cc1cc2e1", "bright_frac": 0.9369, "settled": True}, True),
            ("rushn_diagnostic_hdmi", "mister.rshnatk", hdmi_vid, {"w": 240, "h": 224, "center_sha": "0be79613cc1cc2e1", "bright_frac": 0.9369, "settled": True}, True),
            ("rushn_black", "mister.rshnatk", net_vid, {"w": 240, "h": 224, "center_sha": "1c71ec6b184ef378", "bright_frac": 0.0, "settled": True}, True),
            ("spectrum_net_native_ok", "fes.spectrum", net_vid, {"w": 320, "h": 240, "center_sha": "a2848b91919284fb", "bright_frac": 1.0, "settled": True}, True),
            ("spectrum_net_zero_width", "fes.spectrum", net_vid, {"w": 0, "h": 240, "center_sha": "a2848b91919284fb", "bright_frac": 1.0, "settled": True}, False),
            ("spectrum_net_unsettled", "fes.spectrum", net_vid, {"w": 320, "h": 240, "center_sha": "a2848b91919284fb", "bright_frac": 1.0, "settled": False}, False),
            ("spectrum_net_same_as_home", "fes.spectrum", net_vid, {"w": 320, "h": 240, "center_sha": "home000000000000", "bright_frac": 1.0, "settled": True}, False),
            ("spectrum_net_bad_sha", "fes.spectrum", net_vid, {"w": 320, "h": 240, "center_sha": "0000000000000000", "bright_frac": 0.0, "settled": True}, False),
            ("pcxt_net_1280x720_ok", "fes.pcxt-dos", net_vid, {"w": 1280, "h": 720, "center_sha": "bbbbbbbbbbbbbbbb", "bright_frac": 0.2, "settled": True}, True),
            ("pcxt_net_320x240_rejected", "fes.pcxt-dos", net_vid, {"w": 320, "h": 240, "center_sha": "bbbbbbbbbbbbbbbb", "bright_frac": 0.2, "settled": True}, False),
            ("hdmi_requires_1080p_rejects_320x240", "fes.spectrum", hdmi_vid, {"w": 320, "h": 240, "center_sha": "a2848b91919284fb", "bright_frac": 1.0, "settled": True}, False),
            ("hdmi_accepts_1080p", "fes.spectrum", hdmi_vid, {"w": 1920, "h": 1080, "center_sha": "a2848b91919284fb", "bright_frac": 1.0, "settled": True}, True),
        )

        with tempfile.TemporaryDirectory(prefix="fes-de25-core-video-net-") as temporary:
            root = Path(temporary)
            driver = root / "hil-de25-core.py"
            driver.write_text(base_hilcore)
            subprocess.run(["python3", "-c", patcher, str(driver)], check=True)
            # Short-circuit network grab I/O so each subtest directly exercises
            # the patched core_video readiness expression for the given frame.
            patched = driver.read_text()
            driver.write_text(patched.replace(
                "def run():",
                "def grab(name, *a, **kw):\n    return FRAMES_BY_NAME.get(name)\ndef run():",
                1,
            ))
            for label, core_id, vid, core_frame, expected in cases:
                with self.subTest(label=label):
                    out = root / label
                    out.mkdir()
                    env = {
                        **os.environ,
                        "C_API": "http://127.0.0.1:19789",
                        "C_CORE_ID": core_id,
                        "C_GAME_TOOL": str(ROOT / "scripts/powerboat/de25_hil_games.py"),
                        "C_KIT": "D25",
                        "C_PKG": "/tmp/core.fcore",
                        "TEST_VID": vid,
                        "TEST_OUT": str(out),
                        "TEST_FRAMES": json.dumps({
                            "00-home": home,
                            "10-core": core_frame,
                            "11-core": core_frame,
                            "20-home-after-stop": home,
                        }),
                    }
                    subprocess.run(["python3", str(driver)], check=True, env=env)
                    checks = json.loads((out / "checks.json").read_text())
                    self.assertIs(checks["core_video"], expected)
                    if core_id == "mister.rshnatk":
                        self.assertIs(checks["rshnatk_diagnostic_frame"], label.startswith("rushn_diagnostic"))

    def test_amiga_smoke_waits_for_the_diagnostics_result(self) -> None:
        source = DRIVER.read_text()
        first = source.index('        if core_id == "fes.amiga" or')
        block = textwrap.dedent(source[first:source.index("        frames = [str(FR", first)])
        for core_id, looks in (("fes.amiga-1200-ntsc", 3), ("fes.amiga", 0), ("fes.zx81", 3)):
            with self.subTest(core_id=core_id, looks=looks), tempfile.TemporaryDirectory() as tmp:
                left, grabbed = [looks], []

                def unfinished(_frame):
                    left[0] -= 1
                    return left[0] >= 0
                with mock.patch("runpy.run_path", return_value={"amiga_unfinished": unfinished}):
                    exec(block, {"core_id": core_id, "tool": "tool", "time": time, "FR": Path(tmp),
                                 "names": ("10-core", "11-core"), "grab": lambda *args: grabbed.append(args)})
                # Each look that isn't final takes both frames again: three looks, so three rounds.
                self.assertEqual(len(grabbed), 2 * looks if core_id != "fes.zx81" else 0)

    def test_dynamic_de25_kit_profile_from_baseline(self) -> None:
        source = DRIVER.read_text()
        start = source.index('case "$KIT" in')
        end = source.index('\nSTATUS=$KS/de25-$SERIAL-STATUS.md', start)
        kit_case = source[start:end]
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp)
            baseline = bdir / "current-restore-de25-TRWU8K03.json"
            baseline.write_text(json.dumps({
                "kit_id": "de25-k03",
                "serial": "TRWU8K03",
                "target_id": "11111111-2222-3333-4444-555555555555",
                "address": "http://192.168.10.203:8182",
                "mac": "02:AA:BB:CC:DD:03",
            }))
            script = (
                f'KIT=K03\n{kit_case}\n'
                'printf "%s|%s|%s|%s|%s|%s|%s\\n" "$KIT_ID" "$SERIAL" "$TARGET_ID" "$ADDR" "$MAC" "$API_PORT" "$BASE"\n'
            )
            env = {**os.environ, "DE25_BASELINES_DIR": str(bdir)}
            res = subprocess.run(["bash", "-euo", "pipefail", "-c", script], env=env, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, res.stderr + res.stdout)
            fields = res.stdout.strip().split("|")
            self.assertEqual(fields[:5], ["de25-k03", "TRWU8K03", "11111111-2222-3333-4444-555555555555", "192.168.10.203", "02:aa:bb:cc:dd:03"])
            self.assertTrue(19900 <= int(fields[5]) < 20400)
            self.assertEqual(fields[6], str(baseline))

            bad = subprocess.run(["bash", "-euo", "pipefail", "-c", f'KIT=B\n{kit_case}\n'], env=env, capture_output=True, text=True)
            self.assertEqual(bad.returncode, 2)
            self.assertIn("DE25 runner refuses kit B", bad.stdout)

            mismatch_env = {**env, "DE25_SERIAL": "TRWU8OTH", "DE25_RESTORE_BASELINE": str(baseline)}
            mismatch = subprocess.run(["bash", "-euo", "pipefail", "-c", f'KIT=K03\n{kit_case}\n'],
                                      env=mismatch_env, capture_output=True, text=True)
            self.assertEqual(mismatch.returncode, 2)
            self.assertIn("DE25 runner refuses kit K03", mismatch.stdout)


if __name__ == "__main__":
    unittest.main()
