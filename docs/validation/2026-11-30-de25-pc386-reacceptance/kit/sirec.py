#!/usr/bin/env python3
"""Serpent Isle in-play HDMI recording for #2453: enter a new SI game as the #2405 corpus does (B2), drain the
opening dialogue, then record HDMI continuously for --seconds while the Avatar walks. No grabs during recording."""
import argparse, importlib.util, json, subprocess, sys, threading, time
from pathlib import Path
spec = importlib.util.spec_from_file_location("rc", "/data/de25-pc386-reseal/run_corpus.py")
rc = importlib.util.module_from_spec(spec); spec.loader.exec_module(rc)
ap = argparse.ArgumentParser()
for a in ("--api", "--fogcast", "--video", "--kssh"): ap.add_argument(a, required=True)
ap.add_argument("--package", type=Path, required=True)
ap.add_argument("--out", type=Path, required=True)
ap.add_argument("--seconds", type=int, default=480)
args = ap.parse_args()
(args.out / "frames").mkdir(parents=True, exist_ok=True)
ctl = rc.HostCtl(args.api, args.fogcast, args.kssh, args.video, args.out)
pkg_id = args.package.stem
p, rec = rc.drives.resolve("fpu")
fpu_id = ctl.install_disk(p) or rec["sha256"]
game_id = ctl.create_pc386_entry("U7 Serpent Isle Recording", pkg_id, fpu_id)
dirs0 = ctl.kit_media_dirs()
ctl.play(game_id)
sid = ctl.input_session()
ctl.wait_freedos("sirec")
ctl.type_text(sid, "cd \\serpent\nserpent\n")
time.sleep(8.0); ctl.hold_key(sid, "esc", hold_s=0.14); time.sleep(4.0); ctl.hold_key(sid, "esc", hold_s=0.14)
words = []
for k in range(15):
    ctl.hold_key(sid, "esc", hold_s=0.14); time.sleep(3.5)
    f = rc.grab(ctl.video, ctl.frames / f"sirec-menu-{k}.png")
    words = rc.menu_ocr_tsv(f) or rc.ocr_tsv(f)
    if rc.find_ocr_word(words, "JOURNEY") or rc.find_ocr_word(words, "START"):
        break
w = rc.find_ocr_word(words, "START") or rc.find_ocr_word(words, "JOURNEY")
assert w, "SI menu not found"
if rc.find_ocr_word(words, "START"):
    rc._u7_enter_new_game_world(ctl, sid, "sirec", w, cy_bias=0)
else:
    ctl.u7_aim_and_click(960, w["cy"]); time.sleep(10.0)
drained = rc._u7_drain_dialogue(ctl, sid, "sirec", "drain")
rc.grab(ctl.video, ctl.frames / "sirec-in-world.png")
mkv = args.out / "sirec.mkv"
rec_cmd = ["timeout", "-k", "5", str(args.seconds + 30), "ffmpeg", "-nostdin", "-loglevel", "error", "-y", "-f", "v4l2",
           "-i", args.video, "-t", str(args.seconds), "-vf", "scale=640:360", "-c:v", "libx264", "-preset", "ultrafast",
           "-crf", "23", str(mkv)]
t0 = time.time()
recp = subprocess.Popen(rec_cmd)
stop = threading.Event()
def walk():
    # Hold the right button with the pointer off the Avatar in turn: U7 walks toward the pointer.
    dirs = [(60, 0), (0, 40), (-60, 0), (0, -40)]
    i = 0
    while not stop.is_set():
        ctl.park_mouse(); ctl.move_mouse_counts(213 + dirs[i % 4][0], 100 + dirs[i % 4][1], step=4)
        ctl.mouse(0, 0, 2, count=1, gap=0.0); time.sleep(4.0); ctl.mouse(0, 0, 0, count=1, gap=0.0)
        time.sleep(2.0); i += 1
time.sleep(5.0)
th = threading.Thread(target=walk, daemon=True); th.start()
rc_rec = recp.wait()
stop.set(); th.join(timeout=15)
ctl.stop()
ctl.cleanup_kit_dirs(ctl.kit_media_dirs() - dirs0)
res = {"game": "Ultima VII: Serpent Isle", "dialogue_drained": drained, "recorder_rc": rc_rec,
       "seconds_requested": args.seconds, "wall_seconds": round(time.time() - t0, 1), "file": mkv.name}
(args.out / "sirec.json").write_text(json.dumps(res, indent=2) + "\n")
print(json.dumps(res))
sys.exit(0 if rc_rec == 0 and mkv.is_file() else 1)
