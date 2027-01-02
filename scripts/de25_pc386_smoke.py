#!/usr/bin/env python3
"""DOS PC smoke and Quake benchmarks inside a managed DE25 kit claim (J8G as D25, or CBL)."""

import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import re
import secrets
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import tomllib

from de25_conformance import Host, TEXT_KEYS, audio_windows, frame_delta, grab, judge_audio, png_dimensions, rgb, tesseract
from pcxt_game_audio_capture import AudioRecorder
import de25_quake_benchmark as benchmark

CAPTURE = {"id": "fes.capture.pc386-native", "major": 1, "minor": 0, "required": False}
READERS = r"""
for proc in /proc/[0-9]*; do
    exe=$(readlink "$proc/exe") || continue
    case "$exe" in
      */pc386-native-capture-reader)
        echo "reader ${proc##*/} $(awk '{print $22}' "$proc/stat")"
        grep 'fes-de25-window' "$proc/maps" || :
        for fd in "$proc"/fd/*; do readlink "$fd" || :; done | grep 'fes-de25-window' | sed 's/^/fd /' || :
        ;;
    esac
done
"""
DISKS = {
    "pmode": ("b4be6e29297168abb31ca536829cbd8a42e9fb05093d16793932ea51d72814b3", 260),
    "bench": ("e69a4cb6462a79c47f55adef11d41c652481017dd541ae980cf27beed5e4823c", 80),
}
QUAKE_SOUND_ON = "quake -condebug -nojoy -nocdaudio +exec mode0.cfg +timedemo demo1"
QUAKE_COMMAND = QUAKE_SOUND_ON.replace(" -nocdaudio", " -nosound -nocdaudio")
DOS_KEYS = {**TEXT_KEYS, ";": "semicolon", ":": "shift+semicolon", ">": "shift+period",
            "+": "shift+equal", "_": "shift+minus", "\\": "backslash"}
SCORE = re.compile(r"\b969\s+frames\s+(\d+\.\d)\s+seconds\s+(\d+\.\d)\s+fps\b", re.I)
QUAKE_RECORD_TIMEOUT_SECONDS = 30
QUAKE_RECORD_RETRY_SECONDS = 0.25
# The timedemo redraws every frame. The finished console is still for as long
# as Quake waits, so this long a still screen marks the end of demo1.
QUAKE_SETTLE_SECONDS = 15
# The top 90% of the frame leaves out the blinking console cursor and the version tag.
QUAKE_SETTLE_CROP = "crop=iw:ih*0.9:0:0"
# Quake demo1 ("the Necropolis") is dark with 16:9 side pillars and a static
# status bar, so genuine motion can shift pixels by less than the 96-count
# conformance default while frozen frames remain <= 0.0006 at threshold 24.
QUAKE_MOTION_RGB_THRESHOLD = 24
QUAKE_MOTION_MIN_DELTA = 0.008
# ALSA/MS2109 stream startup can emit a single-window transient click (~2.7 ms
# in window 0); sustained SB16 game audio produces >= 3 loud windows.
QUAKE_NOSOUND_MAX_LOUD_WINDOWS = 1
QUAKE_SOUND_MIN_LOUD_WINDOWS = 3
HDMI_AUDIO_MIN_RMS = 450
NATIVE_AUDIO_MIN_RMS = 250


def kit_name(value):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,31}", value):
        raise argparse.ArgumentTypeError(f"invalid DE25 kit name: {value!r}")
    return value


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def package_contract(package, head, slug):
    with tarfile.open(package) as archive:
        descriptor = tomllib.loads(archive.extractfile("manifest.toml").read().decode())
    require(descriptor["build"]["revision"] == head, "pc386 package revision differs from the selected head")
    interfaces = {entry["id"] for entry in descriptor.get("interfaces", [])}
    markers = [entry for entry in descriptor.get("interfaces", []) if entry["id"] == CAPTURE["id"]]
    if descriptor["core"]["id"] == "fes.pcp5":
        require(descriptor["target"]["platform"] == "de25_nano" and slug == "fes.pcp5",
                "pcp5 requires the DE25 pcp5 package and slug")
        require("fes.media.pc-floppy" in interfaces, "DE25 pcp5 package must declare fes.media.pc-floppy")
        require("fes.media.atapi-cd" in interfaces, "DE25 pcp5 package must declare fes.media.atapi-cd")
        require(not markers or markers == [CAPTURE],
                "native capture marker requires the fixed DE25 pc386-native contract")
        return "pcp5", bool(markers)
    require(descriptor["core"]["id"] == "fes.pc386" and descriptor["target"]["platform"] == "de25_nano",
            "expected a DE25 pc386 package")
    require("fes.media.pc-floppy" in interfaces, "DE25 pc386 package must declare fes.media.pc-floppy")
    require("fes.media.atapi-cd" in interfaces, "DE25 pc386 package must declare fes.media.atapi-cd")
    models = set(re.findall(r"\bi?(486sx|486dx)\b", descriptor["core"]["description"].lower()))
    require(len(models) == 1, "pc386 manifest must identify one supported CPU model")
    model = models.pop()
    require(slug in {"fes.pc386", f"fes.pc386-{model}"}, f"pc386 slug {slug} disagrees with manifest model {model}")
    require(not markers or markers == [CAPTURE],
            "native capture marker requires the fixed DE25 pc386-native contract")
    return model, bool(markers)


def capture_views(output):
    """Require the only capture process to have precisely the two read-only views."""
    readers, ranges = [], []
    for line in output.splitlines():
        bits = line.split()
        if not bits:
            continue
        if bits[0] == "reader":
            require(len(bits) == 3 and all(value.isdecimal() for value in bits[1:]), "invalid reader identity")
            readers.append(tuple(map(int, bits[1:])))
        elif bits[0] == "fd":
            raise RuntimeError("reader retained the full window descriptor")
        else:
            start, end = (int(value, 16) for value in bits[0].split("-"))
            ranges.append((int(bits[2], 16), end - start, bits[1]))
    require(len(readers) == 1 and sorted(ranges) == [
        (0x00a00000, 0x600000, "r--s"), (0x01005000, 0x11000, "r--s")
    ], f"unexpected DE25 capture process and mappings: {output}")
    return {"pid": readers[0][0], "start_ticks": readers[0][1], "ranges": sorted(ranges)}


def preflight(drives, model, pair=False, require_media_tools=None):
    disks = ("pmode", "bench") if model == "486dx" else ("pmode",)
    if pair:
        require(model in {"486dx", "pcp5"}, "Quake requires a CPU model with x87")
        disks = ("bench",)
        require(shutil.which("mtype"), "Quake readback requires mtools")
    for name in disks:
        digest, cylinders = DISKS[name]
        path = drives / f"{name}.img"
        with path.open("rb") as stream:
            require(path.stat().st_size == cylinders * 16 * 63 * 512 and
                    hashlib.file_digest(stream, "sha256").hexdigest() == digest,
                    f"fixture identity mismatch: {path}")
    for tool in ("ffmpeg", "tesseract"):
        require(shutil.which(tool), f"required capture tool missing: {tool}")
    if require_media_tools is None:
        require_media_tools = not pair
    if require_media_tools:
        for tool in ("mformat", "mcopy", "mtype"):
            require(shutil.which(tool), f"required floppy tool missing: {tool}")


# DOOM 1.9 General MIDI overrides written onto the session's copy-on-write disk
# so pinned pmode.img stays untouched: snd_musicdevice 8 = General MIDI on
# MPU-401 port 0x330 (816), snd_sfxdevice 3 = Sound Blaster, music_volume 12.
DOOM_GM_CFG_OVERRIDES = (
    "snd_musicdevice 8",
    "snd_mport 816",
    "music_volume 12",
)


def doom_hud_crop_filter(frame: Path) -> str:
    """Select the Doom E1M1 HUD crop for raw VGA (<= 1.55) vs 16:9 pillarboxed frames."""
    dims = png_dimensions(frame)
    if dims is not None and dims[1] > 0 and (dims[0] / dims[1]) <= 1.55:
        return "crop=iw*0.170:ih*0.041:iw*0.150:ih*0.945,format=gray,scale=750:-1:flags=neighbor"
    return "crop=iw*0.11:ih*0.041:iw*0.245:ih*0.945,format=gray,scale=750:-1:flags=neighbor"


def dos_prompt_crop_filters(frame: Path) -> tuple[str, ...]:
    """Select DOS prompt OCR crops for unpillarboxed raw/960x720 vs 16:9 HDMI frames."""
    dims = png_dimensions(frame)
    if dims is not None and dims[0] < 1280:
        # Raw VGA text (720x400 / 640x400) and cropped 960x720 frames have no 16:9 left pillarbox.
        # Check width rather than aspect ratio because 720/400 = 1.80 > 1.55.
        return (
            "crop=iw*0.31:ih*0.04:0:ih*0.88,extractplanes=r,negate,scale=900:-1",
            "crop=iw*0.22:ih*0.04:0:ih*0.88,extractplanes=r,eq=contrast=3:brightness=0.3,"
            "scale=900:-1:flags=neighbor,pad=iw+80:ih+80:40:40:white",
        )
    return (
        "crop=iw*0.23:ih*0.035:iw*0.12:ih*0.88,extractplanes=r,negate,scale=900:-1",
        "crop=iw*0.155:ih*0.036:iw*0.125:ih*0.882,extractplanes=r,eq=contrast=3:brightness=0.3,"
        "scale=900:-1:flags=neighbor,pad=iw+80:ih+80:40:40:white",
    )


def quake_console_ready(text):
    # The DOS prompt echoes the full launch command, including the marker.
    # The active Quake console prints the marker as the first word of a line.
    return any(re.match(r"^benchready(?:$|[^a-z0-9])", "".join(line.lower().split()))
               for line in text.splitlines())


def quake_dos_prompt_visible(text):
    return re.search(r"c[:!i1l]\\marks\\quakes[>)}\]_»?]", "".join(text.lower().split())) is not None


def bound_console_demo(log):
    marker = re.search(r"(?m)^benchready[ \t]*$", log)
    command = "]" + benchmark.CONSOLE_DEMO
    entered = list(re.finditer(r"(?m)^" + re.escape(command) + r"[ \t]*$", log))
    demos = list(re.finditer(r"(?m)^Playing demo from demo1\.dem\.$", log))
    scores = list(SCORE.finditer(log))
    return bool(marker and len(entered) == len(demos) == len(scores) == 1
                and marker.end() < entered[0].start() < demos[0].start() < scores[0].start())


def screen_digest(frame):
    return subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-i", str(frame), "-vf", QUAKE_SETTLE_CROP,
                           "-f", "md5", "-"], stdin=subprocess.DEVNULL, capture_output=True, text=True,
                          check=True, timeout=15).stdout.strip()


class ScreenSettle:
    """Reads the end of demo1 from a still screen, not from OCR of its score line.

    Quake's console font reads "969 frames" as "$69" or worse. The saved
    ID1/QCONSOLE.LOG proves the demo completed and gives its score. This
    probe gives the host's upper bound on the demo: the moment it first saw
    the screen that then stayed still.
    """

    def __init__(self, seconds=QUAKE_SETTLE_SECONDS, clock=time.monotonic, digest=screen_digest):
        self.seconds, self.clock, self.digest = seconds, clock, digest
        self.seen, self.since = None, None

    def __call__(self, frame):
        now = self.clock()
        digest = self.digest(frame)
        if digest != self.seen:
            self.seen, self.since = digest, now
            return None
        if now - self.since < self.seconds:
            return None
        return {"screen_settled": True, "settled_from_monotonic": self.since, "settled_seconds": now - self.since}


def timedemo_result(text):
    match = SCORE.search(text)
    if not match:
        return None
    # The log also prints a mode during startup. Require the response to
    # the explicit query issued after the timedemo.
    mode = re.search(r"(?im)vid_describecurrentmode[ \t\r]*\n[ \t]*320[ \t]*x[ \t]*200[ \t\r]*$",
                     text[match.end():])
    seconds, fps = map(float, match.groups())
    if mode and seconds > 0 and fps > 0 and abs(969 / seconds - fps) <= 0.06:
        return {"frames": 969, "seconds": seconds, "fps": fps, "mode": "320x200"}
    return None


def read_region(frame, video_filter, psm):
    cropped = frame.with_suffix(".ocr.png")
    subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-y", "-i", str(frame), "-vf",
                    video_filter, "-frames:v", "1", str(cropped)],
                   stdin=subprocess.DEVNULL, check=True, timeout=15)
    return tesseract(cropped, psm)


MARKER_OCR_FILTER = "scale=iw*2:ih*2:flags=lanczos,format=gray,negate"
# PSM 11 on the 1080p capture is the reading that missed on J8G. A miss retries
# the same frame as one text block: 2x nearest-neighbour, dark-on-light, higher contrast.
FREEDOS_OCR_FILTER = "scale=iw*2:ih*2:flags=neighbor,format=gray,negate,eq=contrast=2.5"

# FreeDOS boot as tesseract reads it. fes#422 HIL on J8G got "FreeCon version 8.86"
# and prompt lines "Ci\}-", "Cid", "Ci\d4i-". CBL got "FreeCom version 0.86" and "Ci\>".
# Colon is read as ':', 'i', '1', 'N' or '''. The backslash is '\', '/', 'n', '}' or ']'.
# '>' is '>', '_', '-' or a trailing 'd'. "Cid" is "\>" collapsed into one glyph.
# The prompt is required: HimemX prints before FreeCOM accepts commands.
# FreeCom, or HimemX plus an XMS line, is the other marker.
# XMS_Swap on the FreeCom banner is not the XMS line.
_FREECOM = re.compile(r"\bfree\s*co[mn]\b", re.IGNORECASE)
_HIMEMX = re.compile(r"\bh[i1l]memx\b", re.IGNORECASE)
_XMS = re.compile(r"\bxms\b", re.IGNORECASE)
def _prompt_re(drive="c"):
    return re.compile(
        rf"(?im)^[ \t]*{re.escape(drive)}[:i1lN'](?:"
        r"[\\/n}\]][^\n]{0,3}(?:[>_\-}\)]|d(?![a-z]))"
        r"|[}\]][_\-]"
        r"|d[>_\-]?[ \t]*\r?$"
        r")"
    )


_PROMPT = _prompt_re("c")


def freedos_visible(text, drive="c"):
    """True when OCR shows a DOS prompt for `drive` and another FreeDOS marker.

    HimemX's banner is on screen before FreeCOM accepts keys, so that banner
    alone is not a finished boot. The other marker is FreeCom, or HimemX plus
    an XMS line.
    """
    if not _prompt_re(drive).search(text):
        return False
    if _FREECOM.search(text):
        return True
    return _HIMEMX.search(text) is not None and _XMS.search(text) is not None


def freedos_boot_reading(frame, seen, drive="c"):
    """Keep a PSM 11 reading that already shows FreeDOS; otherwise retry filtered PSM 6/11."""
    if freedos_visible(seen, drive=drive):
        return seen
    text = seen
    for psm in (6, 11):
        text = read_region(frame, FREEDOS_OCR_FILTER, psm)
        if freedos_visible(text, drive=drive):
            return text
    return text


ATAPI_SMOKE_COM = bytes.fromhex(
    "fc8cc88ed88ec031c98a0e8000be810085c97436ac493c2074f63c0974f20c20"
    "3c6974383c75746e3c720f84cc003c700f84e2003c730f84f2003c670f840201"
    "3c740f8406013c657455c6062d04eec6062e0400c6062f0400e90701be7b03bf"
    "3004b92400e857010f82ea00a8210f85e400be3804bfab03b90300f3a60f85d5"
    "00be4004bfae03b90c00f3a60f85c600baba03e9f400b306b728bacd03eb09b3"
    "02b73aba0204eb005352be6303bf300431c9e80a01723aa8207536a8017432be"
    "6f03bf3004b91200e8f4007224a82175205a5b8a26320480e40f88262e048a0e"
    "3c04880e2f0438dc750b38f97507e999005a5beb61a22d04eb69be8703bf3004"
    "b94000e8b900724ea821754ac6066f0424ba3004eb74be9303bf300431c9e89e"
    "007233a821752fbae203eb5ebe9f03bf300431c9e88800721da8217519baf203"
    "eb48b81300cd10b8004ccd21b80300cd10b8004ccd21a22d04c6062e0400c606"
    "2f0400a02d04bf1e04e82700a02e04bf2104e81e00a02f04bf2404e81500ba13"
    "04b409cd21b8014ccd21b409cd21b8004ccd2150c0e804e8030058240f04303c"
    "3976020407aac3ba770166b900004000eca8807408664975f7b0fff9c3f8c389"
    "0e2904893e2b0456e8dcff5e0f829100ba7603b002eeba710130c0eeba740130"
    "c0ee42b008ee42b0a0ee42b0a0ee56e8b5ff5e7262a821755ea808745aba7001"
    "b90600f36fe89fff724da808743dba7401ec88c342ec88c743d1eb74e8ba7001"
    "8b3e2b04ed833e2904027208ab832e290402eb0e833e2904017507aac7062904"
    "00004b75df893e2b04ebba88c3ba760330c0ee88d8f8c388c3ba760330c0ee88"
    "d8f9c30000000000000000000000000300000012000000000000001200000024"
    "000000000000002800000000150000010000004500000000200005dc0000004e"
    "000000000000000000000046455370633338362043442d524f4d617461706920"
    "696e7175697279206f6b0d0a24617461706920617474656e74696f6e206f6b0d"
    "0a24617461706920706c6179206f6b0d0a2461746170692073746f70206f6b0d"
    "0a24617461706920656a656374206f6b0d0a246174617069206661696c203030"
    "2030302030300d0a240000000000000000000000000000000000000000000000"
    "0000000000000000000000000000000000000000000000000000000000000000"
    "00000000000000000000000000000000"
)
CD_AUDIO_SECTORS = 1500  # 20.0 s at 75 Red Book sectors/s
CD_AUDIO_FREQ_HZ = 1000


def make_eltorito_iso(boot_image, media_type=2, data_sectors=None, minimum_sectors=32):
    """Build a minimal ISO-9660 + El Torito bootable disc image (2048-byte sectors)."""
    boot_lba = 20
    boot_padded_len = ((max(len(boot_image), 2048) + 2047) // 2048) * 2048
    boot_sectors = boot_padded_len // 2048
    highest_lba = max([boot_lba + boot_sectors, minimum_sectors, *(k + 1 for k in (data_sectors or {}))])
    buf = bytearray(highest_lba * 2048)

    def put_both32(off, val):
        buf[16 * 2048 + off:16 * 2048 + off + 4] = val.to_bytes(4, "little")
        buf[16 * 2048 + off + 4:16 * 2048 + off + 8] = val.to_bytes(4, "big")

    def put_both16(off, val):
        buf[16 * 2048 + off:16 * 2048 + off + 2] = val.to_bytes(2, "little")
        buf[16 * 2048 + off + 2:16 * 2048 + off + 4] = val.to_bytes(2, "big")

    pvd = 16 * 2048
    buf[pvd:pvd + 7] = b"\x01CD001\x01"
    buf[pvd + 40:pvd + 72] = b"FESCD01".ljust(32, b" ")
    put_both32(80, highest_lba)
    put_both16(120, 1)
    put_both16(124, 1)
    put_both16(128, 2048)

    br = 17 * 2048
    buf[br:br + 7] = b"\x00CD001\x01"
    buf[br + 7:br + 39] = b"EL TORITO SPECIFICATION".ljust(32, b"\x00")
    buf[br + 0x47:br + 0x4b] = (19).to_bytes(4, "little")

    buf[18 * 2048:18 * 2048 + 7] = b"\xffCD001\x01"

    cat = 19 * 2048
    val = bytearray(32)
    val[0] = 0x01
    val[30] = 0x55
    val[31] = 0xAA
    words = [int.from_bytes(val[i:i + 2], "little") for i in range(0, 32, 2)]
    val[28:30] = ((-sum(words)) & 0xffff).to_bytes(2, "little")
    buf[cat:cat + 32] = val

    sector_count = 4 if media_type == 0 else 1
    ent = bytearray(32)
    ent[0] = 0x88
    ent[1] = media_type
    ent[2:4] = (0x07c0).to_bytes(2, "little")
    ent[6:8] = sector_count.to_bytes(2, "little")
    ent[8:12] = boot_lba.to_bytes(4, "little")
    buf[cat + 32:cat + 64] = ent

    buf[boot_lba * 2048:boot_lba * 2048 + len(boot_image)] = boot_image
    for lba, sector_bytes in (data_sectors or {}).items():
        buf[lba * 2048:(lba + 1) * 2048] = sector_bytes[:2048].ljust(2048, b"\x00")
    return bytes(buf)


def make_data_iso(data_sectors, minimum_sectors=32):
    """Build a minimal ISO-9660 data disc image (2048-byte sectors)."""
    highest_lba = max([minimum_sectors, *(k + 1 for k in (data_sectors or {}))])
    buf = bytearray(highest_lba * 2048)

    def put_both32(off, val):
        buf[16 * 2048 + off:16 * 2048 + off + 4] = val.to_bytes(4, "little")
        buf[16 * 2048 + off + 4:16 * 2048 + off + 8] = val.to_bytes(4, "big")

    def put_both16(off, val):
        buf[16 * 2048 + off:16 * 2048 + off + 2] = val.to_bytes(2, "little")
        buf[16 * 2048 + off + 2:16 * 2048 + off + 4] = val.to_bytes(2, "big")

    pvd = 16 * 2048
    buf[pvd:pvd + 7] = b"\x01CD001\x01"
    buf[pvd + 40:pvd + 72] = b"FESCDDATA".ljust(32, b" ")
    put_both32(80, highest_lba)
    put_both16(120, 1)
    put_both16(124, 1)
    put_both16(128, 2048)
    buf[17 * 2048:17 * 2048 + 7] = b"\xffCD001\x01"
    for lba, sector_bytes in (data_sectors or {}).items():
        buf[lba * 2048:(lba + 1) * 2048] = sector_bytes[:2048].ljust(2048, b"\x00")
    return bytes(buf)


def make_atapi_cue_bin(directory, stem, data_lba21, audio_sectors=CD_AUDIO_SECTORS, freq_hz=CD_AUDIO_FREQ_HZ, amplitude=16000):
    """Build a 2-track MODE1/2352 + AUDIO .cue/.bin disc image."""
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=True)
    bin_path = directory / f"{stem}.bin"
    cue_path = directory / f"{stem}.cue"
    iso = make_data_iso({21: data_lba21}, minimum_sectors=32)
    sync = b"\x00" + b"\xff" * 10 + b"\x00"

    def bcd(x):
        return ((x // 10) << 4) | (x % 10)

    with bin_path.open("wb") as out:
        for lba in range(len(iso) // 2048):
            abs_lba = lba + 150
            m, rem = divmod(abs_lba, 75 * 60)
            s, f = divmod(rem, 75)
            header = bytes((bcd(m), bcd(s), bcd(f), 0x01))
            out.write(sync + header + iso[lba * 2048:(lba + 1) * 2048] + bytes(288))
        total_frames = audio_sectors * 588
        phase_step = 2.0 * math.pi * freq_hz / 44100.0
        sector = bytearray(2352)
        frame_idx = 0
        while frame_idx < total_frames:
            for pos in range(588):
                sample = int(amplitude * math.sin((frame_idx + pos) * phase_step))
                struct.pack_into("<hh", sector, pos * 4, sample, sample)
            out.write(sector)
            frame_idx += 588
    cue_path.write_text(
        f'FILE "{bin_path.name}" BINARY\n'
        "  TRACK 01 MODE1/2352\n"
        "    INDEX 01 00:00:00\n"
        "  TRACK 02 AUDIO\n"
        "    INDEX 01 00:00:32\n"
    )
    return cue_path


MARKER_WORDS = (
    "apple", "baker", "chair", "delta", "frost", "house", "north", "pearl",
    "stone", "tiger", "cedar", "coral", "field", "green", "honey", "light",
    "shore", "train", "bread", "crown", "earth", "flash", "glass", "heart",
    "shell", "sound", "spark", "table", "track", "truck", "watch", "wheel",
)


def numeric_marker():
    """Return a fresh 3-word lowercase persistence marker verified for VGA 8x16 OCR."""
    return " ".join(secrets.choice(MARKER_WORDS) for _ in range(3))


def marker_visible(frame, marker):
    """Match a standalone marker line, falling back to 2x dark-on-light OCR for VGA glyphs."""
    def has_line(text):
        return marker in {" ".join(line.split()) for line in text.splitlines()}

    if has_line(tesseract(frame, 11)):
        return True
    for psm in (6, 11):
        if has_line(read_region(frame, MARKER_OCR_FILTER, psm)):
            return True
    return False


class Smoke:
    def __init__(self, args, receipt):
        self.args, self.receipt = args, receipt
        self.host = Host(args.api, args.fogcast, args.out)
        self.package = args.package.stem
        self.session = ""
        self.launched = False
        self.run_id = secrets.token_hex(6)
        self.generation = 0
        self.native = False

    def record(self, check, evidence):
        self.receipt["checks"][check] = evidence
        print(check, evidence, flush=True)

    def cli(self, *args):
        rc, value, output = self.host.cli(*args)
        require(rc == 0, f"{args[0]} failed: {output[:400]}")
        return value

    def entry(self, name, label=None):
        label = label or name
        digest, cylinders = DISKS[name]
        disk = self.cli("core-hard-disk-install", str((self.args.drives / f"{name}.img").resolve(strict=True)))
        require(disk.get("media_id") == digest, f"imported {name} differs from its pinned SHA-256")
        entry = self.cli("core-entry", f"D25 pc386 HIL {label} {self.run_id}", self.package, "hard-disk", digest)
        game = entry["game_id"]
        geometry = f"{cylinders}/16/63"
        self.cli("core-disk-geometry", game, self.package, digest, geometry)
        self.record(f"{label}_disk", {"game_id": game, "sha256": digest, "geometry": geometry})
        return game

    def keys(self, *tokens):
        for token in tokens:
            reply = self.host.tap(self.session, token)
            require(reply.get("ok") is True, f"HID {token} was not acknowledged: {reply}")
            time.sleep(0.15)

    def command(self, command, *, timestamp=False):
        tokens = [DOS_KEYS.get(char, char) for char in command]
        if not timestamp:
            self.keys(*tokens, "enter")
            time.sleep(0.5)
            return None
        self.keys(*tokens)
        enter_time = time.monotonic()
        self.keys("enter")
        time.sleep(0.5)
        return enter_time

    def dos_command(self, command, *, timestamp=False):
        # Clear pending FreeCOM input after boot. Quake's console must use
        # command() directly: Escape closes the console there.
        self.keys("escape")
        return self.command(command, timestamp=True) if timestamp else self.command(command)

    def frame(self, name):
        path = self.args.out / f"{name}.png"
        require(grab(self.args.video, path), f"HDMI capture failed: {name}")
        return path

    def wait_for(self, name, read, seconds, *, timestamp=False):
        deadline = time.monotonic() + seconds
        attempt = 0
        while time.monotonic() < deadline:
            attempt += 1
            frame = self.frame(f"{name}-{attempt:02d}")
            captured_by = time.monotonic()
            result = read(frame)
            if result:
                if timestamp:
                    result["captured_by_monotonic"] = captured_by
                return {**result, "frame": frame.name}
            if time.monotonic() >= deadline:
                break
            time.sleep(0.1 if timestamp else 3)
        raise RuntimeError(f"HDMI evidence timed out: {name}")

    def wait_for_dos(self, name, drive="c", timeout=90):
        menu_frames = 0

        def dos(frame):
            nonlocal menu_frames
            raw = tesseract(frame, 11)
            if re.search(r"(?:error (?:reading|writing) to drive|sector not found)", raw, re.I) and re.search(
                    r"(?:abort|ignore|retry)", raw, re.I):
                raise RuntimeError(f"FreeDOS displayed a disk I/O error in {frame.name}")
            text = freedos_boot_reading(frame, raw, drive=drive)
            if freedos_visible(text, drive=drive):
                live = self.host.req("/api/v1/session")
                return {"session": live.get("id", ""), "generation": (live.get("core_package") or {}).get("generation", 0)}
            boot_started = any(
                pattern.search(sample)
                for sample in (raw, text)
                for pattern in (_FREECOM, _HIMEMX)
            )
            if (not name.startswith("quake") and
                    not boot_started and
                    re.search(r"Select from Menu", raw, re.I) and
                    re.search(r"Games:\s*DOS in conventional memory", raw, re.I)):
                menu_frames += 1
                if menu_frames == 2:
                    self.keys("1")
                    self.record(name + "_selected_game_profile", {"frame": frame.name, "key": "1"})
            else:
                menu_frames = 0
            return None

        result = self.wait_for(name, dos, timeout)
        self.record(name, result)
        return result

    def boot(self, game, name, *, drive="c"):
        self.launched = True
        response = self.host.req("/api/v1/session/launch", {"game_id": game, "target": "de25"}, timeout=180)
        require(response.get("state") == "active", f"launch failed: {response}")
        live = self.host.req("/api/v1/session")
        core = live.get("core_package") or {}
        generation = core.get("generation", 0)
        require(live.get("state") == "active" and live.get("game_id") == game and
                live.get("target_id") == self.args.target_id and core.get("package_id") == self.package
                and type(generation) is int and generation > self.generation,
                f"expected a new generation of the requested pc386 entry: {live}")
        self.generation = generation
        self.session = self.host.input_session()
        require(self.session, "pc386 HID session unavailable")
        self.wait_for_dos(name, drive=drive)

    def stop(self, name):
        deadline = time.monotonic() + 90
        reply = self.host.req("/api/v1/session/stop", {"target": "de25"}, timeout=90)
        live = self.host.req("/api/v1/session")
        require(not reply.get("error") and not live.get("error"),
                f"pc386 failed to stop: {reply}, {live}")
        while live.get("state") != "idle":
            require(time.monotonic() < deadline, f"pc386 failed to stop: {reply}, {live}")
            time.sleep(0.1)
            live = self.host.req("/api/v1/session")
            require(not live.get("error"), f"pc386 failed to stop: {reply}, {live}")
        self.launched = False
        self.record(name, {"state": live["state"]})

    def readers(self, name):
        reply = subprocess.run([self.args.kssh, self.args.kit, READERS], text=True,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True, timeout=15)
        (self.args.out / f"{name}-readers.txt").write_text(reply.stdout)
        return reply.stdout

    def start_capture(self, name):
        value = self.cli("recording", "start")
        capture = value.get("capture_id", "")
        require(value.get("state") == "recording" and re.fullmatch(r"[a-f0-9]{64}", capture),
                f"FogCast did not start native capture: {value}")
        # Allow the exec child to map, seal, close its descriptor and connect.
        time.sleep(2)
        reader = capture_views(self.readers(name))
        self.record(name, {"capture_id": capture, "generation": self.generation, **reader})
        return capture

    def stop_capture(self, name, capture, *, require_audible=True):
        stopped = self.cli("recording", "stop", capture)
        require(stopped.get("capture_id") == capture, "recording Stop selected another capture")
        deadline = time.monotonic() + 120
        while True:
            result = self.cli("recording", "status", capture)
            require(result.get("capture_id") == capture and result.get("state") in
                    {"recording", "stopping", "encoding", "complete"}, f"unexpected recording state: {result}")
            if result["state"] == "complete":
                break
            require(time.monotonic() < deadline, "native recording did not publish")
            time.sleep(1)
        filename = f"pc386-{capture}.mkv"
        require(result.get("filename") == filename, f"invalid published clip: {result}")
        require(not self.readers(name + "-stopped").strip(), "reader still holds mappings after recording Stop")
        path = self.args.recordings / filename
        with path.open("rb") as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        probe = json.loads(subprocess.check_output(
            ["ffprobe", "-v", "error", "-count_frames", "-show_streams", "-of", "json", str(path)], timeout=25))
        video, audio = probe["streams"]
        require(video.get("codec_name") == "ffv1" and (video.get("width"), video.get("height")) == (320, 400)
                and int(video.get("nb_read_frames", 0)) > 100, f"invalid captured video: {video}")
        require(audio.get("codec_name") == "pcm_s16le" and audio.get("sample_rate") == "48000"
                and audio.get("channels") == 1, f"invalid captured audio: {audio}")
        wave = self.args.out / f"{name}-native.wav"
        # The HDMI levels helper takes stereo. Duplicate the already verified
        # mono track without applying FFmpeg's automatic channel gain.
        subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-y", "-i", str(path), "-map", "0:a:0",
                        "-af", "pan=stereo|c0=c0|c1=c0", str(wave)],
                       stdin=subprocess.DEVNULL, check=True, timeout=20)
        audio_ok, note = judge_audio(audio_windows(wave), {"min_rms": NATIVE_AUDIO_MIN_RMS})
        if require_audible:
            require(audio_ok, f"native PCM was silent: {note}")
        self.record(name + "_published", {"filename": filename, "sha256": digest, "audio": note,
                    "frames": int(video["nb_read_frames"]), "width": 320, "height": 400, "sample_rate": 48000,
                    "strict_fogcast_completion": True})
        return wave

    def doom(self, name, native=False):
        self.dos_command("cd doom")
        self.dos_command("copy default.cfg gm.cfg")
        for line in DOOM_GM_CFG_OVERRIDES:
            self.dos_command(f"echo {line} >> gm.cfg")
        self.dos_command("doom -config gm.cfg")
        time.sleep(20)
        self.frame(f"{name}-title")
        for _ in range(4):
            self.keys("enter")
            time.sleep(1)
        time.sleep(5)
        before = self.frame(f"{name}-e1m1-before")
        hud = read_region(before, doom_hud_crop_filter(before), 7)
        (self.args.out / f"{name}-e1m1-ocr.txt").write_text(hud)
        require(re.search(r"\bhealth\b", hud, re.I), "Doom gameplay HUD not detected")

        # Start capture after gameplay is visible. Fire in the level so
        # title music and menu sound effects cannot satisfy this check.
        capture = self.start_capture(name + "_native") if native else None
        if getattr(self.args, "no_hdmi_audio", False):
            self.keys("up", "up", "up", "left", "left", "leftctrl", "leftctrl")
            after = self.frame(f"{name}-e1m1-after")
            delta = frame_delta(rgb(before), rgb(after))
            require(delta is not None and delta >= 0.008, f"Doom movement not visible: {delta}")
            audio_note = "skipped_network_capture"
        else:
            audio_out = self.args.out if name == "doom" else self.args.out / f"{name}-audio"
            audio_out.mkdir(exist_ok=True)
            recorder = AudioRecorder(audio_out, self.args.kit)
            recorder.start()
            try:
                self.keys("up", "up", "up", "left", "left", "leftctrl", "leftctrl")
                after = self.frame(f"{name}-e1m1-after")
            finally:
                recorder.stop()
            delta = frame_delta(rgb(before), rgb(after))
            require(delta is not None and delta >= 0.008, f"Doom movement not visible: {delta}")
            audio_ok, audio_note = judge_audio(audio_windows(recorder.path), {"min_rms": HDMI_AUDIO_MIN_RMS})
            require(audio_ok, f"Doom HDMI audio not detected: {audio_note}")
        self.record(name + "_e1m1", {"before": before.name, "after": after.name,
                    "frame_delta": delta, "audio": audio_note, "native_capture_running": native,
                    "midi_music": "general_midi_330h"})
        if native:
            self.stop_capture(name + "_native", capture)
            self.keys("right", "right", "up")
            running = self.host.req("/api/v1/session")
            require(running.get("state") == "active" and
                    (running.get("core_package") or {}).get("generation") == self.generation,
                    "recording Stop changed the running core")
            responsive = self.frame(f"{name}-e1m1-after-recording-stop")
            motion = frame_delta(rgb(after), rgb(responsive))
            require(motion is not None and motion >= 0.008, "HDMI stopped responding after recording Stop")
            self.record(name + "_hdmi_after_recording_stop", {"frame": responsive.name, "frame_delta": motion})

    def sample_quake_audio(self, prefix, delay):
        if getattr(self.args, "no_hdmi_audio", False):
            require(getattr(self, "native", False),
                    "Quake audio comparison without physical HDMI capture requires fes.capture.pc386-native")
            time.sleep(delay)
            capture = self.start_capture(f"{prefix}_native")
            stopped = False
            try:
                before = self.frame(f"{prefix}-demo-before")
                time.sleep(4)
                mid = self.frame(f"{prefix}-demo-mid")
                time.sleep(4)
                after = self.frame(f"{prefix}-demo-after")
                wav_path = self.stop_capture(f"{prefix}_native", capture, require_audible=False)
                stopped = True
            finally:
                if not stopped:
                    try:
                        self.cli("recording", "stop", capture)
                    except Exception:
                        pass
            min_rms = NATIVE_AUDIO_MIN_RMS
            audio_source = "pc386-native"
        else:
            # The sample opens during the demo, well before its completion on
            # both the control and the sound-on runs. Each arm owns a fresh WAV.
            time.sleep(delay)
            audio_dir = self.args.out / prefix
            audio_dir.mkdir()
            recorder = AudioRecorder(audio_dir, self.args.kit)
            recorder.start()
            try:
                before = self.frame(f"{prefix}-demo-before")
                time.sleep(4)
                mid = self.frame(f"{prefix}-demo-mid")
                time.sleep(4)
                after = self.frame(f"{prefix}-demo-after")
            finally:
                recorder.stop()
            wav_path = recorder.path
            min_rms = HDMI_AUDIO_MIN_RMS
            audio_source = "hdmi"
        before_rgb, mid_rgb, after_rgb = rgb(before), rgb(mid), rgb(after)
        movement = frame_delta(before_rgb, after_rgb, threshold=QUAKE_MOTION_RGB_THRESHOLD)
        mid_movement = frame_delta(mid_rgb, after_rgb, threshold=QUAKE_MOTION_RGB_THRESHOLD)
        require(movement is not None and mid_movement is not None
                and movement >= QUAKE_MOTION_MIN_DELTA and mid_movement >= QUAKE_MOTION_MIN_DELTA,
                "Quake demo frames did not change")
        windows = audio_windows(wav_path)
        require(len(windows) >= 60, "Quake audio sample too short")
        loud = sum(rms >= min_rms for rms, _ in windows)
        self.record(f"{prefix}_audio", {"wav": str(wav_path.relative_to(self.args.out)),
                    "audio_source": audio_source,
                    "windows": len(windows), "loud_windows": loud,
                    "frame_delta": movement, "mid_frame_delta": mid_movement})
        return loud

    def wait_for_quake_record(self, image, core, game):
        deadline = time.monotonic() + QUAKE_RECORD_TIMEOUT_SECONDS
        while True:
            try:
                return benchmark.saved_logs(image, DISKS["bench"][0], core, game, kit=self.args.kit)
            except (subprocess.CalledProcessError, ValueError):
                if time.monotonic() >= deadline:
                    raise
                time.sleep(QUAKE_RECORD_RETRY_SECONDS)

    def read_saved_quake_qconsole(self, game):
        core = "fes.pcp5" if self.receipt["model"] == "pcp5" else "fes.pc386"
        image = self.args.drives / "bench.img"
        deadline = time.monotonic() + QUAKE_RECORD_TIMEOUT_SECONDS
        while True:
            try:
                with tempfile.TemporaryDirectory() as tmp:
                    saved = Path(tmp) / "saved.img"
                    delta = benchmark.saved_disk(image, DISKS["bench"][0], core, game, saved, kit=self.args.kit)
                    raw = benchmark.file_from_disk(saved, "ID1/QCONSOLE.LOG")
                break
            except (subprocess.CalledProcessError, ValueError):
                if time.monotonic() >= deadline:
                    raise
                time.sleep(QUAKE_RECORD_RETRY_SECONDS)
        (self.args.out / "quake-qconsole.log").write_bytes(raw)
        log = raw.decode("latin-1").replace("\r", "")
        score = timedemo_result(log)
        require(score and len(SCORE.findall(log)) == 1 and "Playing demo from demo1.dem." in log,
                "saved Quake log lacks a unique completed demo1 and its queried video mode")
        return {**score, "log_sha256": benchmark.digest(raw), "delta_sha256": delta}

    def record_quake_arm(self, prefix, game, command, wall_upper, loud, sound_on, clock_start, clock_end,
                         console_timing):
        core = "fes.pcp5" if self.receipt["model"] == "pcp5" else "fes.pc386"
        logs, delta = self.wait_for_quake_record(self.args.drives / "bench.img", core, game)
        raw, first_clock, last_clock = logs
        for suffix, data in (("clock-a", first_clock), ("clock-b", last_clock)):
            (self.args.out / f"{prefix}-{suffix}.log").write_bytes(data)
        (self.args.out / f"{prefix}-qconsole.log").write_bytes(raw)
        log = raw.decode("latin-1").replace("\r", "")
        score = timedemo_result(log)
        require(score and len(SCORE.findall(log)) == 1 and "Playing demo from demo1.dem." in log,
                "saved Quake log lacks a unique completed demo1 and its queried video mode")
        require(score["seconds"] <= wall_upper + 1, "guest demo lasted longer than host launch-to-result")
        extra = {}
        if console_timing:
            require(bound_console_demo(log), "saved log did not bind the full-screen timedemo to the ready console")
            extra["host_timedemo_upper_seconds"] = wall_upper
            extra["guest_console_command"] = benchmark.CONSOLE_DEMO
        else:
            extra["host_launch_to_result_upper_bound_seconds"] = wall_upper
        audio_kind = "native PCM" if getattr(self.args, "no_hdmi_audio", False) else "HDMI"
        if sound_on:
            extra["soundinfo"] = benchmark.sound_info(log)
            require(loud >= QUAKE_SOUND_MIN_LOUD_WINDOWS,
                    f"Quake sound enabled but no sustained {audio_kind} game audio was recorded")
        else:
            require(loud <= QUAKE_NOSOUND_MAX_LOUD_WINDOWS, f"Quake -nosound control produced {audio_kind} audio")
        self.record(f"{prefix}_demo1", {**score, **extra, "command": command, "game_id": game, "loud_windows": loud,
                    "log_sha256": benchmark.digest(raw), "delta_sha256": delta,
                    "clock_calibration": benchmark.clock_calibration(first_clock, last_clock, clock_end - clock_start)})

    def quake(self, arm=None, trial=""):
        prefix = f"quake_{arm}{trial}" if arm else "quake"
        game = self.entry("bench", prefix if arm else None)
        self.boot(game, f"{prefix}_freedos")
        self.dos_command("cd marks")
        self.dos_command("cd quakes")
        # The pinned fixture reaches Quake without SB16 high-DMA configured.
        # Give it the documented channel 5 setting used for 16-bit audio.
        self.dos_command(benchmark.SB16_BLASTER_COMMAND)
        command = QUAKE_SOUND_ON if arm == "sound_on" else QUAKE_COMMAND
        if arm:
            clock_start = self.dos_command("time /t > clocka.log", timestamp=True)
        console_timing = bool(arm) and (self.args.console_timing or self.receipt["model"] == "pcp5")
        if console_timing:
            # Load the unmodified engine and establish an active local server
            # before starting the independent host timer at the Enter key.
            command = command.removesuffix(" +timedemo demo1") + " +map start +toggleconsole +echo benchready"
            self.dos_command(command)
            def ready(frame):
                text = tesseract(frame, 6).lower()
                return {"ready": True} if quake_console_ready(text) else None
            self.record(f"{prefix}_ready", self.wait_for(f"{prefix}-ready", ready, 90))
            # DOS Quake leaves a manually opened console covering the game
            # unless it is closed before playdemo starts.
            launch_time = self.command(benchmark.CONSOLE_DEMO, timestamp=True)
        elif arm:
            launch_time = self.dos_command(command, timestamp=True)
        else:
            self.dos_command(command)
        if arm:
            loud = self.sample_quake_audio(prefix, 4 if console_timing else 16)
        else:
            time.sleep(95)

        completion = self.wait_for(f"{prefix}-console", ScreenSettle(), 210 + QUAKE_SETTLE_SECONDS,
                                   timestamp=console_timing)
        self.record(f"{prefix}_console", completion)
        if arm:
            wall_upper = completion["settled_from_monotonic"] - launch_time
        if arm == "sound_on":
            self.command("soundinfo")
        self.command("vid_describecurrentmode")
        self.command("quit")
        # DOS Quake shows a confirmation menu when a demo has been playing.
        self.keys("y")

        def dos_prompt(frame):
            # Quake exits to a red credits screen with a low-contrast
            # black DOS prompt just below the credits. Isolate that row.
            for psm in (7, 8):
                for video_filter in dos_prompt_crop_filters(frame):
                    if quake_dos_prompt_visible(read_region(frame, video_filter, psm)):
                        return {"prompt": "C:\\MARKS\\QUAKES>"}
            return None

        self.record(f"{prefix}_return_to_dos", self.wait_for(f"{prefix}-return-to-dos", dos_prompt, 35))
        if arm:
            clock_end = self.dos_command("time /t > clockb.log", timestamp=True)
            self.stop(f"{prefix}_stop")
            self.record_quake_arm(prefix, game, command, wall_upper, loud, arm == "sound_on", clock_start,
                                  clock_end, console_timing)
            return
        self.dos_command("cls")
        self.dos_command(r"type id1\qconsole.log")

        def read(frame):
            text = tesseract(frame, 6)
            (self.args.out / "quake-qconsole-ocr.txt").write_text(text)
            return timedemo_result(text)

        try:
            score = self.wait_for("quake-demo1", read, 15)
            self.stop("quake_stop")
        except RuntimeError:
            # Slashed-0 glyphs in FES Super VGA BIOS can confuse HDMI OCR on
            # "320 x 200" or fractional seconds; fall back to the exact guest
            # ID1/QCONSOLE.LOG from the stopped ATA delta with the same strict check.
            self.stop("quake_stop")
            score = self.read_saved_quake_qconsole(game)
        self.record("quake_demo1", {**score, "command": QUAKE_COMMAND})

    def wait_ocr(self, name, pattern, timeout=20):
        regex = re.compile(pattern, re.I | re.M)

        def check(frame):
            if regex.search(tesseract(frame, 11)):
                return {"matched": pattern}
            for psm in (11, 6):
                if regex.search(read_region(frame, MARKER_OCR_FILTER, psm)):
                    return {"matched": pattern}
            return None

        evidence = self.wait_for(name, check, timeout)
        self.record(name, evidence)
        return evidence

    def _ensure_boot_floppy(self):
        # A native family's tree, when the nightly kit worker names one.
        repo_root = Path(os.environ.get("FES_NIGHTLY_CORE_TREE", Path(__file__).resolve().parents[1]))
        boot_src = repo_root / "sources/misteross/build/sim/fes-pc386/freedos-floppy.img"
        if not boot_src.is_file():
            subprocess.run([sys.executable, str(repo_root / "sources/misteross/scripts/build_pc386_freedos_image.py"),
                            "--profile", "floppy-boot", "--download"],
                           check=True, cwd=repo_root / "sources/misteross", timeout=300)
        return boot_src

    def _build_floppy_fixtures(self):
        floppy_dir = self.args.out / "floppies"
        stage_dir = floppy_dir / "stage"
        floppy_dir.mkdir(parents=True, exist_ok=True)
        stage_dir.mkdir(parents=True, exist_ok=True)
        mtools_env = dict(os.environ, MTOOLS_SKIP_CHECK="1", MTOOLSRC="/dev/null", TZ="UTC")

        def make_floppy(filename, size_kb, label, files):
            path = floppy_dir / filename
            path.write_bytes(bytes(size_kb * 1024))
            subprocess.run(["mformat", "-i", str(path), "-f", str(size_kb), "-v", label, "::"],
                           check=True, env=mtools_env, capture_output=True, text=True, timeout=20)
            for dest_name, content in files.items():
                staged = stage_dir / dest_name
                staged.write_bytes(content)
                subprocess.run(["mcopy", "-m", "-i", str(path), str(staged), "::" + dest_name],
                               check=True, env=mtools_env, capture_output=True, text=True, timeout=20)
            installed = self.cli("core-media-install", str(path))
            media_id = installed.get("media_id", "")
            require(re.fullmatch(r"[0-9a-f]{64}", media_id) is not None,
                    f"core-media-install returned invalid media_id for {filename}: {installed}")
            return {"path": str(path), "media_id": media_id}

        boot_src = self._ensure_boot_floppy()
        boot_dst = floppy_dir / "boot-1440.img"
        shutil.copyfile(boot_src, boot_dst)
        boot_installed = self.cli("core-media-install", str(boot_dst))
        boot_id = boot_installed.get("media_id", "")
        require(re.fullmatch(r"[0-9a-f]{64}", boot_id) is not None, f"invalid boot floppy media_id: {boot_installed}")

        # 15-byte COM: xor ax,ax; mov ds,ax; mov word [0472h],0; jmp ffff:0000
        reboot_com = b"\x31\xc0\x8e\xd8\xc7\x06\x72\x04\x00\x00\xea\x00\x00\xff\xff"
        # mformat's default boot sector keeps 0x55AA for FreeDOS getbpb() while
        # chain-booting hard disk 0x80 on reboot.
        fixtures = {
            "boot": {"path": str(boot_dst), "media_id": boot_id},
            "a_noboot": make_floppy("a-1440-noboot.img", 1440, "DISK1",
                                    {"HELLO.TXT": b"hello a1440\r\n", "REBOOT.COM": reboot_com}),
            "a_720": make_floppy("a-720.img", 720, "DISK2",
                                 {"D720.TXT": b"floppy 720k ok\r\n", "SEVEN.TXT": b"floppy 720k ok\r\n"}),
            "a_wp": make_floppy("a-1440-wp.img", 1440, "WPDISK", {"WP.TXT": b"write protected\r\n"}),
            "b_1200": make_floppy("b-1200.img", 1200, "B1200",
                                  {"B12.TXT": b"drive b 1200\r\n", "BHIGH.TXT": b"drive b 1200\r\n"}),
            "b_360": make_floppy("b-360.img", 360, "B360",
                                 {"B360.TXT": b"drive b 360\r\n", "BLOW.TXT": b"drive b 360\r\n"}),
        }
        self.record("floppy_fixtures", fixtures)
        return fixtures

    def _build_cd_fixtures(self):
        cd_dir = self.args.out / "cdrom"
        stage_dir = cd_dir / "stage"
        cd_dir.mkdir(parents=True, exist_ok=True)
        stage_dir.mkdir(parents=True, exist_ok=True)
        mtools_env = dict(os.environ, MTOOLS_SKIP_CHECK="1", MTOOLSRC="/dev/null", TZ="UTC")

        def install_cd(path):
            installed = self.cli("core-cd-install", str(path))
            media_id = installed.get("media_id", "")
            require(re.fullmatch(r"[0-9a-f]{64}", media_id) is not None,
                    f"core-cd-install returned invalid media_id for {path.name}: {installed}")
            return {"path": str(path), "media_id": media_id}

        boot_src = self._ensure_boot_floppy()
        boot_iso = cd_dir / "boot-fd144.iso"
        boot_iso.write_bytes(make_eltorito_iso(boot_src.read_bytes(), media_type=2))

        markers = []
        while len(markers) < 3:
            marker = numeric_marker()
            if marker not in markers:
                markers.append(marker)
        marker1, marker2, copied_marker = markers

        disc1_iso = cd_dir / "disc1-data.iso"
        disc1_iso.write_bytes(make_data_iso({21: (marker1 + "\r\n$").encode("ascii")}))
        disc2_cue = make_atapi_cue_bin(cd_dir, "disc2-mixed", (marker2 + "\r\n$").encode("ascii"))

        probe_floppy = cd_dir / "atapi-probe.img"
        probe_floppy.write_bytes(bytes(1440 * 1024))
        subprocess.run(["mformat", "-i", str(probe_floppy), "-f", "1440", "-v", "ATAPI", "::"],
                       check=True, env=mtools_env, capture_output=True, text=True, timeout=20)
        for dest_name, content in (("ATAPITST.COM", ATAPI_SMOKE_COM),
                                   ("COPIED.TXT", (copied_marker + "\r\n").encode("ascii"))):
            staged = stage_dir / dest_name
            staged.write_bytes(content)
            subprocess.run(["mcopy", "-m", "-i", str(probe_floppy), str(staged), "::" + dest_name],
                           check=True, env=mtools_env, capture_output=True, text=True, timeout=20)
        probe_installed = self.cli("core-media-install", str(probe_floppy))
        probe_id = probe_installed.get("media_id", "")
        require(re.fullmatch(r"[0-9a-f]{64}", probe_id) is not None,
                f"core-media-install returned invalid media_id for atapi-probe.img: {probe_installed}")

        fixtures = {
            "boot_iso": install_cd(boot_iso),
            "disc1_iso": {**install_cd(disc1_iso), "marker": marker1},
            "disc2_cue": {**install_cd(disc2_cue), "marker": marker2},
            "probe_floppy": {"path": str(probe_floppy), "media_id": probe_id, "marker": copied_marker},
        }
        self.record("cd_fixtures", fixtures)
        return fixtures

    def wait_marker(self, name, marker, timeout=20):
        def check(frame):
            return {"value": marker} if marker_visible(frame, marker) else None
        evidence = self.wait_for(name, check, timeout)
        self.record(name, evidence)
        return evidence

    def cd_boot_smoke(self, boot_cd_media_id):
        entry = self.cli("core-entry", f"D25 pc386 HIL cd-boot {self.run_id}",
                         self.package, "cd", boot_cd_media_id)
        game = entry["game_id"]
        self.record("cd_boot_entry", {"game_id": game, "media_id": boot_cd_media_id})
        self.boot(game, "cd_boot", drive="a")
        self.dos_command("dir")
        self.wait_ocr("cd_boot_dir", r"\bFDB[O08]{2}T\b")
        self.stop("cd_boot_stop")

    def cd_live_smoke(self, game, fixtures, native=False):
        self.cli("insert-floppy", "A", game, fixtures["probe_floppy"]["media_id"])
        self.dos_command("cls")
        self.dos_command("copy /y a:\\atapitst.com c:\\atapitst.com")
        # FreeCOM prints "source =>> destination" before it copies any data, and
        # deletes the destination if the copy fails. So test for the file, and
        # print a marker that is only in COPIED.TXT, never in a typed command.
        self.dos_command("if exist c:\\atapitst.com type a:\\copied.txt")
        self.wait_marker("cd_probe_copied", fixtures["probe_floppy"]["marker"])
        self.cli("eject-floppy", "A")

        self.cli("insert-cd", game, fixtures["disc1_iso"]["media_id"])
        self.dos_command("cls")
        self.dos_command("c:\\atapitst i")
        self.wait_marker("cd_inquiry", "atapi inquiry ok")
        self.dos_command("c:\\atapitst u")
        self.wait_marker("cd_insert_attention", "atapi attention ok")
        self.dos_command("c:\\atapitst r")
        self.wait_marker("cd_iso_read", fixtures["disc1_iso"]["marker"])

        self.cli("insert-cd", game, fixtures["disc2_cue"]["media_id"])
        self.dos_command("cls")
        self.dos_command("c:\\atapitst u")
        self.wait_marker("cd_swap_attention", "atapi attention ok")
        self.dos_command("c:\\atapitst r")
        self.wait_marker("cd_cue_read", fixtures["disc2_cue"]["marker"])

        self.dos_command("cls")
        no_hdmi_audio = getattr(self.args, "no_hdmi_audio", False)
        if no_hdmi_audio:
            require(native, "CD-DA audio check without physical HDMI capture requires fes.capture.pc386-native")
            self.dos_command("c:\\atapitst p")
            self.wait_marker("cd_cdda_play", "atapi play ok")
            # pc386_native_capture_reader fixes --video-size 320 400; capture in Mode 13h.
            self.dos_command("c:\\atapitst g")
            time.sleep(0.5)
            capture = None
            stopped = False
            try:
                capture = self.start_capture("cd_cdda_native")
                time.sleep(5)
                wav_path = self.stop_capture("cd_cdda_native", capture, require_audible=True)
                stopped = True
            finally:
                if capture is not None and not stopped:
                    try:
                        self.cli("recording", "stop", capture)
                    except Exception:
                        pass
                self.dos_command("c:\\atapitst t")
                time.sleep(0.5)
            self.dos_command("c:\\atapitst s")
            self.wait_marker("cd_cdda_stop", "atapi stop ok")
            audio_source = "pc386-native"
            audio_ok, audio_note = judge_audio(
                audio_windows(wav_path), {"min_rms": NATIVE_AUDIO_MIN_RMS, "tone_hz": CD_AUDIO_FREQ_HZ})
            require(audio_ok, f"CD-DA native audio tone not detected: {audio_note}")
        else:
            audio_dir = self.args.out / "cd-cdda-audio"
            audio_dir.mkdir(exist_ok=True)
            recorder = AudioRecorder(audio_dir, self.args.kit)
            recorder.start()
            try:
                self.dos_command("c:\\atapitst p")
                self.wait_marker("cd_cdda_play", "atapi play ok")
                time.sleep(5)
                self.dos_command("c:\\atapitst s")
                self.wait_marker("cd_cdda_stop", "atapi stop ok")
            finally:
                recorder.stop()
            audio_source = "hdmi"
            audio_ok, audio_note = judge_audio(
                audio_windows(recorder.path), {"min_rms": HDMI_AUDIO_MIN_RMS, "tone_hz": CD_AUDIO_FREQ_HZ})
            require(audio_ok, f"CD-DA HDMI audio not detected: {audio_note}")
        self.record("cd_cdda_audio", {"audio_source": audio_source, "audio": audio_note})

        self.cli("eject-cd")
        self.dos_command("cls")
        self.dos_command("c:\\atapitst e")
        self.wait_marker("cd_eject", "atapi eject ok")

    def floppy_boot_smoke(self, boot_media_id):
        entry = self.cli("core-entry", f"D25 pc386 HIL floppy-boot {self.run_id}",
                         self.package, "floppy", boot_media_id)
        game = entry["game_id"]
        self.record("floppy_boot_entry", {"game_id": game, "media_id": boot_media_id})
        self.boot(game, "floppy_boot_first", drive="a")
        self.dos_command("dir")
        self.wait_ocr("floppy_boot_dir", r"\bFDB[O08]{2}T\b")
        boot_marker = numeric_marker()

        def read_boot_marker(frame):
            return {"value": boot_marker} if marker_visible(frame, boot_marker) else None

        self.dos_command(f"echo {boot_marker} > a:\\persist.txt")
        self.dos_command("type a:\\persist.txt")
        self.record("floppy_boot_before_stop", self.wait_for("floppy-boot-before-stop", read_boot_marker, 20))
        self.stop("floppy_boot_stop")
        self.boot(game, "floppy_boot_relaunch", drive="a")
        self.dos_command("cls")
        self.dos_command("type a:\\persist.txt")
        self.record("floppy_boot_persist", self.wait_for("floppy-boot-persist", read_boot_marker, 20))
        self.stop("floppy_boot_relaunch_stop")

    def clear_wp_prompt(self, timeout=45):
        """Clear every FreeDOS write-protect INT 24h Fail? prompt before sending commands containing 'r'."""
        wp_prompt_re = re.compile(r"(?:error writing|dos area|protection|violation|bort|retry|fail)", re.I)

        def wp_cleared(frame):
            text = tesseract(frame, 11)
            if not wp_prompt_re.search(text):
                return {"cleared": True}
            self.keys("f")
            time.sleep(1.5)
            self.dos_command("cls")
            return None

        self.keys("f")
        time.sleep(1.5)
        self.dos_command("cls")
        self.wait_for("floppy_a_wp_clear", wp_cleared, timeout)

    def floppy_live_smoke(self, game, fixtures):
        a_noboot = fixtures["a_noboot"]["media_id"]
        a_720 = fixtures["a_720"]["media_id"]
        a_wp = fixtures["a_wp"]["media_id"]
        b_1200 = fixtures["b_1200"]["media_id"]
        b_360 = fixtures["b_360"]["media_id"]

        self.cli("insert-floppy", "A", game, a_noboot)
        self.dos_command("dir a:")
        self.wait_ocr("floppy_a_dir", r"\b(?:DISK1|HELLO)\b")
        a_marker = numeric_marker()

        def read_a_marker(frame):
            return {"value": a_marker} if marker_visible(frame, a_marker) else None

        self.dos_command(f"echo {a_marker} > a:\\out.txt")
        self.dos_command("type a:\\out.txt")
        self.record("floppy_a_write", self.wait_for("floppy-a-write", read_a_marker, 20))

        # Reset with non-bootable A: still present; BIOS must fall through to C:.
        self.dos_command("cls")
        self.dos_command("a:\\reboot")
        self.wait_for_dos("floppy_fallback_to_c", drive="c", timeout=90)

        self.cli("insert-floppy", "A", game, a_720)
        self.dos_command("dir a:")
        self.wait_ocr("floppy_a_swap_720", r"\b(?:DISK2|D72[08]|SEVEN)\b")

        self.cli("insert-floppy", "A", game, a_noboot)
        self.dos_command("cls")
        self.dos_command("type a:\\out.txt")
        self.record("floppy_a_swap_persist", self.wait_for("floppy-a-swap-persist", read_a_marker, 20))

        self.cli("insert-floppy", "A", game, a_wp, "write-protected")
        self.dos_command("cls")
        self.dos_command("echo no > a:\\wp.txt")
        self.wait_ocr("floppy_a_wp_error", r"(?:write.?protect|abort)")
        # FreeDOS flush_buffers/flush1 prompts once per dirty buffer/FAT copy;
        # each failed write can trigger an FDC reset + 500ms motor spin-up and
        # FreeDOS INT 24h flushes typeahead before prompting, so wait until
        # "cls" visibly clears the critical-error screen before sending "ver"
        # (which contains "r" = Retry).
        self.clear_wp_prompt()
        self.dos_command("ver")
        self.wait_ocr("floppy_a_wp_abort", r"\bfree\s*co[mn]\b")

        self.cli("insert-floppy", "B", game, b_1200)
        self.dos_command("dir b:")
        self.wait_ocr("floppy_b_1200_dir", r"\b(?:B12[08]{2}|BHIGH)\b")
        b_marker = numeric_marker()

        def read_b_marker(frame):
            return {"value": b_marker} if marker_visible(frame, b_marker) else None

        self.dos_command(f"echo {b_marker} > b:\\bout.txt")
        self.dos_command("type b:\\bout.txt")
        self.record("floppy_b_write", self.wait_for("floppy-b-write", read_b_marker, 20))

        self.cli("insert-floppy", "B", game, b_360)
        self.dos_command("dir b:")
        self.wait_ocr("floppy_b_360_dir", r"\b(?:B36[08]|BLOW)\b")

        self.cli("eject-floppy", "A")
        self.cli("eject-floppy", "B")
        self.record("floppy_live_ejected", {"A": True, "B": True})

    def run(self, model, native=False):
        self.native = native
        installed = self.cli("core-install", str(self.args.package))
        require(installed.get("package_id") == self.package, "installed pc386 package ID mismatch")
        if self.args.quake_pair or model == "pcp5":
            if model == "pcp5" and not self.args.quake_pair:
                cd_fixtures = self._build_cd_fixtures()
                self.cd_boot_smoke(cd_fixtures["boot_iso"]["media_id"])
                cd_game = self.entry("bench", "cdrom")
                self.boot(cd_game, "cdrom_freedos")
                self.cd_live_smoke(cd_game, cd_fixtures, native)
                self.stop("cdrom_stop")
            self.record("quake_fixture", benchmark.fixture_inputs(self.args.drives / "bench.img"))
            self.quake("sound_off")
            self.quake("sound_on")
            if model == "pcp5" and not self.args.quake_pair:
                self.quake("sound_on", "_repeat")
                checks = self.receipt["checks"]
                scores = [checks["quake_sound_on_demo1"], checks["quake_sound_on_repeat_demo1"]]
                # The >= 20 FPS gate is temporarily disabled (Deano, 7 Dec 2026, #38): FPS is recorded,
                # not gated. Each audible run must still complete all 969 frames, and the muted
                # control must stay silent (record_quake_arm).
                completed = benchmark.completed_pair(scores)
                self.record("quake_fps", {"pass": completed, "fps_gated": False, "required_sound_on_runs": 2,
                                          "fps": [row["fps"] for row in scores],
                                          "control_fps": checks["quake_sound_off_demo1"]["fps"],
                                          "target_fps": 20, "met_target": benchmark.met_target(scores)})
                require(completed, "pcp5 requires two independently timed audible sound-on runs of all 969 frames")
            return
        floppies = self._build_floppy_fixtures()
        self.floppy_boot_smoke(floppies["boot"]["media_id"])
        cd_fixtures = self._build_cd_fixtures()
        self.cd_boot_smoke(cd_fixtures["boot_iso"]["media_id"])
        game = self.entry("pmode")
        self.boot(game, "freedos")
        marker = numeric_marker()

        def read_marker(frame):
            return {"value": marker} if marker_visible(frame, marker) else None

        self.dos_command(f"echo {marker} > feshil.txt")
        self.dos_command("type feshil.txt")
        self.record("save_before_stop", self.wait_for("save-before-stop", read_marker, 15))
        self.floppy_live_smoke(game, floppies)
        self.cd_live_smoke(game, cd_fixtures, native)
        self.doom("doom", native)
        abandoned = self.start_capture("live_at_core_stop") if native else None
        self.stop("doom_stop")
        if native:
            require(not self.readers("after-core-stop").strip(), "reader still holds mappings after core Stop")
            require(not (self.args.recordings / f"pc386-{abandoned}.mkv").exists(),
                    "interrupted generation published a recording")
            self.record("capture_retired_by_core_stop", {"capture_id": abandoned, "generation": self.generation})
        self.boot(game, "freedos_relaunch")
        self.dos_command("type feshil.txt")
        self.record("save_relaunch", self.wait_for("save-relaunch", read_marker, 30))
        if native:
            rc, stale, reply = self.host.cli("recording", "status", abandoned)
            require(rc != 0 and not stale.get("filename") and not self.readers("after-relaunch").strip(),
                    f"new generation admitted the old capture or retained its mappings: {reply}")
            self.record("relaunch_rejected_old_capture", {"old_capture_id": abandoned, "generation": self.generation})
            self.doom("doom_relaunch", native)
        self.stop("freedos_stop")
        if model == "486dx":
            self.quake()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--preflight", action="store_true")
    parser.add_argument("--quake-pair", action="store_true",
                        help="measure DOS Quake with and without game audio (diagnostic only, exit 3 on completion)")
    parser.add_argument("--console-timing", action="store_true",
                        help="cross-check fresh Quake console Enter to captured score on a DX control")
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--head", required=True)
    parser.add_argument("--slug", required=True)
    parser.add_argument("--drives", type=Path, required=True)
    parser.add_argument("--api")
    parser.add_argument("--fogcast")
    parser.add_argument("--target-id")
    parser.add_argument("--out", type=Path)
    parser.add_argument("--video", default="/dev/v4l/by-id/fes-ms2109-hil")
    parser.add_argument("--no-hdmi-audio", action="store_true",
                        help="skip HDMI audio capture checks when using network frame capture; use fes.capture.pc386-native PCM audio for Quake when available")
    parser.add_argument("--recordings", type=Path)
    parser.add_argument("--kssh", default="/home/deano/lander-hilq/kits/kssh")
    parser.add_argument("--kit", type=kit_name, default="D25", help="claimed DE25 kit")
    args = parser.parse_args()
    model, native = package_contract(args.package, args.head, args.slug)
    if args.console_timing and not args.quake_pair and model != "pcp5":
        parser.error("--console-timing requires --quake-pair on the DX control")
    if args.quake_pair and model == "486sx":
        parser.error("Quake requires an x87 CPU model")
    if args.preflight:
        preflight(args.drives, model, args.quake_pair or model == "pcp5",
                  require_media_tools=not args.quake_pair)
        if native:
            require(shutil.which("ffprobe"), "native capture requires ffprobe")
        print(f"pinned DE25 {model} fixtures verified")
        return 0
    if not (args.api and args.fogcast and args.out and args.target_id):
        parser.error("execution requires --api, --fogcast, --target-id and --out")
    if native and (not args.recordings or not args.recordings.is_dir()):
        parser.error("native capture requires this run's private FogCast recording directory")
    receipt = {"kit": args.kit, "head": args.head, "package_id": args.package.stem,
               "model": model, "checks": {}, "pass": False}
    if args.quake_pair or model == "pcp5":
        receipt["benchmark_mode"] = "sound_on_complete_runs" if model == "pcp5" and not args.quake_pair else "measurement"
        with args.package.open("rb") as stream:
            receipt["package_sha256"] = hashlib.file_digest(stream, "sha256").hexdigest()
    smoke = Smoke(args, receipt)
    try:
        smoke.run(model, native)
        if args.quake_pair:
            receipt["measurement_completed"] = True
        else:
            receipt["pass"] = True
    except Exception as exc:
        receipt["error"] = str(exc)
        print(f"pc386 HIL failed: {exc}", flush=True)
        if native and smoke.launched:
            try:
                reply = subprocess.run(
                    [args.kssh, args.kit, 'grep -E "/v1/session/recording|pc386-capture-v1|pc386 capture:|operation=capture" '
                     '/run/fogcast/software/supervisor.log | tail -n 50'],
                    text=True, capture_output=True, timeout=15, check=True)
                (args.out / "capture-failure-target.txt").write_text(reply.stdout)
            except (OSError, subprocess.SubprocessError) as error:
                print(f"could not retain capture diagnostics: {error}", flush=True)
        if smoke.launched:
            try:
                reply = subprocess.run(
                    [args.kssh, args.kit,
                     'RT=$(for d in /proc/[0-9]*; do [ "$(cat "$d/comm" 2>/dev/null)" = "mister-runtime" ] '
                     '&& readlink -f "$d/exe" && break; done); '
                     'echo "=== cpu-hdmi-status ==="; '
                     'if [ -n "$RT" ]; then "$RT" cpu-hdmi-status || true; fi; '
                     'echo "=== supervisor tail 60 ==="; '
                     'tail -n 60 /run/fogcast/software/supervisor.log || true'],
                    text=True, capture_output=True, timeout=15, check=True)
                (args.out / "cpu-hdmi-failure-target.txt").write_text(reply.stdout)
            except (OSError, subprocess.SubprocessError) as error:
                print(f"could not retain CPU HDMI diagnostics: {error}", flush=True)
    finally:
        if smoke.launched:
            try:
                smoke.stop("cleanup_stop")
            except Exception as exc:
                receipt["pass"] = False
                receipt.pop("measurement_completed", None)
                receipt["cleanup_error"] = str(exc)
                print(f"pc386 HIL cleanup failed: {exc}", flush=True)
        (args.out / "result.json").write_text(json.dumps(receipt, indent=2) + "\n")
    if receipt.get("measurement_completed"):
        return 3
    return 0 if receipt["pass"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
