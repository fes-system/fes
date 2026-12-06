# Kit D25 (J8G) HIL at `fd8575e6f`

**Result: PASS.** The 486SX package built at `fd8575e6f8af9c466d73794676b33fc2f5ef919e`
(C0 = 26, 120.512821 MHz) boots FreeDOS with a live HDMI picture and runs
DOOM to E1M1 on Kit D25. The restore was verified afterwards.

- Kit: `de25-j8g`, serial `TRWU8J8G`, target `e2a51a4f-bae2-4041-a4e4-51f6774d4e45`.
  The kit was claimed in `~/kit-status/de25-TRWU8J8G-STATUS.md` from
  2026-11-29T15:03:04+02:00.
- Deano gave his explicit OK for the run in the session before the kit was
  claimed.
- No image change, boot change or reboot.

## Exact inputs

| Input | Value |
| :-- | :-- |
| Source | `fd8575e6f8af9c466d73794676b33fc2f5ef919e` (detached worktree; `git rev-parse HEAD` checked before claim) |
| Package | `a960299d…d535.fcore`, sha256 `9ac53ced33c3183b8413b7a04267e90be4e36403126e76a5f909e3c6f98090d3` |
| Package build | registered producer, Quartus Pro 26.3 under the Pro lease, seed 1; producer exit 0, report exit 0 |
| Kit software bundle | `81a59faa53492c11291245ca963e7b4ff6c4565317596fc5ce043449df9a4678` (tar sha256 `31879027…`), built from the same source with `scripts/kit_software.py` and the HILQ D25 base and image |
| Active `mister-runtime` | `0cf2bfb8bed91f9353d4af33cd9f94567d5140f83f38a2869be6602ceb0d7d4c`, equal to the bundle manifest (`de25_kit_software.py verify-runtime`) |
| Host tools | `fogcast`, `fogcast-api` and `fes-software` built from the same source |
| Game drive | pc386 `pmode` drive, sha256 `b4be6e29297168abb31ca536829cbd8a42e9fb05093d16793932ea51d72814b3` |

## Steps and evidence

1. Installed and activated the exact-head kit software bundle, then checked
   the running runtime digest against its manifest.
2. Installed the package and the drive, created a pc386 entry and launched it.
3. FreeDOS: OCR found the FreeDOS banner and boot menu 16.0 s after launch.
   Typing `dir` changed the frame (delta 0.109), which shows the picture is
   live. The listing shows `C:\DOOM`.
4. DOOM: ran `cd \doom` and `doom`. The E1M1 frame has mean 21.98 and 0 dark
   inner rows. The input frame delta is 0.122. Audio was recorded but not
   gated: peak RMS 2477, with 11 of 69 windows loud.
5. Stopped the session (the agent was idle). The SMMU fault counts did not
   change: `arm-smmu` 0 → 0, `C_BAD_STREAMID` 0 → 0.
6. Reactivated baseline bundle `cbf46803…`. `de25_restore.py` passed every
   before and after check: boot id, bundle, image, kit, lease free, ready,
   runtime idle, serial, target id and native state. HDMI then showed the
   FES menu.

[hil-j8g-results.json](hil-j8g-results.json) is the driver's result record.
The frames (sha256) are kept at
`/data/projects/fes-486sx-clock2/hil-run/frames`:

| Frame | sha256 |
| :-- | :-- |
| `freedos-boot-03.png` (OCR frame) | `74e93edffffb51d5c1d28d105e25669ab3b10017c9ed35e104f3d8487ac084a8` |
| `freedos-dir.png` | `47b6ea313f475b154bcd16346439f99e5588b5b009f4ad0f9725e264822254df` |
| `freedos-live.png` | `390dab9b6759d40bb395cb7b6bbfa262f583fd628af991528b2f42803c911386` |
| `doom-before.png` | `adb400615c996a98b3829525effb5c1fcc96b064b6f4661599779e393ebab108` |
| `doom-e1m1.png` | `fe845271140851bdb3ee119829399effe466a3fb3b2ed3403fd33e669171aa30` |
| `hdmi-after-restore.png` | `8bc42e6573bfbb49efbc5a4f76d5d80d31aa3cfd1bc4987c2a8f8185fb0fa8ff` |

## First attempt (not a result)

The first claim at 15:03 ran with the baseline software bundle `cbf46803`
still active, and no exact-head kit software installed. The kit refused to
create the pc386 media entry with `UNSUPPORTED_OPERATION`, phase
`compatibility`, before anything launched. This was an error in the driver,
not in the package. Every DE25 package smoke installs the same revision's
kit software first (`docs/de25-kit-hil.md`). The run stopped, and the restore
was verified. The driver then gained the bundle install and runtime check,
and the run above reran it under the same claim.
