# Dreamcast DE25 tested software

Retail compatibility record for the DE25-Nano Dreamcast development package.
See [README.md](README.md) for build and packaging instructions.

## Reference package and test conditions

- **Sealed development package (`#1033` CPU HDMI)**: `cc468a9ba8e3a72242eaba50d9f246cc709a86d987818a358bd09a8e6db554a0`
  - FPGA source revision: `756eadf440b84ad227d3afbf87310532b0aca2a3`
  - Timing receipt: `8282c46b5083c898fb135835a862b145df6fe8e130bf31d3dfc30214dd05bc7b`
- **Known platform constraints on this build**:
  - SH-4 address translation (`MMUCR.AT`) is disabled; WinCE titles (`0WINCEOS.BIN`) and MMU-dependent games cannot boot.
  - CD-DA audio streaming is disabled (AICA remains active).
  - Maple currently wires D-pad, `A`, `B`, `X`, `Y`, and `Start` (no L/R triggers yet).
  - Runs use the standard network video monitor with performance mode off (`DE25_QUIET=0`).

## Status legend

| Status | Meaning |
| --- | --- |
| **Proven controlled gameplay** | Paired active-vs-idle DE25 run confirmed scripted button sampling, deliberate selection delta, opposing movement/actions, HUD/score/HP delta vs idle, and Pause. |
| **Playable menus / partial gameplay** | Reached clean menus, character/stage selection, or active combat/attract sequences; full paired gameplay-and-Pause proof is still pending. |
| **Blocked** | Hits a repeatable stall, rendering defect, or hardware fault on `#1033`. |
| **Unsupported (MMU off)** | Requires SH-4 MMU or WinCE, unsupported by the `#1033` package. |

## Tested retail titles

### Proven controlled gameplay

`Rough FPS` measures unpaused active-combat `Δframe / Δt` from passive ARM `meter.csv` at `~59.8–60.0 Hz` scanout with performance mode off (`DE25_QUIET=0`); values in parentheses show the 10 s bucket range.

| Title | Region / Code | Verified kits | Rough FPS | Evidence summary |
| --- | --- | --- | --- | --- |
| Cannon Spike | USA / Katana | `de25-461`, `de25-j8g` | `20.2` (`18.6–22.6`) | Character select (`Shiba → Cammy`), 4-way movement, attacks (`score 0 → 2500`), HP drop (`10 → 3`), `PAUSE` vs idle `Shiba` (`0`, full HP). |
| Street Fighter III: Double Impact | USA / `T1210N` | `de25-j8g` | `58.4` (`52.8–59.9`) | `Ryu → Dudley` / `II Rolling Thunder`, camera scroll, `score 1600`, frozen `PAUSE` (`79`) vs idle `Ryu` (`00`). |
| Street Fighter III: 3rd Strike | USA / `T1213N` | `de25-461` | `21.0` (`19.4–25.2`) | `Alex → Makoto` / `II Abare-Tosanami`, movement, camera scroll, blocking, meter gain, frozen `1P PAUSE` (`90` vs idle `82`). |
| Power Stone 2 | USA / `T1211N` | `de25-461` | `26.6` (`24.6–28.3`) | `Falcon → Ayame`, 3D stage combat (`500` coin burst), frozen `1P PAUSE` vs idle `Falcon` (`0G`). |
| Dynamite Cop! | USA / `MK-51013` | `de25-461` | `23.9` (`20.1–30.0`) | `Bruno → Jean Ivy`, 3D ship-deck combat (`DEKA SCORE 30`, ~75% HP), frozen `PAUSE` vs idle `Bruno` (`0000000`, ~15% HP). Minor doubled glyph in player name bar. |
| WWF Royal Rumble | USA / `T10005N` | `de25-461` | `9.3` (`7.2–13.9`) | `Stone Cold → Mankind` (`w/ The Rock`), Partner Attack Select, 3D `STAGE 1` arena (`Mankind vs Tazz`), and `1P PAUSE` frozen at `02:59` vs idle `Stone Cold` (`02:57`). |
| Virtua Fighter 3tb | USA / `MK-51001` | `de25-461` | `19.9` (`19.8–20.0`) | Team `AKIRA / LAU / SHUN` vs `AKIRA / LAU / JEFFRY` in Dojo `STAGE 1` (damage both sides) and `PLAYER 1 PAUSE` frozen at `11"39` (byte-identical ×3) vs idle default `AKIRA ×3` vs `SHUN / LAU / JEFFRY` on river-raft `STAGE 1`. Minor brief HUD font shimmer. |
| Power Stone | USA / `T1201N` | `de25-j8g`, `de25-cbl` | `20.2` (`19.1–22.1`) | `FALCON vs ROUGE` desert temple arena (`ACTION!`, `2 HIT` knockdown), `PAUSE 1P` frozen at `80` vs idle default `FALCON vs FALCON` London fountain plaza (`96 → 91`, no Pause). Minor translucent green grid tile artifact at bottom-center in discovery run. |
| Giga Wing | USA / `T1209N` | `de25-j8g`, `de25-cbl` | `28.6` (`25.2–29.9`) | Green ship picked on volcano stage vs magenta `RAIJIN` (`score 1,030,260`, `×400`, bomb `B x1`), `1P PAUSE` (`SCREEN SETUP`, alternating cursor frames) vs idle default magenta ship on river/canyon stage (`0` score, `B x2`, `CONTINUE? 6`). |
| Street Fighter Alpha 3 | USA / `T1203N` | `de25-j8g`, `de25-461`, `de25-cbl` | `29.8` (`29.7–30.0`) | Picked `CODY` vs `SAGAT` (`A-ISM`, `score 300`, damage on both sides), `1P PAUSE` frozen at `72` (`×3`) vs idle default `RYU` vs `DHALSIM` (`0` score, timer `72 → 68`, no Pause). |

### Playable menus / partial gameplay

| Title | Region / Code | Verified kits | Evidence summary |
| --- | --- | --- | --- |
| Marvel vs. Capcom | USA / `T1202N` | `de25-j8g`, `de25-cbl` | Character select (`Ryu → Zangief`), Manual/Easy and Normal/Turbo menus, active Round 1 (`FIRST ATTACK`), frozen `1P PAUSE`. Paired idle-vs-active proof pending. |
| Virtua Tennis | USA / `MK-51054` | `de25-cbl` | Crisp 3D court (`Courier vs Haas`, `AUSTRALIA CHALLENGE`, `1ST ROUND`), serve toss/power meter, and `PAUSE 1P` (`Continue / Main Menu`); `~10.1–12.0 fps` in discovery court view. Paired proof pending. |
| Virtua Striker 2 | USA / `MK-51028` | `de25-cbl` | Crisp stadium/crowd (`1P JAPAN vs COM ITALY`), live match (`02:00 → 01:59 → 01:50`), and frozen `1P PAUSE` (`PLAY / TEAM SELECT / RESET`); `~14.3–20.1 fps` in match. Minor bottom HUD formation font texture artifact. Paired proof pending. |
| Jet Grind Radio | USA / `MK-51058` | `de25-cbl` | Clean cel-shaded Gum tutorial dialog, live skating in `SHIBUYA-CHO` (sparks, pedestrians, cars), and Pause map (`100.00`, `BGM VOLUME`, `Back to THE GAME`); `~10.0–17.4 fps` in tutorial. Paired proof pending. |
| Marvel vs. Capcom 2 | USA / `T1212N` | `de25-cbl` | Clean Mode Menu (`ARCADE MODE`) and rotating 3D Character Select globe (`Ruby Heart` picked, `ASSIST TYPE SELECT`, `~19.9–20.0 fps`). Active combat proof pending tuned 3-character select schedule. |
| Project Justice | USA / `T1219N` | `de25-j8g` | Clean 3D `SCORE RANKING`, Title, `MODE SELECT`, and `CHARACTER SELECT` (`BATSU / TAIYO H.S.`). Arena combat pending longer run. |
| Giga Wing 2 | USA / `T1222N` | `de25-461` | Menu → fighter (`Kart / Kingfisher`), `Reflect Type` submenu (`Reflect Laser`), and live Stage 1 bullet-hell combat (`RB OK`, bullet curtains, boss wing, pickups, `CONTINUE? 7`). Paired active-vs-idle Stage 1 + Pause proof pending. |
| NFL Blitz 2000 | USA / `T-9703N` | `de25-j8g` | Clean `MPEG Sofdec`, `PLAYERS INC`, 3D Title (`PRESS START`), `LOADING`, and crisp 3D football field (`TEAM 2 (BUCCANEERS) RECEIVES BALL`, `DEMO MODE`). Active gameplay proof pending tuned menu schedule. |
| Jojo's Bizarre Adventure | USA / `T1206N` | `de25-461` | Clean `Now Loading`, Title (`PRESS START BUTTON`), and attract sequence cycling. Gameplay proof pending tuned menu schedule. |
| Heavy Metal: Geomatrix | USA / `T1223N` | `de25-461` | Boots cleanly through 3D intro/attract sequences. Arena combat pending longer intro-skip schedule. |

### Blocked

| Title | Region / Code | Symptom | Tracking |
| --- | --- | --- | --- |
| Tennis 2K2 | USA / `MK-51186` | Playable serve (`54 mph`) & Pause; 3D court, stadium, and players render solid black. | [#1661](https://github.com/fes-system/fes/issues/1661) |
| Zombie Revenge | USA / `MK-51038` | Stalls after Title screen at `frame=2717` on black frames; Maple polling stops. | [#1662](https://github.com/fes-system/fes/issues/1662) |
| The Last Blade 2 | USA / `T44305N` | Stops on SEGA screen at `frame=541`, zero Maple polls. | [#1663](https://github.com/fes-system/fes/issues/1663) |
| Ooga Booga | USA / `MK-51140` | Stops on SEGA screen at `frame=541`, zero Maple polls. | [#1663](https://github.com/fes-system/fes/issues/1663) |
| Mr. Driller | USA / `T1402N` | Darkened Mode Select alternating with blank frames; only top-left tile updates. | [#1666](https://github.com/fes-system/fes/issues/1666) |
| Super Magnetic Neo | USA / `T40206N` | GD-ROM stops at 80 s; frozen on `NOW LOADING` while display/input loop stays alive. | [#1694](https://github.com/fes-system/fes/issues/1694) |
| Plasma Sword: Nightmare of Bilstein | USA / `T1207N` | Stalls after Title `A` press at `frame=2657` on black frames; Maple polling stops. | [#1750](https://github.com/fes-system/fes/issues/1750) |
| Gunbird 2 | USA | 320×240 scanout stops at Capcom logo. | [#1250](https://github.com/fes-system/fes/issues/1250), draft PR [#1251](https://github.com/fes-system/fes/pull/1251) |
| Bangai-O | USA | 320×240 export blocker. | [#1250](https://github.com/fes-system/fes/issues/1250), draft PR [#1251](https://github.com/fes-system/fes/pull/1251) |
| King of Fighters '99 | USA | 320×240 export blocker. | [#1250](https://github.com/fes-system/fes/issues/1250), draft PR [#1251](https://github.com/fes-system/fes/pull/1251) |
| Confidential Mission | USA | Freezes on first live trigger in Mission 1 (Area 7 zero-read). | [#1342](https://github.com/fes-system/fes/issues/1342), draft PR [#1390](https://github.com/fes-system/fes/pull/1390) |
| Charge 'N Blast | USA | Alternates/loses street and player in The City of Nest. | [#1298](https://github.com/fes-system/fes/issues/1298) |
| Tech Romancer | USA | Cycles through title and movie after Start. | [#1290](https://github.com/fes-system/fes/issues/1290); stereo audio draft PR [#1351](https://github.com/fes-system/fes/pull/1351) |
| Outtrigger | USA | Loses stage outside a single tile row; faults on Settings sprites. | [#1276](https://github.com/fes-system/fes/issues/1276), draft PR [#1277](https://github.com/fes-system/fes/pull/1277) |
| Spawn: In the Demon's Hand | USA | Holly TA fault on first ONE/ONE sprite in Boss Attack. | [#1282](https://github.com/fes-system/fes/issues/1282), draft PR [#1277](https://github.com/fes-system/fes/pull/1277) |
| Mars Matrix | USA | Stops during Arcade tutorial. | [#1255](https://github.com/fes-system/fes/issues/1255), draft PR [#1259](https://github.com/fes-system/fes/pull/1259) |
| Virtua Athlete 2000 | USA | SH-4 traps on zero-word delay slot at startup. | [#1240](https://github.com/fes-system/fes/issues/1240), draft PR [#1241](https://github.com/fes-system/fes/pull/1241) |

### Unsupported (MMU off)

| Title | Region / Code | Reason | Tracking |
| --- | --- | --- | --- |
| Fatal Fury: Mark of the Wolves | USA | Requires full SH-4 MMU. | [#1061](https://github.com/fes-system/fes/issues/1061) |
| Bust-A-Move 4 | USA / `T-8117N` | Boots `0WINCEOS.BIN` (WinCE / MMU required). | Package constraint |

## Open Dreamcast PRs awaiting DE25 timing closure

All seven hardware fix PRs remain drafts awaiting DE25 Quartus Pro timing closure post-[#1627](https://github.com/fes-system/fes/pull/1627) (`#934` / `#1591` / `#1592`), fresh package sealing, and exact-head DE25 HIL:
[#1390](https://github.com/fes-system/fes/pull/1390),
[#1351](https://github.com/fes-system/fes/pull/1351),
[#1311](https://github.com/fes-system/fes/pull/1311),
[#1277](https://github.com/fes-system/fes/pull/1277),
[#1259](https://github.com/fes-system/fes/pull/1259),
[#1251](https://github.com/fes-system/fes/pull/1251), and
[#1241](https://github.com/fes-system/fes/pull/1241).

## Updating this ledger

Add one row per tested retail title after verifying exact disc region/product code and DE25 kit restore (`21/21`). Never commit private media, disc digests, firmware dumps, raw frame captures, or kit credentials.
