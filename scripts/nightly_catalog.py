#!/usr/bin/env python3
"""Publish the farm's qualified core packages as the official nightly catalog.

ADR 0009: each board/core cell reaches nightly with every passing farm build.
`stage` reads the qualification store's current object per cell, re-verifies
it, signs a nightly index with the farm's nightly key and checks the result
against the pinned root key through the channel key certificate (ADR 0010).
`upload` puts a staged feed live as a new generation on the catalog origin.
`kit-software` keeps a copy of each promoted HIL baseline's kit software
bundle, and `stage --kit-software` publishes the newest of them.
`os-image` keeps a copy of each kit-tested OS image with its `fes.os-image`
descriptor (ADR 0012), and `stage --os-images` publishes the newest of them.
"""
import argparse
import datetime
import hashlib
import json
from pathlib import Path
import secrets
import shutil
import subprocess
import sys
import tempfile
import tomllib

import nightly_qualification as nq
from core_dev_accept import candidate_arguments
import cores


ROOT = Path(__file__).resolve().parents[1]
FOGCAST = ROOT / "sources/FogCast"
# The official catalog spec comes from the distribution checkout (ADR 0015).
SPEC = cores.DISTRIBUTION / "config/catalog-v2/official.toml"
SOURCE_ID = "org.fes.official"
CHANNEL = "nightly"
CHANNEL_KEY_FILES = ("channel-key.json", "channel-key.json.sig")
PLATFORMS = {"de10-nano": "de10_nano", "de25-nano": "de25_nano"}
ORIGIN_ROOT = "/srv/fes-catalog"
KIT_SOFTWARE_ENTRIES = "entries.json"
# Kits move forward on their own only from an entry the index still lists,
# so a run of recent releases stays published.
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


def add_kit_software(baseline, history):
    """Copy the promoted HIL baseline's kit software bundle into history.

    The baseline is promoted only after the bundle passed kit smoke on the
    kits, so it is the kit software the farm has qualified. Promotion builds
    are pruned, so history keeps its own copy of every bundle it publishes.
    """
    current = nq.read(baseline)
    tx = nq.read(Path(current["baseline_transaction"]) / "transaction.json")
    candidate = tx["candidate"]
    if tx.get("state") != "PROMOTED" or candidate["bundle"] != current["kit_sw"]:
        raise ValueError("baseline transaction is not the promotion of the current kit software")
    bundle_id = nq.hex_digest(candidate["bundle"])
    bundle_sha = nq.hex_digest(candidate["bundle_sha256"])
    promoted = datetime.datetime.fromisoformat(current["promoted_at"]).astimezone(datetime.timezone.utc)
    history = Path(history)
    history.mkdir(parents=True, exist_ok=True)
    entries_path = history / KIT_SOFTWARE_ENTRIES
    entries = nq.read(entries_path) if entries_path.exists() else []
    if any(e["id"] == bundle_id for e in entries):
        return dict(added=False, id=bundle_id)
    target = history / f"{bundle_id}.tar"
    source = Path(tx["build_dir"]) / "ks/bundle.tar"
    with source.open("rb") as src, tempfile.NamedTemporaryFile(dir=history, prefix=".bundle-", delete=False) as tmp:
        shutil.copyfileobj(src, tmp)
    if file_sha256(tmp.name) != bundle_sha:
        Path(tmp.name).unlink()
        raise ValueError("promoted bundle does not match its recorded SHA-256: " + str(source))
    Path(tmp.name).chmod(0o444)
    Path(tmp.name).replace(target)
    entries.append(dict(id=bundle_id, sha256=bundle_sha, revision=current["host_commit"],
                        base_image=current["image_good"],
                        published_at=promoted.strftime("%Y-%m-%dT%H:%M:%SZ")))
    nq.write(entries_path, (json.dumps(entries, indent=2) + "\n").encode())
    return dict(added=True, id=bundle_id, published_at=entries[-1]["published_at"])


def kit_software_rows(history, keep=KIT_SOFTWARE_KEEP):
    """The newest kit software bundles in history, checked against their record."""
    history = Path(history)
    entries = sorted(nq.read(history / KIT_SOFTWARE_ENTRIES), key=lambda e: (e["published_at"], e["id"]))
    rows = []
    for entry in entries[-keep:]:
        bundle = history / f"{nq.hex_digest(entry['id'])}.tar"
        if file_sha256(bundle) != nq.hex_digest(entry["sha256"]):
            raise ValueError("kit software history copy is corrupt: " + str(bundle))
        rows.append(dict(id=entry["id"], bundle=str(bundle), published_at=entry["published_at"]))
    return rows


def copy_checked(source, target, sha256):
    """Copy source to target read-only, checking its SHA-256 on the way."""
    with Path(source).open("rb") as src, tempfile.NamedTemporaryFile(dir=Path(target).parent, prefix=".copy-",
                                                                     delete=False) as tmp:
        shutil.copyfileobj(src, tmp)
    if file_sha256(tmp.name) != sha256:
        Path(tmp.name).unlink()
        raise ValueError(f"{source} does not match its SHA-256 {sha256}")
    Path(tmp.name).chmod(0o444)
    Path(tmp.name).replace(target)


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
    entries_path = history / OS_IMAGE_ENTRIES
    entries = nq.read(entries_path) if entries_path.exists() else []
    if any(e["image_sha256"] == image_sha and e["platform"] == d["platform"] for e in entries):
        return dict(added=False, platform=d["platform"], image_sha256=image_sha)
    # The catalog ID is platform-version, so a version names one image.
    if any(e["platform"] == d["platform"] and e["version"] == d["version"] for e in entries):
        raise ValueError(f"{d['platform']} {d['version']} is already kept as another image")
    ext = ".itb" if d["payload"]["kind"] == "dualboot-fit" else ".img"
    copy_checked(payload, history / f"{image_sha}{ext}", image_sha)
    descriptor_sha = hashlib.sha256(raw).hexdigest()
    copy_checked(descriptor, history / f"{descriptor_sha}.json", descriptor_sha)
    when = published_at or datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    entries.append(dict(platform=d["platform"], version=d["version"], fes_revision=d["fes_revision"],
                        image_sha256=image_sha, payload=f"{image_sha}{ext}", descriptor=f"{descriptor_sha}.json",
                        descriptor_sha256=descriptor_sha, evidence_sha256=evidence_sha, published_at=when))
    nq.write(entries_path, (json.dumps(entries, indent=2) + "\n").encode())
    return dict(added=True, platform=d["platform"], version=d["version"], image_sha256=image_sha)


def os_image_rows(history, keep=OS_IMAGE_KEEP):
    """The newest kept images of each platform, checked against their record."""
    history = Path(history)
    entries = sorted(nq.read(history / OS_IMAGE_ENTRIES), key=lambda e: (e["published_at"], e["image_sha256"]))
    rows = []
    for platform in OS_IMAGE_PLATFORMS:
        for entry in [e for e in entries if e["platform"] == platform][-keep:]:
            payload, descriptor = history / entry["payload"], history / entry["descriptor"]
            if file_sha256(payload) != entry["image_sha256"] or file_sha256(descriptor) != entry["descriptor_sha256"]:
                raise ValueError("OS image history copy is corrupt: " + str(payload))
            rows.append(dict(id=f"{platform}-{entry['version']}", published_at=entry["published_at"],
                             descriptor=str(descriptor), payload=str(payload)))
    return rows


def qualified_cells(store):
    """Map (platform, core_id) to the verified archive of each cell's current object."""
    state = nq.read(store / "state.json")
    cells = {}
    for name, cell in sorted(state["cells"].items()):
        if "object" not in cell:
            continue
        board, core = name.split("/", 1)
        if board not in PLATFORMS:
            raise ValueError("unknown board in qualification store: " + board)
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
        candidate_arguments(root / "prepared.json", provenance)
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
    import recipes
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


def nightly_spec(spec_path, cells, extra_rows=(), *, core_options=False):
    """The official spec's rows, and port rows, that have a qualified cell, pointed at its archive."""
    spec = tomllib.loads(Path(spec_path).read_text())
    if spec.get("publisher_id") != SOURCE_ID:
        raise ValueError("spec is not the official catalog")
    # The publisher reads the spec from a temporary directory, so a file the
    # official spec names relative to its own directory is made absolute here.
    spec_dir = Path(spec_path).resolve().parent
    options = native_options(ROOT) if core_options else {}
    official = spec.get("cores", [])
    for row in official:
        for field in ("icon", "options_file"):
            if row.get(field):
                row[field] = str(spec_dir / row[field])
        if "options_file" not in row and row["core_id"] in options:
            row["options_file"] = str(options[row["core_id"]])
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
        published = dict(row, archive=cell["archive"])
        # Older kits reject the whole signed index on unknown fields. Gate
        # explicit files and auto-discovery alike until readers roll out.
        if not core_options:
            published.pop("options_file", None)
        rows.append(published)
    if not rows:
        raise ValueError("no qualified cell has an official catalog row")
    unlisted = sorted(f"{p}/{c}" for p, c in set(cells) - used if c != "fes.menu")
    return dict(publisher_id=SOURCE_ID, channel=CHANNEL, cores=rows), unlisted


def publisher(args, publisher_bin):
    command = [publisher_bin] if publisher_bin else ["go", "run", "./cmd/fes-catalog-publish"]
    result = subprocess.run(command + args, cwd=FOGCAST, check=True, stdout=subprocess.PIPE, text=True)
    return json.loads(result.stdout)


def stage(store, spec_path, key, channel_key_dir, root_pubkey, output, publisher_bin=None, kit_software=None,
          os_images=None, *, core_options=False):
    output = Path(output).absolute().parent.resolve() / Path(output).name
    if output.exists() or output.is_symlink():
        raise FileExistsError(output)
    for name in CHANNEL_KEY_FILES:
        if not (Path(channel_key_dir) / name).is_file():
            raise FileNotFoundError(Path(channel_key_dir) / name)
    cells = qualified_cells(store)
    spec, unlisted = nightly_spec(spec_path, cells, port_rows(cells), core_options=core_options)
    if kit_software:
        spec["kit_software"] = kit_software_rows(kit_software)
    if os_images:
        spec["os_images"] = os_image_rows(os_images)
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent, prefix=".nightly-") as tmp:
        spec_file = Path(tmp) / "nightly-spec.json"
        spec_file.write_text(json.dumps(spec, indent=2) + "\n")
        # The publisher makes output a link to a fresh generation directory.
        publisher(["publish", "--spec", str(spec_file), "--key", str(key), "--output", str(output)], publisher_bin)
    feed = output.resolve()
    for name in CHANNEL_KEY_FILES:
        shutil.copyfile(Path(channel_key_dir) / name, feed / name)
    verified = publisher(["verify", "--dir", str(feed), "--pubkey", root_pubkey, "--delegated",
                          "--channel", CHANNEL, "--check-blobs"], publisher_bin)
    published = {(c["compatibility"]["platform"], c["core_id"]) for c in verified["index"]["cores"]}
    return dict(output=str(output), feed=str(feed), index_sha256=verified["index_sha256"],
                channel_key_serial=verified["channel_key"]["serial"],
                channel_key=verified["channel_key"]["public_key_hex"],
                blobs_checked=verified["blobs_checked"],
                cores=[dict(platform=p, core_id=c, main=cells[(p, c)]["main"], object=cells[(p, c)]["object"])
                       for p, c in sorted(published)],
                kit_software=[dict(id=k["id"], platform=k["platform"], version=k["version"],
                                   published_at=k["published_at"]) for k in verified["index"].get("kit_software", [])],
                os_images=[dict(id=i["id"], platform=i["platform"], version=i["version"],
                                published_at=i["published_at"]) for i in verified["index"].get("os_images", [])],
                unlisted=unlisted)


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


def upload(feed, host, origin_root=ORIGIN_ROOT):
    """Upload a staged feed as a new generation, then switch v2/nightly to it."""
    feed = Path(feed).resolve()
    index_sha = hashlib.sha256((feed / "index.json").read_bytes()).hexdigest()
    for name in ("index.json.sig", *CHANNEL_KEY_FILES):
        if not (feed / name).is_file():
            raise FileNotFoundError(feed / name)
    generation = f"{CHANNEL}-gen-{index_sha[:12]}-{secrets.randbelow(1 << 32)}"
    live = f"{origin_root}/v2/{CHANNEL}"
    previous = subprocess.run(["ssh", host, "readlink", live], stdout=subprocess.PIPE, text=True).stdout.strip()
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
    if previous:
        old = f"{origin_root}/generations/{Path(previous).name}/blobs"
        carry = (f"mkdir -p {gen_dir}/blobs; test -d {old} && "
                 f"rsync -a --ignore-existing --link-dest={old} {old}/ {gen_dir}/blobs/; ")
    # Every generation is world-readable whatever umask staged it (rsync -a
    # keeps source modes, and macOS rsync has no --chmod).
    carry += f"chmod -R u=rwX,go=rX {gen_dir}; "
    switch = (f"set -e; {carry}cd {origin_root}/v2; ln -sfn ../generations/{generation} .{CHANNEL}.tmp; "
              f"mv -T .{CHANNEL}.tmp {CHANNEL}; readlink {CHANNEL}")
    subprocess.run(["ssh", host, switch], check=True)
    return dict(generation=generation, previous=previous or None, index_sha256=index_sha)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    m = commands.add_parser("mirror", help="copy a remote store's current qualified objects")
    m.add_argument("--remote-store", required=True, metavar="HOST:PATH")
    m.add_argument("--store", type=Path, required=True)
    s = commands.add_parser("stage", help="sign and verify a nightly feed from the qualification store")
    s.add_argument("--store", type=Path, required=True)
    s.add_argument("--spec", type=Path, default=SPEC)
    s.add_argument("--key", type=Path, required=True, help="nightly signing private key")
    s.add_argument("--channel-key", type=Path, required=True,
                   help="directory holding channel-key.json and its root signature")
    s.add_argument("--root-pubkey", required=True, help="pinned official public key (hex or file)")
    s.add_argument("--output", type=Path, required=True)
    s.add_argument("--publisher", help="prebuilt fes-catalog-publish binary (default: go run)")
    s.add_argument("--core-options", action="store_true",
                   help="publish core options after kits have catalog readers that understand them")
    s.add_argument("--kit-software", type=Path, metavar="HISTORY",
                   help="also publish the newest kit software bundles kept by `kit-software`")
    s.add_argument("--os-images", type=Path, metavar="HISTORY",
                   help="also publish the newest OS images kept by `os-image`")
    o = commands.add_parser("os-image", help="keep a kit-tested OS image and its descriptor")
    o.add_argument("--descriptor", type=Path, required=True, help="written by `fes-catalog-publish os-image`")
    o.add_argument("--payload", type=Path, required=True, help="the image the descriptor names")
    o.add_argument("--evidence", type=Path, required=True, help="the passing kit test record for this image")
    o.add_argument("--history", type=Path, required=True)
    k = commands.add_parser("kit-software", help="keep the promoted HIL baseline's kit software bundle")
    k.add_argument("--baseline", type=Path, required=True, help="the HIL baseline record (current.json)")
    k.add_argument("--history", type=Path, required=True)
    u = commands.add_parser("upload", help="make a staged feed the live nightly channel")
    u.add_argument("--feed", type=Path, required=True)
    u.add_argument("--host", required=True)
    u.add_argument("--origin-root", default=ORIGIN_ROOT)
    args = parser.parse_args()
    if args.command == "mirror":
        mirror(args.remote_store, args.store)
        return 0
    if args.command == "kit-software":
        result = add_kit_software(args.baseline, args.history)
    elif args.command == "os-image":
        result = add_os_image(args.descriptor, args.payload, args.evidence, args.history)
    elif args.command == "stage":
        root_pubkey = args.root_pubkey
        if Path(root_pubkey).exists():
            root_pubkey = str(Path(root_pubkey).resolve())
        publisher_bin = str(Path(args.publisher).resolve()) if args.publisher else None
        result = stage(args.store.resolve(), args.spec.resolve(), args.key.resolve(), args.channel_key.resolve(),
                       root_pubkey, args.output, publisher_bin,
                       args.kit_software.resolve() if args.kit_software else None,
                       args.os_images.resolve() if args.os_images else None, core_options=args.core_options)
    else:
        result = upload(args.feed, args.host, args.origin_root)
    json.dump(result, sys.stdout, indent=2)
    print()
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (KeyError, ValueError, OSError, subprocess.SubprocessError) as error:
        sys.exit("nightly catalog: " + str(error))
