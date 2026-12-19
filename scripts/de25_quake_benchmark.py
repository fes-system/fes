"""Read-only fixture and saved-disk measurements for the managed D25 Quake pair."""
import hashlib
from pathlib import Path
import re
import shutil
import struct
import subprocess
import tempfile

CONSOLE_DEMO = "toggleconsole;timedemo demo1"
SB16_BLASTER = "a220 i7 d1 h5 t6"
SB16_BLASTER_COMMAND = f"set blaster={SB16_BLASTER}"
SB16_SOUNDINFO = {"samplebits": 16, "samples": 2048, "speed": 11025, "stereo": 1}


def digest(data):
    return hashlib.sha256(data).hexdigest()


def file_from_disk(image, name):
    # Both benchmark arms use the hash-pinned DOSBench image, with its first
    # partition at LBA 63. mtype only reads the image.
    return subprocess.check_output(["mtype", "-b", "-i", f"{image}@@{63 * 512}", "::/MARKS/QUAKES/" + name],
                                   timeout=60)


def fixture_inputs(image):
    pak = file_from_disk(image, "ID1/PAK0.PAK")
    magic, start, size = struct.unpack_from("<4sII", pak)
    if magic != b"PACK" or size % 64 or start + size > len(pak):
        raise ValueError("invalid Quake PAK directory")
    demos = [(pos, length) for name, pos, length in struct.iter_unpack("<56sII", pak[start:start + size])
             if name.rstrip(b"\0") == b"demo1.dem"]
    if len(demos) != 1 or sum(demos[0]) > len(pak):
        raise ValueError("expected demo1.dem in the pinned PAK")
    pos, length = demos[0]
    return {"quake_exe_sha256": digest(file_from_disk(image, "QUAKE.EXE")),
            "mode0_cfg_sha256": digest(file_from_disk(image, "ID1/MODE0.CFG")),
            "pak0_sha256": digest(pak), "demo1_sha256": digest(pak[pos:pos + length])}


def kit_reader(directory, kit="D25"):
    def read(name):
        return subprocess.check_output(["/home/deano/lander-hilq/kits/kssh", kit, f"cat {directory}/{name}"],
                                       timeout=25)
    return read


def saved_disk(image, base_id, core, game, saved, read=None, kit="D25"):
    """Write the stopped game's disk (the base with its saved ATA delta) to `saved`, altering neither
    the delta nor the base, and return the delta record's digest. `read` fetches one file of the
    delta's directory by name; the default reads it from `kit`."""
    namespace = digest("\0".join(("fes-media-data-v1", core, game, "0", base_id)).encode())
    read = read or kit_reader(f"/media/fat/fogcast/core-data/media/{namespace}", kit)
    record = read("record.bin")
    size = image.stat().st_size
    identity = bytes.fromhex(digest(core.encode()) + digest(game.encode()) + base_id)
    if (len(record) < 174 or record[:8] != b"FESDELT1" or record[8:104] != identity
            or hashlib.sha256(record[:-32]).digest() != record[-32:]):
        raise ValueError("saved ATA record failed its identity or checksum")
    unit, major, minor, layout_len, disk_bytes, chunk_size, count = struct.unpack_from("<4H3I", record, 104)
    if ((unit, major, minor, layout_len, disk_bytes, chunk_size) != (0, 1, 0, 18, size, 65536)
            or len(record) != 174 + 36 * count or record[124:142] != b"fes.ata-disk.delta"):
        raise ValueError("invalid saved ATA layout")
    shutil.copyfile(image, saved)
    prev = -1
    with saved.open("r+b") as disk:
        for index, checksum in struct.iter_unpack("<I32s", record[142:-32]):
            offset = index * chunk_size
            if index <= prev or offset >= size:
                raise ValueError("invalid saved ATA chunk index")
            chunk = read("chunk-" + checksum.hex())
            if len(chunk) != min(size - offset, chunk_size) or hashlib.sha256(chunk).digest() != checksum:
                raise ValueError("saved ATA chunk failed integrity check")
            disk.seek(offset)
            disk.write(chunk)
            prev = index
    return digest(record)


def saved_logs(image, base_id, core, game, kit="D25"):
    """Read the stopped game's ATA delta without altering it or the base."""
    with tempfile.TemporaryDirectory() as tmp:
        saved = Path(tmp) / "saved.img"
        delta = saved_disk(image, base_id, core, game, saved, kit=kit)
        return [file_from_disk(saved, name) for name in ("ID1/QCONSOLE.LOG", "CLOCKA.LOG", "CLOCKB.LOG")], delta


def sound_info(log):
    # DOS Quake's soundinfo reports the DMA device actually opened. Losing
    # audio initialization while still rendering a fast demo is a failed arm.
    tail = log.partition("]soundinfo")[2]
    fields = dict((name, int(value)) for value, name in re.findall(
        r"(?m)^\s*(\d+)\s+(samples|speed|samplebits|stereo)\s*$", tail))
    if (fields != SB16_SOUNDINFO or "Using DMA channel 5" not in log or "Version 4 SB startup" not in log):
        raise ValueError("Quake did not report the configured 16-bit stereo Sound Blaster 16 DMA device")
    return fields


def dos_clock(sample):
    # Drop hundredths: some FreeCOM builds space-pad one-digit fractions.
    match = re.search(r"(?i)\b(\d{1,2}):(\d{2}):(\d{2})(?:[.,]\d{1,2})?[ \t]*(am|pm)?\b",
                      sample.decode("ascii", errors="replace"))
    if not match:
        raise ValueError("invalid FreeDOS TIME /T result")
    hour, minute, second = map(int, match.groups()[:3])
    suffix = match[4]
    if minute >= 60 or second >= 60 or not (1 <= hour <= 12 if suffix else 0 <= hour < 24):
        raise ValueError("invalid FreeDOS clock fields")
    if suffix:
        hour = hour % 12 + (12 if suffix.lower() == "pm" else 0)
    return (hour * 60 + minute) * 60 + second


def clock_calibration(first, last, host_seconds):
    # Relative DOS time (INT 21h/2Ch) checks the BIOS PIT tick rate over
    # exactly the game launch, demo and exit. Midnight wraps modulo one day.
    # Each rendered timestamp is truncated to a second.
    elapsed = (dos_clock(last) - dos_clock(first)) % 86400
    error = abs(elapsed - host_seconds)
    if host_seconds < 30 or error > 1 + 0.01 * host_seconds:
        raise ValueError(f"DOS PIT time did not track wall time: guest {elapsed}s, host {host_seconds:.3f}s")
    return {"guest_seconds": elapsed, "host_seconds": host_seconds, "difference_seconds": elapsed - host_seconds}


def completed_pair(scores):
    """Two independent console-timed sound-on runs, each of all 969 frames at 320x200 with
    sustained HDMI game audio and the Sound Blaster's sound info, at any frame rate."""
    if len(scores) != 2 or any(not row.get("game_id") for row in scores):
        return False
    if scores[0]["game_id"] == scores[1]["game_id"]:
        return False
    return all(row["frames"] == 969 and row["mode"] == "320x200" and row["seconds"] > 0 and row["fps"] > 0
               and row.get("host_timedemo_upper_seconds", 0) > 0
               and row.get("guest_console_command") == CONSOLE_DEMO and row.get("loud_windows", 0) >= 3
               and row.get("soundinfo") == SB16_SOUNDINFO
               and row.get("clock_calibration", {}).get("host_seconds", 0) >= 30 for row in scores)


def met_target(scores):
    # Quake prints tenths for both elapsed time and FPS. 48.4 s is the
    # largest displayed time whose upper rounding boundary still clears 20.
    return completed_pair(scores) and all(
        row["seconds"] + 0.05 <= 969 / 20 and row["fps"] >= 20
        and row["host_timedemo_upper_seconds"] <= 969 / 20 for row in scores)
