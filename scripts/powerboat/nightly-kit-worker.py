#!/usr/bin/env python3
"""Accept a digest-bound request from the protected qualification store on chip."""
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import tarfile
import time
import tomllib

BASE = Path.home() / ".local/share/fes-qualification"
FARM = "fes-build-3090"
STORE = "/home/deano/.local/share/fes-qualification/store"
QUEUE = Path.home() / "lander-hilq"
# The farm's own fes-system/fes clone; ~/fes on Powerboat tracks the retired DeanoC/fes.
REPO = BASE / "fes-system"
sys.path.insert(0, str(REPO / "scripts"))
from core_dev_accept import candidate_arguments

# Capture selection lives in the sibling de25_pool from this same checkout.
_pool_spec = importlib.util.spec_from_file_location(
    "_nightly_de25_pool", Path(__file__).resolve().parent / "de25_pool.py")
de25_pool = importlib.util.module_from_spec(_pool_spec)
_pool_spec.loader.exec_module(de25_pool)


NIGHTLY_RUN = r"https://github\.com/(fes-system/(?:fes|fes-distribution))/actions/runs/([0-9]+)/attempts/([0-9]+)"
DISTRIBUTION = "fes-system/fes-distribution"
# The fes commit a distribution commit pins (ADR 0015).
DISTRIBUTION_FES_PIN = "config/fes.toml"


def gh_json(path):
    return json.loads(subprocess.check_output(["gh", "api", path]))


def nightly_run(url, sha=None):
    """(repository, API path, run) of a main nightly run attempt, checked."""
    match = re.fullmatch(NIGHTLY_RUN, url or "")
    if not match:
        raise ValueError("missing main nightly simulation receipt")
    path = f"repos/{match[1]}/actions/runs/{match[2]}/attempts/{match[3]}"
    workflow = gh_json(path)
    if (workflow["head_branch"], workflow["path"]) != ("main", ".github/workflows/nightly.yml") or (
            sha is not None and workflow["head_sha"] != sha) or workflow["event"] not in ("schedule", "workflow_dispatch"):
        raise ValueError("source does not match the main nightly workflow")
    return match[1], path, workflow


def check_nightly_runs(simulation, head):
    """The receipt's qualifying nightly reached hardware qualification for head.

    It is fes's own nightly at head, or the distribution repository's nightly
    at a commit pinning head, which then names fes's nightly at head (whose
    simulations it read) as fes_run_url.
    """
    repository, path, workflow = nightly_run(simulation.get("run_url"))
    if repository == DISTRIBUTION:
        if simulation.get("distribution") != workflow["head_sha"]:
            raise ValueError("receipt names another distribution commit than its nightly ran")
        pin = subprocess.check_output(["gh", "api", f"repos/{DISTRIBUTION}/contents/{DISTRIBUTION_FES_PIN}"
                                       f"?ref={workflow['head_sha']}", "-H", "Accept: application/vnd.github.raw"])
        if tomllib.loads(pin.decode()).get("commit") != head:
            raise ValueError("distribution nightly does not pin this main")
        nightly_run(simulation.get("fes_run_url"), head)
    elif workflow["head_sha"] != head or "fes_run_url" in simulation or "distribution" in simulation:
        raise ValueError("source does not match the main nightly workflow")
    jobs = subprocess.check_output(["gh", "api", "--paginate", path + "/jobs?per_page=100",
                                   "--jq", '.jobs[] | select(.name=="qualification") | .status'])
    if jobs.strip() not in (b"in_progress", b"completed"):
        raise ValueError("main nightly has not reached hardware qualification")


def check_distribution(req):
    """The pins this request's recipes come from are the distribution commit it names.

    A distribution nightly's request names its distribution commit, and the
    launcher checks that commit out as FES_DISTRIBUTION before any recipe is
    read (ADR 0015). fes's own nightly names none and reads fes's pins."""
    commit = req.get("distribution")
    checkout = os.environ.get("FES_DISTRIBUTION")
    if commit is None:
        if checkout:
            raise ValueError("FES_DISTRIBUTION is set for a request that names no distribution")
        return
    if not re.fullmatch("[a-f0-9]{40}", commit) or not checkout:
        raise ValueError("invalid distribution commit")
    if subprocess.check_output(["git", "-C", checkout, "rev-parse", "HEAD"], text=True).strip() != commit:
        raise ValueError("FES_DISTRIBUTION is not the request's distribution commit")


# DE10 MENU is an image service package: kit software boots the one the OS
# image selects (docs/core-packages.md), and no kit test may change the image.
DE10_MENU_SELECTION = "/usr/share/mister-runtime/selections/fes-menu.package.toml"
NEEDS_IMAGE_EXIT = 5


class NeedsImage(Exception):
    """The cell needs a kit image or kit software that the kits don't have yet.

    The nightly holds such a cell back with the reason and tries it again the
    next night, instead of failing it.
    """


def baseline_menu_package():
    """The MENU package the DE10 kits' baseline image boots, read from its rootfs on this host."""
    current = json.loads((QUEUE / "current.json").read_bytes())
    image, rootfs = current["image_good"], Path(current["image_rootfs"])
    if rootfs.parent.name != "image-" + image[:8]:
        raise ValueError("baseline rootfs is not the baseline image")
    text = subprocess.check_output(["/sbin/debugfs", "-R", "cat " + DE10_MENU_SELECTION, str(rootfs)],
                                   stderr=subprocess.DEVNULL, timeout=60)
    selection = tomllib.loads(text.decode())
    if selection.get("core_id") != "fes.menu" or not re.fullmatch("[a-f0-9]{64}", selection.get("package_id", "")):
        raise ValueError("baseline image has no readable MENU selection")
    return image, selection["package_id"]


def canonical(value):
    return (json.dumps(value, sort_keys=True, separators=(",", ":")) + "\n").encode()


def sha(data):
    return hashlib.sha256(data).hexdigest()


# Family names from hil_requirements expand to the kits this worker can drive.
# HILQ names J8G "D25". Every DE25 claim goes through de25_pool's FIFO queue,
# which picks the kit.
TYPE_KITS = {"DE10": ["B", "A"], "DE25": ["CBL", "D25"]}
DE25_KITS = {"TRWU8J8G": "D25", "TRWU8CBL": "CBL"}
DE25_SERIALS = {kit: serial for serial, kit in DE25_KITS.items()}


def _de25_kit_maps():
    """Return (serial->short, short->serial) for known and discovered DE25 kits."""
    kits = dict(DE25_KITS)
    status_dir = os.environ.get("DE25_KIT_STATUS_DIR")
    if status_dir:
        boards = de25_pool.discover_boards(status_dir=status_dir)
    else:
        home_status = Path.home() / "kit-status"
        boards = (de25_pool.discover_boards(status_dir=home_status)
                  if home_status.is_dir() else de25_pool.discover_boards())
    for serial in sorted(boards):
        if serial not in kits:
            short = de25_pool.short_name(serial)
            if short in kits.values():
                raise ValueError(f"DE25 short name {short!r} collides for serial {serial!r}")
            kits[serial] = short
    serials = {kit: serial for serial, kit in kits.items()}
    return kits, serials


def concrete_kits(board, names):
    """Expand type tokens, and keep a letter or serial as that one kit."""
    de25_kits, de25_serials = _de25_kit_maps()
    allowed = list(de25_serials) if board == "de25-nano" else TYPE_KITS["DE10"]
    expanded = []
    for name in names:
        if name == "DE25":
            chosen = [kit for kit in TYPE_KITS["DE25"] if kit in de25_serials]
            for kit in sorted(de25_serials):
                if kit not in chosen:
                    chosen.append(kit)
        elif name in TYPE_KITS:
            chosen = TYPE_KITS[name]
        elif name in de25_kits:
            chosen = [de25_kits[name]]
        else:
            chosen = [name]
        for kit in chosen:
            if kit not in allowed:
                raise ValueError("registered kit incompatible with board")
            if kit not in expanded:
                expanded.append(kit)
    return expanded


def kit_is_free(kit):
    """A DE10 kit's last ledger heading, and whether it says FREE."""
    entries = (Path.home() / "kit-status" / f"kit{kit}-STATUS.md").read_text().splitlines()
    heading = next((s for s in reversed(entries) if s.startswith("## ")), "")
    # A deliberate HELD keep-out (scripts/powerboat/kit_hold.py) is never free,
    # whatever text follows its state.
    state = re.search(r"\bKIT \S+ (FREE|IN USE|HELD|HOLD|RESTORE_INCOMPLETE|CLAIMED)\b", heading)
    if state and state.group(1) in ("HELD", "HOLD"):
        return heading, False
    return heading, f"KIT {kit} FREE" in heading


# A cell waits its turn rather than failing: PR runs share these kits, and a
# DE25 queue can be hours long. The nightly's own time limit bounds the run.
KIT_WAIT_SECONDS = 8 * 3600
# A claimed or free kit that never starts the run needs a person, not more tries.
# A kit that another job took first doesn't count: that wait ends by itself.
MAX_NOT_STARTED = 3
KIT_TAKEN = re.compile(r"kit [AB] (paired )?lock held|kit [AB] not FREE")


def not_started_reason(evidence):
    """Why hil-core.sh ended a DE10 run before it claimed the kit."""
    log = evidence / "logs/driver.log"
    found = re.findall(r"DONE verdict=NOTSTARTED (.*)", log.read_text(errors="replace")) if log.exists() else []
    return found[-1].strip() if found else "no reason recorded"


def kit_wait_settings():
    def integer(name, default):
        value = os.environ.get(name)
        if value is None:
            return default
        try:
            parsed = int(value)
        except ValueError as error:
            raise ValueError(f"{name} must be an integer") from error
        if parsed < 0:
            raise ValueError(f"{name} must not be negative")
        return parsed

    wait = integer("FES_NIGHTLY_KIT_WAIT_SECONDS", KIT_WAIT_SECONDS)
    poll = integer("FES_NIGHTLY_KIT_POLL_SECONDS", 60)
    if poll == 0:
        raise ValueError("FES_NIGHTLY_KIT_POLL_SECONDS must be greater than zero")
    return wait, poll


DE25_HDMI_ONLY_CORES = frozenset({"fes.menu", "fes.ramtest"})


def cell_video_mode(req):
    if req["board"] != "de25-nano":
        return "none"
    video = req["hil"].get("video")
    if video is False or video == "none":
        return "none"
    if video == "hdmi":
        return "hdmi"
    if video == "network":
        return "network"
    core = req.get("core", "")
    # fes.menu/fes.ramtest check physical scanout.
    if core in DE25_HDMI_ONLY_CORES:
        return "hdmi"
    if os.environ.get("FES_DE25_NETWORK_VIDEO") == "0":
        return "hdmi"
    # Default DE25 CPU-HDMI cores to network frame/audio capture so any free
    # DE25 kit can run them in parallel without contending for the HDMI switch.
    return "network"


def kit_log(message):
    try:
        print(f"nightly kit worker: {message}", file=sys.stderr, flush=True)
    except OSError:
        pass  # The farm hung up. Finish the run: its result is kept for the next nightly.


def de25_pool_command(req, video_mode, wait_seconds):
    """The de25_pool.py call that queues for this cell's kit and runs the job on it."""
    _, serials = _de25_kit_maps()
    names = req["hil"]["kits"]
    kits = concrete_kits("de25-nano", names)
    command = [sys.executable, de25_pool.__file__, "--owner", "nightly-" + req["core"],
               "--needs-video", {"none": "no"}.get(video_mode, video_mode)]
    if "DE25" not in names:
        if len(kits) != 1:
            raise ValueError("name one DE25 kit, or DE25 for any")
        command += ["--kit", serials[kits[0]]]
    elif video_mode != "hdmi":
        command += ["--joined-kits"]
    if wait_seconds:
        command += ["--wait", "--wait-timeout", str(wait_seconds)]
    return [*command, "--run"]


def fetch(relative):
    return subprocess.check_output(["ssh", "-oBatchMode=yes", FARM, "cat", STORE + "/" + relative])


# Cores whose kit check reads files of the core itself: a font, a test disk.
CORE_FILE_CHECKS = {"fes.pcxt-dos", "fes.pc386", "fes.pcp5"}


def stage_native_tree(native, output):
    """The tree a native family's package was built from, for checks that read the core's own files."""
    # Imported here so that it comes from the frozen checkout: at load time REPO's
    # clone, which may be at another revision, is still first on the path.
    import native_core
    record = native_core.assemble(REPO, native["repo"], native["commit"], output)
    if (record["fes_ref"], record["assembled_commit"]) != (native["fes_ref"], native["assembled"]):
        raise ValueError("assembled family tree differs from the request")
    return output


def stage_hil_check(head, policy_head, hil, root, native=False):
    if not hil["check"]:
        return None
    pc386_check = "scripts/powerboat/nightly-pc386-smoke.py"
    if hil["check"] == pc386_check:
        names = (pc386_check, "scripts/de25_pc386_smoke.py", "scripts/de25_conformance.py",
                 "scripts/de25_boot_screen.py", "scripts/pcxt_game_audio_capture.py",
                 "scripts/de25_quake_benchmark.py")
        for name in names:
            dest = root / name
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(subprocess.check_output(["git", "-C", REPO, "show", policy_head + ":" + name]))
            expected = hil["sha256"] if name == pc386_check else hil.get("smoke_adapters", {}).get(name)
            if sha(dest.read_bytes()) != expected:
                raise ValueError("registered pc386 HIL input differs from request: " + name)
        checker = root / pc386_check
        return checker
    if hil["check"] != "scripts/pcxt_dos_hil_acceptance.py":
        raise ValueError("no capture adapter for registered HIL check " + hil["check"])
    # Run the checker with the CGA font lock and bytes of the packaged core. For
    # a native family's package they are in its own tree (stage_native_tree).
    firmware = "sources/misteross/cores/fes-pcxt/firmware/"
    fonts = () if native else (firmware + "hardware-dos.json", firmware + "cga-font-8x8.bin")
    for name in (hil["check"], *fonts):
        dest = root / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        revision = policy_head if name == hil["check"] else head
        dest.write_bytes(subprocess.check_output(["git", "-C", REPO, "show", revision + ":" + name]))
    checker = root / hil["check"]
    if sha(checker.read_bytes()) != hil["sha256"]:
        raise ValueError("registered HIL checker differs from request")
    return checker


def stage_fogcast_client(policy_head, root):
    """Build the DE10 HIL FogCast client from the same frozen policy revision.

    HILQ's own client is older than the package formats the nightly builds."""
    if not re.fullmatch("[a-f0-9]{40}", policy_head):
        raise ValueError("invalid FogCast client source revision")
    root.mkdir(parents=True, exist_ok=True)
    client = root / "fogcast"
    with tempfile.TemporaryDirectory(dir=root, prefix="source-") as temporary:
        source = Path(temporary)
        archive = source / "source.tar"
        subprocess.run(["git", "-C", REPO, "archive", "--format=tar", "--output", archive,
                        policy_head, "sources/FogCast", "sources/misteross/expansion"],
                       check=True, timeout=120)
        with tarfile.open(archive, "r:") as source_archive:
            for member in source_archive:
                name = Path(member.name)
                if name.is_absolute() or ".." in name.parts or not name.parts or name.parts[0] != "sources":
                    raise ValueError("unsafe FogCast client source path")
                destination = source / name
                if member.isdir():
                    destination.mkdir(parents=True, exist_ok=True)
                elif member.isfile():
                    destination.parent.mkdir(parents=True, exist_ok=True)
                    with source_archive.extractfile(member) as src, destination.open("xb") as dst:
                        shutil.copyfileobj(src, dst)
                    destination.chmod(member.mode & 0o777)
                else:
                    raise ValueError("FogCast client source contains a link or special file")
        env = dict(os.environ, GOWORK="off")
        for name in ("GOFLAGS", "GOOS", "GOARCH", "GOARM", "GO386", "GOAMD64"):
            env.pop(name, None)
        with (root / "build.log").open("wb") as log:
            subprocess.run(["go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath",
                            "-o", client, "./cmd/fogcast"],
                           cwd=source / "sources/FogCast", env=env, stdout=log,
                           stderr=subprocess.STDOUT, check=True, timeout=900)
    if not client.is_file() or not os.access(client, os.X_OK):
        raise ValueError("FogCast client build did not produce an executable")
    return client


def accept(binding):
    if not re.fullmatch("[a-f0-9]{64}", binding):
        raise ValueError("invalid request digest")
    req = json.loads(fetch("requests/" + binding))["request"]
    if sha(canonical(req)) != binding:
        raise ValueError("request digest mismatch")
    head, board, core = req["main"], req["board"], req["core"]
    if not re.fullmatch("[a-f0-9]{40}", head) or board not in ("de10-nano", "de25-nano"):
        raise ValueError("invalid main SHA or board")
    if board == "de10-nano" and core == "fes.pc386" and (
            req["hil"].get("check") != "scripts/powerboat/nightly-pc386-smoke.py"):
        raise ValueError("DE10 pc386 needs its registered FreeDOS boot check")
    # The launcher has just fetched origin/main.
    subprocess.run(["git", "-C", REPO, "merge-base", "--is-ancestor", head, "origin/main"], check=True)
    check_distribution(req)
    # A reused byte-identical package records the main that first sealed it, and
    # the kit result names that revision.
    kit_head = req.get("package_revision", head)
    if not re.fullmatch("[a-f0-9]{40}", kit_head):
        raise ValueError("invalid package revision")
    subprocess.run(["git", "-C", REPO, "merge-base", "--is-ancestor", kit_head, head], check=True)
    policy_head = req.get("policy_main", head)
    if not re.fullmatch("[a-f0-9]{40}", policy_head):
        raise ValueError("invalid policy revision")
    subprocess.run(["git", "-C", REPO, "merge-base", "--is-ancestor", policy_head, "origin/main"], check=True)
    folder = BASE / "runs" / binding
    folder.mkdir(parents=True, exist_ok=True)
    with (folder / "lock").open("a") as lock, \
            tempfile.TemporaryDirectory(dir=folder, prefix="core-") as core_files:
        fcntl.flock(lock, fcntl.LOCK_EX)
        report = folder / "pass.json"
        if report.exists():
            return report.read_bytes()
        if len(list(folder.glob("*/failed"))) >= 2:
            raise ValueError("two failed kit attempts require operator investigation")
        slot = sha(canonical([board, core, req["build"]]))
        # The HILQ runner accepts only a build folder named for the head it runs.
        build = folder / ("main-" + kit_head[:8])
        if not build.exists():
            with tempfile.TemporaryDirectory(dir=folder) as staging:
                copy = Path(staging) / "candidate"
                subprocess.run(["rsync", "-a", "--no-links", FARM + ":" + STORE + "/candidates/" + slot + "/", copy], check=True)
                copy.rename(build)
        provenance = {}
        prepared = json.loads((build / "prepared.json").read_bytes())
        # A native family's package is built in its assembled tree (ADR 0013);
        # the kit still runs host and kit software at the nightly main.
        native = req.get("native")
        if native is not None and (set(native) != {"repo", "commit", "fes_ref", "assembled"} or
                                   "package_revision" in req or
                                   not all(re.fullmatch("[a-f0-9]{40}", native[k])
                                           for k in ("commit", "fes_ref", "assembled"))):
            raise ValueError("invalid native build location")
        if native is not None:
            candidate_arguments(build / "prepared.json", provenance, native=native)
        else:
            candidate_arguments(build / "prepared.json", provenance)
        built = native["assembled"] if native else head
        if (prepared["sources"]["misteross"] != built or
                any(req[k] != provenance[k] for k in ("package_id", "prepared_sha256", "archive_sha256")) or
                req["core"] != prepared["core_id"] or
                sha((build / "simulations.json").read_bytes()) != req["simulations_sha256"]):
            raise ValueError("kit inputs differ from the nightly request")
        archive = build / (req["package_id"] + ".fcore")
        with tarfile.open(build / "core.fcore", "r:") as tar:
            manifest = tomllib.loads(tar.extractfile("manifest.toml").read(65536).decode())
        if (manifest["target"]["platform"], manifest["core"]["id"]) != (board.replace("-", "_"), core):
            raise ValueError("sealed core targets a different cell")
        simulation = json.loads((build / "simulations.json").read_bytes())
        if simulation.get("main") != head:
            raise ValueError("missing main nightly simulation receipt")
        check_nightly_runs(simulation, head)
        if simulation.get("distribution") != req.get("distribution"):
            raise ValueError("kit request and simulation receipt name different distribution commits")
        if not archive.exists():
            os.link(build / "core.fcore", archive)
        if not archive.samefile(build / "core.fcore"):
            raise ValueError("staged archive differs from prepared input")
        if board == "de10-nano" and core == "fes.menu":
            image, installed = baseline_menu_package()
            if installed != req["package_id"]:
                raise NeedsImage(f"needs image: the DE10 kits' baseline image {image[:8]} boots MENU "
                                 f"{installed[:12]}, not {req['package_id'][:12]}; DE10 MENU qualifies only "
                                 "on a kit image that holds it")
        run = Path(tempfile.mkdtemp(dir=folder))
        line = f"DONE {archive} {req['archive_sha256']}\n"
        (build / "build.result").write_text(line)
        if board == "de25-nano":
            (build / "core-build.result").write_text(line)
        tree = stage_native_tree(native, Path(core_files) / "tree") if native and core in CORE_FILE_CHECKS else None
        checker = stage_hil_check(kit_head, policy_head, req["hil"], run / "checker", bool(native))
        client = None
        if board == "de10-nano" and core == "fes.pc386":
            subprocess.run([sys.executable, checker, "--preflight"], check=True, timeout=120)
        if board == "de10-nano":
            client = stage_fogcast_client(policy_head, run / "client")
            inspected = json.loads(subprocess.check_output(
                [client, "--json", "core-inspect", archive], timeout=30))
            if inspected.get("package_id") != req["package_id"]:
                raise ValueError("FogCast client inspected a different package")
            (run / "client/inspection.json").write_bytes(canonical(inspected))
        _, de25_serials = _de25_kit_maps()
        wait_seconds, poll_seconds = kit_wait_settings()
        kits = concrete_kits(board, req["hil"]["kits"])
        if not kits:
            raise ValueError("no kit for this cell")
        deadline = time.monotonic() + wait_seconds
        base_env = dict(os.environ, HIL_KIND="core", LW_REPO="fes-system/fes", LW_PR="main", LW_HEAD=kit_head,
                        FES_NIGHTLY_CORE=core, FES_NIGHTLY_PACKAGE_REVISION=native["assembled"] if native else kit_head)
        if tree:
            base_env["FES_NIGHTLY_CORE_TREE"] = str(tree)
        if checker:
            base_env.update(C_SERIES="6:8", FES_NIGHTLY_CHECKER=str(checker))

        def finish(kit, evidence, returncode):
            """The PASS report for a run that started; None when it never started."""
            verdict = (evidence / "verdict").read_text().strip()
            if verdict == "NOTSTARTED":
                kit_log(f"kit {kit} did not start the run, see {evidence}")
                return None
            if verdict == "NEEDSSOFTWARE":
                reason = (evidence / "out/needs-software.txt").read_text().strip()
                raise NeedsImage(f"{reason} (kit {kit} left unchanged, see {evidence})")
            if returncode or verdict != "PASS":
                (run / "failed").touch()
                raise ValueError(f"kit {kit} failed, see {evidence}")
            filename = "menu-result.json" if board == "de25-nano" and core == "fes.menu" else "result.json"
            smoke = json.loads((evidence / "out" / filename).read_bytes())
            if (smoke["verdict"], smoke["kit"], smoke["head"], smoke["package_id"]) != (
                    "PASS", kit, kit_head, req["package_id"]):
                raise ValueError(f"kit result identity mismatch in {evidence}")
            if checker:
                smoke["hil_check"] = json.loads((evidence / "out/hil-check.json").read_bytes())
                if board == "de10-nano" and core == "fes.pc386" and (
                        smoke["hil_check"].get("verdict") != "PASS"
                        or smoke["hil_check"].get("package_id") != req["package_id"]):
                    raise ValueError("DE10 pc386 FreeDOS check did not pass for this package")
                smoke["hil_check_sha256"] = req["hil"]["sha256"]
            if board == "de25-nano":
                smoke["software_revision"] = policy_head
            if client:
                smoke["fogcast_client"] = dict(revision=policy_head, sha256=sha(client.read_bytes()))
            observed = evidence / "out/release-software.txt"
            raw = canonical(dict(software=observed.read_text() if observed.exists() else None, request_sha256=binding,
                                 request=req, smoke=smoke, kit=de25_serials.get(kit, kit),
                                 restored=True, evidence_dir=str(evidence)))
            tmp = run / "pass.json"
            tmp.write_bytes(raw)
            tmp.replace(report)
            return raw

        def run_de10(kit, evidence):
            # Keep HILQ's baseline, locks, host isolation and restore. Substitute
            # only the run-local smoke entry point to observe release identities.
            evidence.mkdir()
            overlay = evidence / "hilq"
            overlay.mkdir()
            for name in ("current.json", "kits", "host-golden"):
                (overlay / name).symlink_to(QUEUE / name)
            # hil-core.sh is installed apart from this repo and gains helpers
            # over time, so link them all instead of naming the ones it has now.
            for helper in sorted((*QUEUE.glob("hil_*.py"), *QUEUE.glob("hil_*.sh"))):
                (overlay / helper.name).symlink_to(helper)
            (overlay / "hilcore.py").symlink_to(Path(__file__).with_name("nightly-de10-smoke.py").resolve())
            env = dict(base_env, HILQ_HOME=str(overlay))
            if client:
                env["HILQ_FOGCAST_BIN"] = str(client)
            with (evidence / "worker.log").open("wb") as log:
                result = subprocess.run([QUEUE / "hil-core.sh", kit, "main", kit_head, build, evidence], env=env,
                                        stdout=log, stderr=subprocess.STDOUT)
            return finish(kit, evidence, result.returncode)

        def run_de25(evidence, remaining):
            # de25_pool owns the queue, the claim and the release. HILQ keeps the
            # package smoke and verified restore, with host and kit software from
            # the policy revision, as a user would run the package; the watcher
            # selects the exact frozen core runner so its adapter hook executes
            # before restore and release.
            evidence.mkdir()
            video_mode = cell_video_mode(req)
            env = dict(base_env, C_HEAD=kit_head, C_PKG=str(archive), C_OUT=str(evidence / "out"),
                       C_VID="/dev/v4l/by-id/fes-ms2109-hil", DE25_VIDEO_MODE=video_mode,
                       DE25_RUN_DIR=str(evidence), FES_NIGHTLY_SOFTWARE_HEAD=policy_head,
                       FES_NIGHTLY_HIL_DE25_CORE=str(Path(__file__).with_name("hil-de25-core.sh").resolve()))
            command = [*de25_pool_command(req, video_mode, remaining),
                       "bash", str(Path(__file__).with_name("hil-de25-watch.sh").resolve()),
                       "POOL", "main", kit_head, str(build), str(evidence)]
            kit_log(f"queueing for a DE25 kit: video={video_mode} timeout={remaining:.0f}s, log {evidence / 'worker.log'}")
            with (evidence / "worker.log").open("wb") as log:
                result = subprocess.run(command, env=env, stdout=log, stderr=subprocess.STDOUT)
            if not (evidence / "verdict").exists():
                # 3 and 124 are the pool's "none free" and "timed out in the queue".
                if result.returncode in (3, 124) and not (evidence / "claimed-kit").exists():
                    raise ValueError("designated kits unavailable")
                raise ValueError(f"DE25 pool job ended with {result.returncode} and no verdict, see {evidence}")
            return finish((evidence / "claimed-kit").read_text().strip(), evidence, result.returncode)

        not_started = 0
        why = ""
        attempts = {}
        kit_log(f"wait start: kits={', '.join(kits)} timeout={wait_seconds}s")
        while True:
            if board == "de25-nano":
                raw = run_de25(run / f"DE25-{not_started + 1}", max(0, deadline - time.monotonic()))
                if raw is not None:
                    return raw
                not_started += 1
            else:
                for kit in kits:
                    heading, free = kit_is_free(kit)
                    if not free:
                        kit_log(f"kit {kit} is busy: {heading!r}")
                        continue
                    kit_log(f"kit {kit} is FREE; starting HIL driver")
                    attempts[kit] = attempts.get(kit, 0) + 1
                    evidence = run / (kit if attempts[kit] == 1 else f"{kit}-attempt-{attempts[kit]}")
                    raw = run_de10(kit, evidence)
                    if raw is not None:
                        return raw
                    reason = not_started_reason(evidence)
                    kit_log(f"kit {kit}: {reason}")
                    if not KIT_TAKEN.match(reason):
                        not_started += 1
                        why = ": " + reason
                    if not_started >= MAX_NOT_STARTED or (wait_seconds and time.monotonic() >= deadline):
                        break
            if not_started >= MAX_NOT_STARTED:
                raise ValueError(f"{not_started} kit runs did not start{why}, see {run}")
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                kit_log(f"wait timed out after {wait_seconds}s; no designated kit completed a run")
                raise ValueError("designated kits unavailable")
            time.sleep(min(poll_seconds, remaining))


if __name__ == "__main__":
    os.umask(0o077)
    if sys.argv[1:] == ["--check"]:
        # Exercise both SSH directions and farm dependencies without claiming a kit.
        subprocess.run(["ssh", "-oBatchMode=yes", FARM, "test", "-d", STORE], check=True)
        for name in ("hil-core.sh", "hil-de25-watch.sh", "kits/kssh"):
            if not os.access(QUEUE / name, os.X_OK):
                sys.exit("HILQ executable missing: " + name)
        subprocess.run(["gh", "api", "--silent", "repos/fes-system/fes/actions/workflows/nightly.yml"], check=True)
        print("Powerboat can read the runner store, access nightly CI and invoke both HILQ drivers")
    else:
        try:
            sys.stdout.buffer.write(accept(sys.argv[1]))
        except NeedsImage as error:
            print(error)
            sys.exit(NEEDS_IMAGE_EXIT)
