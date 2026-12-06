# DE25 `fes.pc386` (`486sx`) Kit D25 Hardware Acceptance (2026-11-28 / 2026-11-29)

Exact-package hardware acceptance pass on Kit D25 (`de25-j8g`, serial `TRWU8J8G`) advancing `de25_tier1.machines[pc386]` (`fes.pc386`) from `sealed` to **`kit-accepted`**.

## Package & Kit Environment

- **Core ID / Model:** `fes.pc386` (`486sx`, [DE25 smoke receipt](../2026-11-28-de25-pc386-sealed/smoke-receipt.json))
- **Package ID:** `96f14b2697e81979167a034b29296d57d1b5fb3a987bfbe9cdd8ed8d30df27a8`
- **`.fcore` SHA-256:** `213e914b156a270aa641b06ab48a58fcfa4f42338ebb95d0ffcab310956fbd16`
- **Package source revision:** `e6f1d16e6278e81bfa3a028c7f983ea9def934c6`
- **Kit D25 software bundle (`main` `d1fcfe3bf7df79f63f0c82c9d278c484f7644b43`):** `eb69cedf2ee20c0a3df3a98f9f95838cbb717d04b0a84607f46a273ec2858280` (`mister-runtime` SHA-256 `2a5c80b3eac9894a6ded3680a4eb7e0d2d9dec1585ce524645898537f5d8243f`)
- **Restored baseline bundle:** `cbf468031a31e6af75f385ced40b03f7d255bdf580c44353fb5518bf9736a1f6` (`21/21` checks PASS, MENU OCR verified)
- **SMMU delta:** `arm_smmu=0`, `c_bad_streamid=0`
- **Machine receipt:** [acceptance-receipt.json](acceptance-receipt.json)

## Phase Summary

### Phase A — `fes.persistence.words`, `fes.pc386.machine`, `fes.rtc.wall-clock`, `fes.media.ata-disk`

- Created persistence session `fpga-pc386-persist-acceptance-6dba712e49bb` (`initial_revision: absent`), saved preset `3` (`f4357e0a...`), verified optimistic-concurrency `409` on stale revision, confirmed Gen-1 (`753136b8...`) -> Gen-2 (`6b6037e8...`) -> preset-`0` round-trip (`48cb1e1b...`).
- Verified FreeDOS `date` / `time` against UTC date `2026-11-28` ([phaseA-rtc.png](frames/phaseA-rtc.png)) and Gen-2 `C:\PERSIST.TXT` (`17` bytes, `4` delta chunks, [phaseA-ata-relaunch.png](frames/phaseA-ata-relaunch.png)).

### Official DE25 Core Conformance (`scripts/de25_conformance.py --core fes.pc386`)

- `verdict=PASS` (`pending=["fes.mouse.relative"]`, covered directly in Phase C).
- Speaker `fesbeep` tone: `440.0Hz` held `2.1s`, `peak_rms=8142`, `median_loud_hz=440`.
- `dos_writes` (`md fesf3`): frame delta `0.1042`, persisted across `stop` + relaunch (`write_kept` OCR `C:\FESF3>`, [conformance-write-kept.png](frames/conformance-write-kept.png)).

### Phase B — Full `2026-11-06-pc386-game-acceptance` Corpus

| Title | Drive / Preset | Gameplay / Save / Reload / Audio Verification | Frames |
| :--- | :--- | :--- | :--- |
| Ultima VII: Black Gate | `xms`, `preset=3` (`386DX-25`) | Save + reload diff (`same_spot=0.5655`, `save_vs_reload=0.6823`, `static_roof=0.728`), `walk_after_reload_delta=0.8757`, slot list OCR, ATA readback `ULTIMA7/GAME00.U7` (`27` chunks, FLEX `fes2405bg`, `174` entries, `0` mismatches) | [savepoint](frames/phaseB-u7bg-savepoint.png), [reloaded](frames/phaseB-u7bg-reloaded.png), [slots](frames/phaseB-u7bg-slots.png) |
| Ultima VII: Serpent Isle | `fpu`, `preset=0` (`max`) | Save + reload diff (`same_spot=0.0643`, `full_reload=0.0688`, `avatar_crop_300x300=0.004`), slot list OCR, ATA readback `SERPENT/GAME00.U7` (`29` chunks, FLEX `fes2405si`, `177` entries, `0` mismatches) | [savepoint](frames/phaseB-u7si-savepoint.png), [reloaded](frames/phaseB-u7si-reloaded.png), [slots](frames/phaseB-u7si-slots.png) |
| Ultima VI | `real`, `preset=1` (`286-12` lute) | Save + relaunch `save_vs_reload_diff_ratio=0.0069` (`1` delta dir); `59` lute notes (`lute_thresh=1500`): key `6` median `840.52 Hz` (`n=26`, DE10 `840.7 Hz`), key `1` median `499.69 Hz` (`n=20`, DE10 `499.78 Hz`); DE10 waivers `#1368`, `#1840`, `#1853`, `#2013` | [savepoint](frames/phaseB-u6-savepoint.png), [reloaded](frames/phaseB-u6-reloaded.png), [lute](frames/phaseB-u6-lute.png) |
| DOOM v1.9 | `pmode`, `preset=0` | `F3` reload `diff=0.0`, played E1M1 to `HANGAR FINISHED` tally (`e1m1_tally_reached=true`), advanced to live E1M2 (`e1m2_moved_delta=0.336`), ATA `DOOM/DOOMSAV0.DSG` (`25350` B, `5` chunks) | [saved](frames/phaseB-doom-saved-view.png), [reloaded](frames/phaseB-doom-reloaded.png), [tally](frames/phaseB-doom-e1m1-tally.png), [e1m2](frames/phaseB-doom-e1m2.png) |
| Wolfenstein 3D | `real`, `preset=0` | `F3` reload `diff=0.0`, navigated E1L1 to elevator (`reached_elevator=true`), reached `FLOOR 1 COMPLETED` tally, entered `FLOOR 2` (`pos=(16.5, 61.5, 90)`, `floor2_hud_left_px=32`, `floor2_moved_delta=0.2481`), ATA `WOLF3D/SAVEGAM0.WL6` (`18733` B, `6` chunks) | [saved](frames/phaseB-wolf3d-saved-view.png), [reloaded](frames/phaseB-wolf3d-reloaded.png), [tally](frames/phaseB-wolf3d-e1l1-tally.png), [floor2](frames/phaseB-wolf3d-floor2.png) |

### Phase C — Windows for Workgroups 3.11 (`wfw-msdos`, Nonce `NV4PBWDNFBU2`)

Executed via the checked-in `sources/misteross/scripts/pc386_wfw_kit_acceptance.py --kit D25 --capture-profile ms2109` runner using the checked-in `ms2109` capture profile in `sources/misteross/scripts/pc386_wfw.py`:

- `program_manager`: `pass` in `4.4s` ([phaseC-program-manager.png](frames/phaseC-program-manager.png))
- `mouse`: `pass` (double-click maximize + `Alt+Space+R` restore, `pointer=[208, 63]` on target `[204, 59]`, `counts_per_pixel=[0.25, 0.25]`, [phaseC-mouse-maximized.png](frames/phaseC-mouse-maximized.png))
- `dos_window`: `pass` (`opened_seconds=3.2`, `returned_seconds=2.7`, ATA readback `FESWFW DOS NV4PBWDNFBU2`, `10` delta chunks)
- `notepad`: `pass` (`returned_seconds=2.2`, ATA readback `FESWFW NOTE NV4PBWDNFBU2`, [phaseC-dos-type-note.png](frames/phaseC-dos-type-note.png))

### Restore Verification

- Before/after HDMI captures ([hdmi-before.png](frames/hdmi-before.png) -> [hdmi-after-restore.png](frames/hdmi-after-restore.png)), baseline `cbf46803...` restored, `21/21` checks PASS, `SMMU_DELTA arm_smmu=0 c_bad_streamid=0`.

### HDMI Observation

- During the `2026-11-29 11:17:58 +02:00` full-corpus run on Kit D25 (`de25-j8g`), Deano observed frequent live HDMI black flickers. Scanning all `339` captured `full-corpus/frames` PNGs found `20` frames with `mean < 5.0` (`19` initial BIOS/boot/fade frames including `b5-gen1-boot-04..08` during FreeDOS boot, plus the black-background DOS console `phaseC-dos-type-note.png` at `mean=0.72`), `0` completely black (`mean=0.0`) frames across the `55` `conformance-2424` frames, and `0` blank frames across the `25` committed milestone frames. On `2026-11-29`, Deano explicitly waived the live monitor flicker observation, confirming the flicker came from the external HDMI switch rather than J8G scanout output.
