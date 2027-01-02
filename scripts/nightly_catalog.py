#!/usr/bin/env python3
"""Publish the farm's qualified core packages as the official nightly catalog.

ADR 0009: each board/core cell reaches nightly with every passing farm build.
`stage` reads the qualification store's current object per cell, re-verifies
it, signs a nightly index with the farm's nightly key and checks the result
against the pinned root key through the channel key certificate (ADR 0010).
`upload` puts a staged feed live as a new generation on the catalog origin.
`kit-software` and `os-image` keep a copy of each kit-tested kit software
bundle and OS image (with its `fes.os-image` descriptor, ADR 0012) in the
history, and `stage` publishes the newest of them. `stage` first adds what
the live channel lists to the history. `stage` and `upload` both refuse a
feed without a row that the live channel lists.
"""
import argparse
import datetime
import hashlib
import json
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import tomllib
import urllib.parse
import urllib.request

import bundled_firmware
import nightly_qualification as nq
from core_dev_accept import candidate_arguments
import cores
import recipes


ROOT = Path(__file__).resolve().parents[1]
FOGCAST = ROOT / "sources/FogCast"
# The official catalog spec comes from the distribution checkout (ADR 0015).
SPEC = cores.DISTRIBUTION / "config/catalog-v2/official.toml"
SOURCE_ID = "org.fes.official"
CHANNEL = "nightly"
CHANNEL_KEY_FILES = ("channel-key.json", "channel-key.json.sig")
CORE_OPTIONS = "core-options.json"
BLOB = r"blobs/sha256/[0-9a-f]{2}/[0-9a-f]{64}[a-z0-9.]*"
PLATFORMS = {"de10-nano": "de10_nano", "de25-nano": "de25_nano"}
ORIGIN_ROOT = "/srv/fes-catalog"
LIVE = "https://catalog.fes-system.org/v2/nightly"
# The kept bundles and images outlive every work folder.
HISTORY = Path.home() / ".local/share/fes-catalog/nightly"
KIT_SOFTWARE_HISTORY = "kit-software"
OS_IMAGE_HISTORY = "os-images"
KIT_SOFTWARE_ENTRIES = "entries.json"
KIT_SOFTWARE_PLATFORMS = ("de10-nano", "de25-nano")
# Kits move forward on their own only from an entry the index still lists,
# so a run of recent releases of each platform stays published.
KIT_SOFTWARE_KEEP = 10
OS_IMAGE_ENTRIES = "entries.json"
# A kit follows its channel on its own only from an image the index still
# lists, so the last few images of each platform stay published.
OS_IMAGE_KEEP = 3
OS_IMAGE_PLATFORMS = ("de10-nano.linux", "de25-nano.linux", "de25-nano.fesos")


def file_sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def copy_checked(source, target, sha256):
    """Copy a file or URL to target read-only, checking its SHA-256 on the way."""
    source = str(source)
    opened = urllib.request.urlopen(source, timeout=60) if "://" in source else open(source, "rb")
    with opened as src, tempfile.NamedTemporaryFile(dir=Path(target).parent, prefix=".copy-", delete=False) as tmp:
        try:
            shutil.copyfileobj(src, tmp)
            tmp.flush()
            if file_sha256(tmp.name) != sha256:
                raise ValueError(f"{source} does not match its SHA-256 {sha256}")
            Path(tmp.name).chmod(0o444)
            Path(tmp.name).replace(target)
        except BaseException:
            Path(tmp.name).unlink(missing_ok=True)
            raise


def utc_now():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def read_entries(history, name):
    path = Path(history) / name
    return nq.read(path) if path.exists() else []


def write_entries(history, name, entries):
    nq.write(Path(history) / name, (json.dumps(entries, indent=2) + "\n").encode())


def keep_kit_software(source, entry, history):
    """Copy one bundle into history, once per bundle ID."""
    if entry["platform"] not in KIT_SOFTWARE_PLATFORMS:
        raise ValueError("unknown kit software platform: " + str(entry["platform"]))
    bundle_id, bundle_sha = nq.hex_digest(entry["id"]), nq.hex_digest(entry["sha256"])
    history = Path(history)
    history.mkdir(parents=True, exist_ok=True)
    entries = read_entries(history, KIT_SOFTWARE_ENTRIES)
    for kept in entries:
        if kept["id"] == bundle_id:
            if kept["sha256"] != bundle_sha:
                raise ValueError(f"kit software {bundle_id} is already kept as another bundle")
            return dict(added=False, id=bundle_id)
    copy_checked(source, history / f"{bundle_id}.tar", bundle_sha)
    write_entries(history, KIT_SOFTWARE_ENTRIES, [*entries, entry])
    return dict(added=True, id=bundle_id, published_at=entry["published_at"])


def add_kit_software(baseline, history):
    """Keep the promoted HIL baseline's kit software bundle (DE10).

    The baseline is promoted only after the bundle passed kit smoke on the
    kits, so it is the kit software the farm has qualified. Promotion builds
    are pruned, so history keeps its own copy of every bundle it publishes.
    """
    current = nq.read(baseline)
    tx = nq.read(Path(current["baseline_transaction"]) / "transaction.json")
    candidate = tx["candidate"]
    if tx.get("state") != "PROMOTED" or candidate["bundle"] != current["kit_sw"]:
        raise ValueError("baseline transaction is not the promotion of the current kit software")
    promoted = datetime.datetime.fromisoformat(current["promoted_at"]).astimezone(datetime.timezone.utc)
    return keep_kit_software(Path(tx["build_dir"]) / "ks/bundle.tar", dict(
        id=candidate["bundle"], sha256=candidate["bundle_sha256"], platform="de10-nano",
        revision=current["host_commit"], base_image=current["image_good"],
        published_at=promoted.strftime("%Y-%m-%dT%H:%M:%SZ")), history)


def add_tested_bundle(bundle, evidence, history, published_at=None):
    """Keep a kit software bundle that passed a kit test outside the baseline (DE25).

    The evidence is the kit test record for this exact bundle: a JSON object
    with result "PASS", the platform, bundle_id and bundle_sha256. The
    publisher checks the ID and platform against the bundle when it stages.
    """
    record = json.loads(Path(evidence).read_bytes())
    if (not isinstance(record, dict) or record.get("result") != "PASS" or
            record.get("bundle_sha256") != file_sha256(bundle)):
        raise ValueError("evidence is not a passing kit test of this bundle")
    return keep_kit_software(bundle, dict(
        id=record["bundle_id"], sha256=record["bundle_sha256"], platform=record["platform"],
        evidence_sha256=file_sha256(evidence), published_at=published_at or utc_now()), history)


def kit_software_rows(history, keep=KIT_SOFTWARE_KEEP):
    """The newest kept kit software bundles of each platform, checked against their record."""
    history = Path(history)
    entries = sorted(read_entries(history, KIT_SOFTWARE_ENTRIES), key=lambda e: (e["published_at"], e["id"]))
    rows = []
    for platform in KIT_SOFTWARE_PLATFORMS:
        for entry in [e for e in entries if e["platform"] == platform and not e.get("dropped")][-keep:]:
            bundle = history / f"{nq.hex_digest(entry['id'])}.tar"
            if file_sha256(bundle) != nq.hex_digest(entry["sha256"]):
                raise ValueError("kit software history copy is corrupt: " + str(bundle))
            rows.append(dict(id=entry["id"], platform=platform, bundle=str(bundle),
                             published_at=entry["published_at"],
                             **{k: entry[k] for k in ("release_notes", "added_profiles") if entry.get(k)}))
    return rows


def add_os_image(descriptor, payload, evidence, history, published_at=None):
    """Keep a kit-tested OS image and its descriptor for the nightly channel.

    The evidence is the kit test record for this exact payload: a JSON
    object with result "PASS", the platform and the payload's image_sha256.
    History keeps its digest beside the image. The
    descriptor is the one `fes-catalog-publish os-image` wrote (payload URL
    still empty); the publisher checks it again when it stages the feed.
    """
    raw = Path(descriptor).read_bytes()
    d = json.loads(raw)
    if d.get("format") != "fes.os-image" or d.get("platform") not in OS_IMAGE_PLATFORMS:
        raise ValueError("not an fes.os-image descriptor for a known platform: " + str(descriptor))
    image_sha = nq.hex_digest(d["payload"]["sha256"])
    if Path(payload).stat().st_size != d["payload"]["size"]:
        raise ValueError("payload size does not match the descriptor")
    record = json.loads(Path(evidence).read_bytes())
    if (not isinstance(record, dict) or record.get("result") != "PASS" or
            record.get("image_sha256") != image_sha or record.get("platform") != d["platform"]):
        raise ValueError("evidence is not a passing kit test of this image on " + d["platform"])
    evidence_sha = file_sha256(evidence)
    history = Path(history)
    history.mkdir(parents=True, exist_ok=True)
    entries = read_entries(history, OS_IMAGE_ENTRIES)
    if any(e["image_sha256"] == image_sha and e["platform"] == d["platform"] for e in entries):
        return dict(added=False, platform=d["platform"], image_sha256=image_sha)
    # The catalog ID is platform-version, so a version names one image.
    if any(e["platform"] == d["platform"] and e["version"] == d["version"] for e in entries):
        raise ValueError(f"{d['platform']} {d['version']} is already kept as another image")
    ext = ".itb" if d["payload"]["kind"] == "dualboot-fit" else ".img"
    copy_checked(payload, history / f"{image_sha}{ext}", image_sha)
    descriptor_sha = hashlib.sha256(raw).hexdigest()
    copy_checked(descriptor, history / f"{descriptor_sha}.json", descriptor_sha)
    entries.append(dict(platform=d["platform"], version=d["version"], fes_revision=d["fes_revision"],
                        image_sha256=image_sha, payload=f"{image_sha}{ext}", descriptor=f"{descriptor_sha}.json",
                        descriptor_sha256=descriptor_sha, evidence_sha256=evidence_sha, published_at=published_at or utc_now()))
    write_entries(history, OS_IMAGE_ENTRIES, entries)
    return dict(added=True, platform=d["platform"], version=d["version"], image_sha256=image_sha)


def os_image_rows(history, keep=OS_IMAGE_KEEP):
    """The newest kept images of each platform, checked against their record."""
    history = Path(history)
    entries = sorted(read_entries(history, OS_IMAGE_ENTRIES), key=lambda e: (e["published_at"], e["image_sha256"]))
    rows = []
    for platform in OS_IMAGE_PLATFORMS:
        for entry in [e for e in entries if e["platform"] == platform and not e.get("dropped")][-keep:]:
            payload, descriptor = history / entry["payload"], history / entry["descriptor"]
            if file_sha256(payload) != entry["image_sha256"] or file_sha256(descriptor) != entry["descriptor_sha256"]:
                raise ValueError("OS image history copy is corrupt: " + str(payload))
            rows.append(dict(id=f"{platform}-{entry['version']}", published_at=entry["published_at"],
                             descriptor=str(descriptor), payload=str(payload),
                             **({"release_notes": entry["release_notes"]} if entry.get("release_notes") else {})))
    return rows


def read_live(live, root_pubkey, publisher_bin=None):
    """The live channel's index, verified against the pinned key."""
    with tempfile.TemporaryDirectory(prefix="nightly-live-") as tmp:
        for name in ("index.json", "index.json.sig", *CHANNEL_KEY_FILES):
            with urllib.request.urlopen(f"{live}/{name}", timeout=60) as src:
                (Path(tmp) / name).write_bytes(src.read())
        return publisher(["verify", "--dir", tmp, "--pubkey", root_pubkey, "--delegated", "--channel", CHANNEL],
                         publisher_bin)["index"]


def keep_live(index, live, history):
    """Add the kit software and OS images the live channel lists to history.

    Some were published by hand, so the history may never have seen them.
    """
    base = live.rstrip("/") + "/"
    for row in index.get("kit_software") or []:
        keep_kit_software(urllib.parse.urljoin(base, row["url"]), {
            k: row[k] for k in ("id", "sha256", "platform", "version", "published_at", "release_notes",
                                "added_profiles") if k in row}, Path(history) / KIT_SOFTWARE_HISTORY)
    images = Path(history) / OS_IMAGE_HISTORY
    images.mkdir(parents=True, exist_ok=True)
    for row in index.get("os_images") or []:
        entries = read_entries(images, OS_IMAGE_ENTRIES)
        kept = [e for e in entries if e["platform"] == row["platform"] and e["version"] == row["version"]]
        descriptor = f"{nq.hex_digest(row['sha256'])}.json"
        if kept and kept[0]["descriptor"] == descriptor:
            continue
        copy_checked(urllib.parse.urljoin(base, row["url"]), images / descriptor, row["sha256"])
        d = nq.read(images / descriptor)
        image_sha = nq.hex_digest(d["payload"]["sha256"])
        if kept:
            # Kept before it was published; its own descriptor has no payload URL.
            (images / descriptor).unlink()
            if kept[0]["image_sha256"] != image_sha:
                raise ValueError(f"live {row['id']} is not the image kept under that version")
            continue
        payload = image_sha + (".itb" if d["payload"]["kind"] == "dualboot-fit" else ".img")
        copy_checked(urllib.parse.urljoin(base, d["payload"]["url"]), images / payload, image_sha)
        entries.append(dict(platform=row["platform"], version=row["version"], fes_revision=d["fes_revision"],
                            image_sha256=image_sha, payload=payload, descriptor=descriptor,
                            descriptor_sha256=row["sha256"], published_at=row["published_at"],
                            **({"release_notes": row["release_notes"]} if row.get("release_notes") else {})))
        write_entries(images, OS_IMAGE_ENTRIES, entries)


def index_rows(index):
    """Every row of an index by name: section/platform/id, or section/id where a row has no platform."""
    rows = {}
    for section, values in index.items():
        if not isinstance(values, list):
            continue
        for row in values:
            platform = row.get("platform") or row.get("compatibility", {}).get("platform")
            identity = row.get("id") or row["core_id"]
            rows["/".join(filter(None, (section, platform, identity)))] = row
    return rows


def check_drops(live, drop):
    unknown = sorted(set(drop) - set(index_rows(live)))
    if unknown:
        raise ValueError("--drop names rows the live nightly does not list: " + ", ".join(unknown))


def drop_kept(history, drop):
    """Mark dropped rows in history, so a later feed does not bring them back."""
    for section, directory, name, identity in (
            ("kit_software", KIT_SOFTWARE_HISTORY, KIT_SOFTWARE_ENTRIES, lambda e: e["id"]),
            ("os_images", OS_IMAGE_HISTORY, OS_IMAGE_ENTRIES, lambda e: f"{e['platform']}-{e['version']}")):
        entries = read_entries(Path(history) / directory, name)
        marked = [dict(e, dropped=True) if f"{section}/{e['platform']}/{identity(e)}" in drop else e for e in entries]
        if marked != entries:
            write_entries(Path(history) / directory, name, marked)


def check_live_rows(live, staged, drop=()):
    """Refuse a feed that lacks a live row, unless it aged out of a full history or drop names it."""
    old, new = index_rows(live), index_rows(staged)
    keep = {"kit_software": KIT_SOFTWARE_KEEP, "os_images": OS_IMAGE_KEEP}
    lost = []
    for name in sorted(set(old) - set(new) - set(drop)):
        section, group = name.split("/")[0], name.rsplit("/", 1)[0] + "/"
        newer = [n for n, row in new.items() if n.startswith(group) and section in keep
                 and row["published_at"] >= old[name]["published_at"]]
        if section not in keep or len(newer) < keep[section]:
            lost.append(name)
    if lost:
        raise ValueError("the live nightly lists rows this feed lacks (--drop ROW removes one on purpose): "
                         + ", ".join(lost))


def software_commit(row):
    """The full fes commit a kit software row was built from; its version names it."""
    found = re.search(r"(?<![0-9a-f])[0-9a-f]{8,40}(?![0-9a-f])", row["version"])
    if not found:
        raise ValueError(f"kit software version names no fes commit: {row['version']}")
    done = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "--verify", "--quiet", found[0] + "^{commit}"],
                          stdout=subprocess.PIPE, text=True)
    if done.returncode:
        raise ValueError(f"fes commit {found[0]} of kit software {row['version']} is not in this checkout; fetch it")
    return done.stdout.strip()


def check_software_order(live, staged):
    """Refuse new kit software that lacks code of a row it would replace.

    A kit moves by itself to the row with the latest published_at. If that row
    is built from older code, the kit goes backwards and may be unable to read
    core packages it has already installed.
    """
    old = live.get("kit_software") or []
    known = {row["id"] for row in old}
    # Kits compare these as times, so an offset or a fraction of a second counts.
    published = lambda row: datetime.datetime.fromisoformat(row["published_at"])
    for row in staged.get("kit_software") or []:
        if row["id"] in known:
            continue
        for before in old:
            if before["platform"] != row["platform"] or published(before) > published(row):
                continue
            done = subprocess.run(["git", "-C", str(ROOT), "merge-base", "--is-ancestor",
                                   software_commit(before), software_commit(row)])
            if done.returncode not in (0, 1):
                raise ValueError("git could not compare the commits of two kit software rows")
            if done.returncode:
                raise ValueError(f"kit software {row['version']} lacks code of the live {before['version']}; "
                                 "kits would go back to older software. Build it from a commit that contains it")


def qualified_cells(store):
    """Map (platform, core_id) to the verified archive of each cell's current object.

    The store keeps the cell of a core whose recipe was deleted. It is no longer
    built or tested, so it is left out here. While the live channel still lists
    the core, `check_live_rows` asks for `--drop`.
    """
    state = nq.read(store / "state.json")
    supported = {board: recipes.load_recipes(board=board) for board in PLATFORMS}
    cells = {}
    for name, cell in sorted(state["cells"].items()):
        if "object" not in cell:
            continue
        board, core = name.split("/", 1)
        if board not in PLATFORMS:
            raise ValueError("unknown board in qualification store: " + board)
        if core not in supported[board] and "native" not in cell:
            continue
        identity = nq.hex_digest(cell["object"])
        root = store / "objects" / identity
        if not root.is_dir() or nq.tree_identity(root) != identity:
            raise ValueError("missing or corrupt qualified object " + identity)
        qualification = nq.read(root / "qualification.json")
        request = qualification["request"]
        nq.verify_evidence(store, qualification["receipt"])
        if qualification["receipt"].get("verdict") != "PASS":
            raise ValueError("qualified object without a PASS verdict: " + identity)
        # Older DE10 pc386 objects were marked N/A without a kit run. They
        # cannot become a new publication under the current tier-1 gate.
        if board == "de10-nano" and core == "fes.pc386" and (
                not nq.kit_matches(qualification["receipt"].get("kit"), [nq.DE10])
                or qualification["receipt"].get("restored") is not True
                or request.get("hil", {}).get("check") != nq.DE10_PC386_CHECK_PATH
                or not isinstance(request.get("hil", {}).get("sha256"), str)
                or len(request["hil"]["sha256"]) != 64
                or any(c not in "0123456789abcdef" for c in request["hil"]["sha256"])
                or qualification["receipt"].get("hil_check_sha256") != request.get("hil", {}).get("sha256")):
            raise ValueError("DE10 pc386 object needs FreeDOS kit acceptance and verified restore: " + identity)
        provenance = {}
        candidate_arguments(root / "prepared.json", provenance, native=request.get("native"))
        if (request["board"], request["core"], request["package_id"], request["prepared_sha256"]) != (
                board, core, provenance["package_id"], provenance["prepared_sha256"]):
            raise ValueError("qualification and package identities differ for " + name)
        prepared = nq.read(root / "prepared.json")
        cells[(PLATFORMS[board], core)] = dict(
            object=identity, main=request["main"], package_id=request["package_id"], recipe=cell.get("recipe"),
            archive=str(root / prepared["archive"]["path"]), archive_sha256=prepared["archive"]["sha256"])
    return cells


def port_rows(cells, registry=cores.REGISTRY, cache_root=None):
    """Catalog rows for the qualified MiSTer port cells, from each fork's fes/port.toml at its pin.

    A port's cell is qualified for the pin it was built at; a pin moved since
    then has not been qualified yet, so its row waits for the next build.
    """
    import core_ownership
    if cache_root is None:
        cache_root = recipes.TOOLCHAIN_CACHE_ROOT
    registered = recipes.load_recipes(board=cores.BOARD, cores_path=registry)
    rows = []
    for port in cores.load(registry):
        cell = cells.get((cores.PLATFORM, port.core_id))
        if cell is None or cell.get("recipe") != core_ownership.recipe_digest(registered[port.core_id]):
            continue
        rows.append(cores.fetch_catalog_row(port, cache_root))
    return rows


def check_live_options(live, staged, index):
    """Refuse a feed that lacks the live core settings of a package it still lists.

    live and staged are the parsed core-options.json files, or None where there is none.
    """
    listed = {row.get("artifact", {}).get("package_id") for row in index.get("cores") or []}
    kept = {row["package_id"] for row in (staged or {}).get("packages", [])}
    lost = sorted(row["core_id"] for row in (live or {}).get("packages", [])
                  if row["package_id"] in listed - kept)
    if lost:
        raise ValueError(f"{CORE_OPTIONS} lacks settings the live nightly has for: " + ", ".join(lost))


def native_options(root):
    """Discover declarations owned by in-tree families, even with an external distribution spec."""
    owners = tomllib.loads((root / "config/core-ownership.toml").read_text())["cores"]
    paths = {}
    for core_id, directories in owners.items():
        for directory in directories:
            if Path(directory).parent != Path("cores"):
                continue
            path = root / "sources/misteross" / directory / "fes/options.json"
            if path.is_file():
                if core_id in paths:
                    raise ValueError(f"multiple core option declarations for {core_id}")
                paths[core_id] = path
    return paths


def family_options(scratch, natives=None):
    """Declarations of the native families (by default the pinned ones), copied from each repository into scratch.

    Cores share the file in their family's or member's cores/fes-<name>, as in-tree cores do.
    """
    import native_core
    paths = {}
    for native in cores.natives() if natives is None else natives:
        work = Path(scratch) / native.family
        family = cores.check_native(native, work)
        for core in family["cores"]:
            directory = cores.core_family.core_name(core, family["names"])
            name = f"cores/fes-{directory}/fes/options.json"
            if name in family["files"]:
                path = Path(scratch) / f"{native.family}-{directory}-options.json"
                path.write_bytes(native_core.blob(work, native.commit, name))
                paths[core] = path
    return paths


def family_firmware(scratch, registry=cores.REGISTRY):
    """The open ROMs the pinned native families declare: (native, entry) pairs, read at each pin."""
    import native_core
    found = []
    for native in cores.natives(registry):
        work = Path(scratch) / native.family
        family = cores.check_native(native, work)
        name = f"cores/fes-{native.family}/{bundled_firmware.FAMILY_FIRMWARE}"
        if name in family["files"]:
            text = native_core.blob(work, native.commit, name).decode()
            found += [(native, entry) for entry in
                      bundled_firmware.read_family_firmware(text, f"{native.repo} {name}", family["cores"])]
    return found


def official_spec(spec_path):
    spec = tomllib.loads(Path(spec_path).read_text())
    if spec.get("publisher_id") != SOURCE_ID:
        raise ValueError("spec is not the official catalog")
    firmware = spec.get("firmware", [])
    if not isinstance(firmware, list):
        raise ValueError("firmware must be an array of tables")
    for number, item in enumerate(firmware):
        directory = item.get("dir") if isinstance(item, dict) else None
        if not isinstance(directory, str) or not directory.strip():
            raise ValueError(f"firmware[{number}].dir must name a staged directory")
        item["dir"] = str(Path(spec_path).resolve().parent / directory)
    return spec


def build_firmware(spec_path, spec, scratch):
    """Build only generated-firmware/<id> entries, in private publisher scratch.

    A pinned family's ROM is built in the tree assembled from its repository.
    """
    import native_core
    catalog = Path(spec_path).resolve().parent
    generated = catalog / "generated-firmware"
    wanted = [item for item in spec.get("firmware", []) if Path(item["dir"]).is_relative_to(generated)]
    if not wanted:
        return []
    scratch = Path(scratch).resolve()
    pins = scratch / "firmware-pins"
    pins.mkdir()
    recipes = {}
    for native, entry in [*((None, entry) for entry in bundled_firmware.catalog_firmware(ROOT)),
                          *family_firmware(pins)]:
        if entry["id"] in recipes:
            raise ValueError(f"two declarations of generated firmware {entry['id']}")
        recipes[entry["id"]] = (native, entry)
    selected = {}
    for item in wanted:
        directory = Path(item["dir"])
        name = directory.name
        if directory.parent != generated or name not in recipes:
            raise ValueError(f"unknown generated firmware directory: {directory}")
        if name in selected:
            raise ValueError(f"duplicate generated firmware: {name}")
        selected[name] = item

    pin = tomllib.loads((catalog.parent / "fes.toml").read_text()).get("commit")
    head = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "HEAD"], check=True,
                          capture_output=True, text=True).stdout.strip()
    if pin != head:
        raise ValueError(f"generated firmware requires the pinned FES checkout {pin}, got {head}")
    # One stage per source: this checkout, then each family's assembled tree.
    sources = {}
    for name in selected:
        native, entry = recipes[name]
        sources.setdefault(native, []).append(entry)
    manifests = []
    for native, entries in sources.items():
        root, commit = ROOT, head
        output = scratch / "generated-firmware" / (native.family if native else "fes")
        if native:
            root = scratch / "assembled" / native.family
            commit = native_core.assemble(ROOT, native.repo, native.commit, root)["assembled_commit"]
        manifests += bundled_firmware.stage_catalog(output, root=root, commit=commit, firmware=entries)
        for entry in entries:
            selected[entry["id"]]["dir"] = str(output / entry["id"])
    return manifests


def official_rows(spec_path, spec, pinned_options=None):
    """The official spec's core rows, with the files they name made absolute."""
    # The publisher reads the spec from a temporary directory, so a file the
    # official spec names relative to its own directory is made absolute here.
    spec_dir = Path(spec_path).resolve().parent
    options = {**native_options(ROOT), **(pinned_options or {})}
    official = spec.get("cores", [])
    for row in official:
        for field in ("icon", "options_file"):
            if row.get(field):
                row[field] = str(spec_dir / row[field])
        if "options_file" not in row and row["core_id"] in options:
            row["options_file"] = str(options[row["core_id"]])
    return official


def nightly_spec(spec_path, cells, extra_rows=(), pinned_options=None):
    """The official spec's rows, and port rows, that have a qualified cell, pointed at its archive."""
    spec = official_spec(spec_path)
    official = official_rows(spec_path, spec, pinned_options)
    rows, used = [], set()
    listed = {row["core_id"] for row in official}
    clash = sorted(listed & {row["core_id"] for row in extra_rows})
    if clash:
        raise ValueError("ports take their catalog row from their fork, not official.toml: " + ", ".join(clash))
    for row in [*official, *extra_rows]:
        platform = row.get("compatibility", {}).get("platform", "de10_nano")
        cell = cells.get((platform, row["core_id"]))
        if cell is None:
            continue
        used.add((platform, row["core_id"]))
        rows.append(dict(row, archive=cell["archive"]))
    if not rows:
        raise ValueError("no qualified cell has an official catalog row")
    unlisted = sorted(f"{p}/{c}" for p, c in set(cells) - used if c != "fes.menu")
    nightly = dict(publisher_id=SOURCE_ID, channel=CHANNEL, cores=rows)
    # ADR 0014 lists each object once, independent of the platform rows.
    if spec.get("firmware"):
        nightly["firmware"] = spec["firmware"]
    return nightly, unlisted


def publisher(args, publisher_bin):
    command = [publisher_bin] if publisher_bin else ["go", "run", "./cmd/fes-catalog-publish"]
    result = subprocess.run(command + args, cwd=FOGCAST, check=True, stdout=subprocess.PIPE, text=True)
    return json.loads(result.stdout)


def sign_feed(spec, tmp, key, channel_key_dir, root_pubkey, output, publisher_bin=None):
    """Publish spec to output and check it as a kit would. Returns the feed directory and the verified index."""
    spec_file = Path(tmp) / "spec.json"
    spec_file.write_text(json.dumps(spec, indent=2) + "\n")
    # The publisher makes output a link to a fresh generation directory.
    publisher(["publish", "--spec", str(spec_file), "--key", str(key), "--output", str(output)], publisher_bin)
    feed = Path(output).resolve()
    for name in CHANNEL_KEY_FILES:
        shutil.copyfile(Path(channel_key_dir) / name, feed / name)
    return feed, publisher(["verify", "--dir", str(feed), "--pubkey", root_pubkey, "--delegated",
                            "--channel", spec["channel"], "--check-blobs"], publisher_bin)


def stage(store, spec_path, key, channel_key_dir, root_pubkey, output, publisher_bin=None, *, live=LIVE,
          history=HISTORY, drop=()):
    output = Path(output).absolute().parent.resolve() / Path(output).name
    if output.exists() or output.is_symlink():
        raise FileExistsError(output)
    for name in CHANNEL_KEY_FILES:
        if not (Path(channel_key_dir) / name).is_file():
            raise FileNotFoundError(Path(channel_key_dir) / name)
    live_index = read_live(live, root_pubkey, publisher_bin)
    check_drops(live_index, drop)
    cells = {(p, c): cell for (p, c), cell in qualified_cells(store).items() if f"cores/{p}/{c}" not in drop}
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent, prefix=".nightly-") as tmp:
        # The spec names files in tmp until the publisher has read them.
        spec, unlisted = nightly_spec(spec_path, cells, port_rows(cells), family_options(tmp))
        build_firmware(spec_path, spec, tmp)
        keep_live(live_index, live, history)
        drop_kept(history, drop)
        spec["kit_software"] = kit_software_rows(Path(history) / KIT_SOFTWARE_HISTORY)
        spec["os_images"] = os_image_rows(Path(history) / OS_IMAGE_HISTORY)
        feed, verified = sign_feed(spec, tmp, key, channel_key_dir, root_pubkey, output, publisher_bin)
    firmware = verified["index"].get("firmware", [])
    try:
        # check_live_rows cannot catch a missed first publication.
        if len(firmware) != len(spec.get("firmware", [])):
            raise ValueError("verified firmware count differs from the nightly spec")
        check_live_rows(live_index, verified["index"], drop)
        check_software_order(live_index, verified["index"])
    except ValueError:
        # Leave no signed feed behind that must not go live.
        output.unlink()
        shutil.rmtree(feed)
        raise
    published = {(c["compatibility"]["platform"], c["core_id"]) for c in verified["index"]["cores"]}
    before, after = index_rows(live_index), index_rows(verified["index"])
    replaced = [dict(row=name, live=before[name]["artifact"].get("package_id"),
                     staged=after[name]["artifact"].get("package_id"))
                for name in sorted(set(before) & set(after)) if name.startswith("cores/")
                and before[name]["artifact"]["sha256"] != after[name]["artifact"]["sha256"]]
    report = dict(output=str(output), feed=str(feed), index_sha256=verified["index_sha256"],
                  channel_key_serial=verified["channel_key"]["serial"],
                  channel_key=verified["channel_key"]["public_key_hex"],
                  blobs_checked=verified["blobs_checked"],
                  cores=[dict(platform=p, core_id=c, main=cells[(p, c)]["main"], object=cells[(p, c)]["object"])
                         for p, c in sorted(published)],
                  kit_software=[dict(id=k["id"], platform=k["platform"], version=k["version"],
                                     published_at=k["published_at"]) for k in verified["index"].get("kit_software", [])],
                  os_images=[dict(id=i["id"], platform=i["platform"], version=i["version"],
                                  published_at=i["published_at"]) for i in verified["index"].get("os_images", [])],
                  replaced=replaced, unlisted=unlisted)
    if firmware:
        report["firmware"] = [dict(id=f["id"], core_id=f["core_id"], version=f["version"], sha256=f["sha256"])
                              for f in firmware]
    return report


def mirror(remote, local):
    """Copy a remote store's state and current qualified objects for `stage`."""
    host, path = remote.split(":", 1)
    local = Path(local)
    (local / "objects").mkdir(parents=True, exist_ok=True)
    (local / "evidence").mkdir(parents=True, exist_ok=True)
    subprocess.run(["rsync", "-a", f"{host}:{path}/state.json", str(local / "state.json")], check=True)
    for cell in nq.read(local / "state.json")["cells"].values():
        if "object" not in cell:
            continue
        identity = nq.hex_digest(cell["object"])
        subprocess.run(["rsync", "-a", "--delete", f"{host}:{path}/objects/{identity}/",
                        str(local / "objects" / identity) + "/"], check=True)
        receipt = nq.read(local / "objects" / identity / "qualification.json")["receipt"]
        evidence = nq.hex_digest(receipt["evidence_sha256"])
        subprocess.run(["rsync", "-a", f"{host}:{path}/evidence/{evidence}", str(local / "evidence" / evidence)],
                       check=True)


def index_blobs(value):
    """Every blob path an index names."""
    if isinstance(value, dict):
        return set().union(*map(index_blobs, value.values()))
    if isinstance(value, list):
        return set().union(*map(index_blobs, value))
    return {value} if isinstance(value, str) and re.fullmatch(BLOB, value) else set()


def upload(feed, host, origin_root=ORIGIN_ROOT, drop=(), *, name=CHANNEL, keep=None):
    """Upload a staged feed as a new generation, then switch v2/<name> to it.

    With keep, the new generation carries only the blobs of the index it
    replaces, and all but the newest keep generations of this feed are deleted.
    """
    feed = Path(feed).resolve()
    index_sha = hashlib.sha256((feed / "index.json").read_bytes()).hexdigest()
    for file in ("index.json.sig", *CHANNEL_KEY_FILES):
        if not (feed / file).is_file():
            raise FileNotFoundError(feed / file)
    options = feed / CORE_OPTIONS
    if options.is_file() and not (feed / (CORE_OPTIONS + ".sig")).is_file():
        raise FileNotFoundError(feed / (CORE_OPTIONS + ".sig"))
    generation = f"{name}-gen-{index_sha[:12]}-{secrets.randbelow(1 << 32)}"
    live = f"{origin_root}/v2/{name}"
    previous = subprocess.run(["ssh", host, "readlink", live], stdout=subprocess.PIPE, text=True).stdout.strip()
    if previous:
        # The channel may have moved since the feed was staged.
        current = subprocess.run(["ssh", host, "cat", f"{live}/index.json"], stdout=subprocess.PIPE, check=True).stdout
        index = nq.read(feed / "index.json")
        replaced = json.loads(current)
        check_live_rows(replaced, index, drop)
        check_software_order(replaced, index)
        # The settings are a file of their own, so no index row shows their loss.
        names = subprocess.run(["ssh", host, "ls", f"{live}/"], stdout=subprocess.PIPE, check=True, text=True).stdout
        if CORE_OPTIONS in names.split():
            current = subprocess.run(["ssh", host, "cat", f"{live}/{CORE_OPTIONS}"], stdout=subprocess.PIPE,
                                     check=True).stdout
            check_live_options(json.loads(current), nq.read(options) if options.is_file() else None, index)
    # --checksum: link-dest must never reuse a previous index or signature
    # that only matches in size and mtime.
    link_dest = [f"--link-dest={origin_root}/generations/{Path(previous).name}"] if previous else []
    subprocess.run(["rsync", "-a", "--checksum", *link_dest, str(feed) + "/",
                    f"{host}:{origin_root}/generations/{generation}/"], check=True)
    # Blobs are append-only: a kit still holding the previous index resolves
    # its archives against the live channel, so the new generation keeps
    # every earlier blob (hard links, never overwriting a new one).
    gen_dir = f"{origin_root}/generations/{generation}"
    carry = ""
    if previous and keep:
        old = f"{origin_root}/generations/{Path(previous).name}"
        for blob in sorted(index_blobs(replaced)):
            carry += (f"test -e {gen_dir}/{blob} || {{ mkdir -p {gen_dir}/{Path(blob).parent}; "
                      f"ln {old}/{blob} {gen_dir}/{blob}; }}; ")
    elif previous:
        old = f"{origin_root}/generations/{Path(previous).name}/blobs"
        carry = (f"mkdir -p {gen_dir}/blobs; test -d {old} && "
                 f"rsync -a --ignore-existing --link-dest={old} {old}/ {gen_dir}/blobs/; ")
    # Every generation is world-readable whatever umask staged it (rsync -a
    # keeps source modes, and macOS rsync has no --chmod).
    carry += f"chmod -R u=rwX,go=rX {gen_dir}; "
    switch = (f"set -e; {carry}cd {origin_root}/v2; ln -sfn ../generations/{generation} .{name}.tmp; "
              f"mv -T .{name}.tmp {name}; readlink {name}")
    if keep:
        # The names carry no date, but a feed directory keeps the time it was staged.
        switch += (f"; cd {origin_root}/generations; ls -1dt {name}-gen-* | grep -vx {generation} "
                   f"| tail -n +{keep} | xargs -r rm -rf --")
    subprocess.run(["ssh", host, switch], check=True)
    return dict(generation=generation, previous=previous or None, index_sha256=index_sha)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    m = commands.add_parser("mirror", help="copy a remote store's current qualified objects")
    m.add_argument("--remote-store", required=True, metavar="HOST:PATH")
    m.add_argument("--store", type=Path, required=True)
    f = commands.add_parser("check-firmware", help="build declared catalog objects without signing or publishing")
    f.add_argument("--spec", type=Path, default=SPEC)
    s = commands.add_parser("stage", help="sign and verify a nightly feed from the qualification store")
    s.add_argument("--store", type=Path, required=True)
    s.add_argument("--spec", type=Path, default=SPEC)
    s.add_argument("--key", type=Path, required=True, help="nightly signing private key")
    s.add_argument("--channel-key", type=Path, required=True,
                   help="directory holding channel-key.json and its root signature")
    s.add_argument("--root-pubkey", required=True, help="pinned official public key (hex or file)")
    s.add_argument("--output", type=Path, required=True)
    s.add_argument("--publisher", help="prebuilt fes-catalog-publish binary (default: go run)")
    s.add_argument("--live", default=LIVE, metavar="URL", help="the live channel to start from")
    s.add_argument("--drop", action="append", default=[], metavar="ROW",
                   help="leave out this live row on purpose, such as cores/de25_nano/mister.snes")
    o = commands.add_parser("os-image", help="keep a kit-tested OS image and its descriptor")
    o.add_argument("--descriptor", type=Path, required=True, help="written by `fes-catalog-publish os-image`")
    o.add_argument("--payload", type=Path, required=True, help="the image the descriptor names")
    o.add_argument("--evidence", type=Path, required=True, help="the passing kit test record for this image")
    k = commands.add_parser("kit-software", help="keep a kit-tested kit software bundle")
    source = k.add_mutually_exclusive_group(required=True)
    source.add_argument("--baseline", type=Path, help="the DE10 HIL baseline record (current.json)")
    source.add_argument("--bundle", type=Path, help="a bundle.tar tested outside the baseline, with --evidence")
    k.add_argument("--evidence", type=Path, help="the passing kit test record for --bundle")
    for command in (s, o, k):
        command.add_argument("--history", type=Path, default=HISTORY,
                             help="permanent copies of published kit software and OS images (default: %(default)s)")
    u = commands.add_parser("upload", help="make a staged feed the live nightly channel")
    u.add_argument("--feed", type=Path, required=True)
    u.add_argument("--host", required=True)
    u.add_argument("--origin-root", default=ORIGIN_ROOT)
    u.add_argument("--drop", action="append", default=[], metavar="ROW", help="as for stage")
    args = parser.parse_args()
    if args.command == "kit-software" and bool(args.bundle) != bool(args.evidence):
        parser.error("--bundle and --evidence go together")
    if args.command == "mirror":
        mirror(args.remote_store, args.store)
        return 0
    if args.command == "check-firmware":
        with tempfile.TemporaryDirectory() as tmp:
            manifests = build_firmware(args.spec, official_spec(args.spec), tmp)
            result = [{k: entry[k] for k in ("id", "kind", "version", "size", "sha256")} for entry in manifests]
    elif args.command == "kit-software":
        history = args.history / KIT_SOFTWARE_HISTORY
        result = (add_tested_bundle(args.bundle, args.evidence, history) if args.bundle
                  else add_kit_software(args.baseline, history))
    elif args.command == "os-image":
        result = add_os_image(args.descriptor, args.payload, args.evidence, args.history / OS_IMAGE_HISTORY)
    elif args.command == "stage":
        root_pubkey = args.root_pubkey
        if Path(root_pubkey).exists():
            root_pubkey = str(Path(root_pubkey).resolve())
        publisher_bin = str(Path(args.publisher).resolve()) if args.publisher else None
        result = stage(args.store.resolve(), args.spec.resolve(), args.key.resolve(), args.channel_key.resolve(),
                       root_pubkey, args.output, publisher_bin, live=args.live.rstrip("/"),
                       history=args.history.resolve(), drop=args.drop)
    else:
        result = upload(args.feed, args.host, args.origin_root, args.drop)
    json.dump(result, sys.stdout, indent=2)
    print()
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (KeyError, ValueError, OSError, subprocess.SubprocessError) as error:
        sys.exit("nightly catalog: " + str(error))
