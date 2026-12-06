"""Verify capture-ID bound per-second samples against the terminal counters."""
import json
from pathlib import Path
import sys


def collect(lines, capture):
    decoder = json.JSONDecoder()
    chunks = {}
    profile = None
    for line in lines:
        for marker in ('{"profile":"pc386-queue-v1"', '{"profile":"pc386-capture-v1"'):
            mark = line.find(marker)
            if mark < 0:
                continue
            row, _ = decoder.raw_decode(line[mark:])
            if row.get("capture_id") != capture:
                continue
            if row["profile"] == "pc386-capture-v1":
                if profile is not None:
                    raise ValueError(f"{capture}: duplicate terminal profile")
                profile = row
            else:
                offset = row["offset_s"]
                if offset in chunks:
                    raise ValueError(f"{capture}: duplicate sample chunk")
                chunks[offset] = row
            break
    if not chunks or profile is None:
        raise ValueError(f"{capture}: missing timeline or terminal profile")
    start = chunks[min(chunks)]["start_ns"]
    bins = []
    for offset, row in sorted(chunks.items()):
        if offset != len(bins) or row["start_ns"] != start or not 1 <= len(row["bins"]) <= 24:
            raise ValueError(f"{capture}: discontinuous timeline")
        for b in row["bins"]:
            if (len(b) != 5 or any(type(v) is not int or v < 0 for v in b)
                    or b[0] > 128 or b[1] > 384):
                raise ValueError(f"{capture}: invalid queue bin")
            bins.append(b)
    if (len(bins) > 1808 or max(b[0] for b in bins) != profile["video_queue_peak"]
            or max(b[1] for b in bins) != profile["audio_queue_peak"]
            or sum(b[2] for b in bins) != profile["sent_frames"]
            or sum(b[3] for b in bins) != profile["video_payload_bytes_sent"]
            or sum(b[4] for b in bins) != profile["sent_audio_blocks"]):
        raise ValueError(f"{capture}: timeline disagrees with terminal counters")
    return {"start_ns": start, "bin_seconds": 1,
            "columns": ["video_queue_peak", "audio_queue_peak", "video_frames_sent",
                        "video_payload_bytes_sent", "audio_blocks_sent"],
            "bins": bins}


def verify(run):
    session = run / "session"
    lines = (run / "reader-log-after.txt").read_text().splitlines()
    results = {}
    for label in ("first", "stall", "retry"):
        idfile = session / (label + "-id")
        if idfile.is_file():
            capture = idfile.read_text().strip()
            results[label] = {"capture_id": capture, **collect(lines, capture)}
    if not results:
        raise ValueError("no managed captures")
    if "first" in results and (session / "first-publication.json").is_file() and len(results["first"]["bins"]) < 1799:
        raise ValueError("published soak has incomplete one-second coverage")
    return results


if __name__ == "__main__":
    print(json.dumps(verify(Path(sys.argv[1])), sort_keys=True))
