# Licensing and third-party notices

FES first-party source is licensed under **GPL-3.0-or-later** ([LICENSE](../../LICENSE),
[forward plan decision 3](../plans/forward-plan.md#decisions)). Files carry their
own `SPDX-License-Identifier`; many first-party RTL files say
`GPL-2.0-or-later` or `MIT`, both of which combine with GPL-3.0-or-later.
Linux kernel modules under `image/kernel/` are `GPL-2.0` / `GPL-2.0-only`, as the
kernel requires. Third-party code keeps its own licence.

This page is the archive DeanoC/fes#387 audit: what
FES ships, under which licence, whether the licence text travels with it, and
where its corresponding source comes from. It was taken on 5 December 2026
against `main` `c160aebc`. [Gaps](#gaps) lists what is not yet compliant.

## Rules for new code

- Vendored third-party code lives in a directory named `vendor/` or
  `third_party/`, or in a directory listed in the tables below. That directory
  holds the upstream licence file and a README or `upstream.json` naming the
  upstream URL and exact commit.
- Every such directory is listed in this page. `scripts/check_third_party.py`
  fails CI when a `vendor/` or `third_party/` directory has no licence file or no
  row here, or when a row names a path that no longer exists.
- A shipped artifact that contains GPL, LGPL or similar code carries that
  licence text and a corresponding-source notice naming a public, durable URL
  and exact commit (see `image/licenses/fes.ramtest/` for the pattern).
- No ROM, BIOS or firmware image goes into Git unless its licence permits
  redistribution and that licence is recorded here. User-supplied firmware stays
  outside Git (see [v1 firmware licensing](../plans/v1-firmware-licensing.md)).

## Third-party code in FPGA cores

These are compiled into RBF bitstreams and sealed `.fcore` packages unless marked simulation-only.

| Path | Component | Licence | Upstream | Used by |
| --- | --- | --- | --- | --- |
| `sources/misteross/cores/fes-common/sim/m68000/vendor/singlesteptests` | SingleStepTests 68000 vectors (simulation-only test data) | MIT | [SingleStepTests/m68000](https://github.com/SingleStepTests/m68000) `64b25311` | 68000 tests; not in any package |
| `sources/misteross/cores/fes-common/rtl/fx68k` | FX68K 68000 (Jorge Cwik) | GPL-3.0-or-later | [ijor/fx68k](https://github.com/ijor/fx68k) `0602ee46` | Atari ST |
| `sources/misteross/cores/fes-common/rtl/tv80` | TV80 Z80 (Guy Hutchison, after Daniel Wallner's T80) | MIT-style | OpenCores tv80 | Coleco, SMS |
| `sources/misteross/cores/fes-common/rtl/cpu6502` | verilog-6502 (Arlet Ottens) | Permissive, notice must be kept | [Arlet/verilog-6502](https://github.com/Arlet/verilog-6502) `e930327f` | Apple II, C64 |
| `sources/misteross/cores/fes-common/rtl/t80pa.v` | T80pa wrapper (Sorgelig) | MIT (SPDX header) | MiSTer T80 | Coleco, SMS |
| `sources/misteross/cores/fes-zx81/rtl/t80` | T80 VHDL (Daniel Wallner, Sorgelig) | BSD-style; synthesized forms must reproduce the notice | MiSTer-devel/ZX81_MiSTer `9b24af6d` | retained, not compiled by any producer |
| `sources/misteross/cores/fes-common/vendor/kf8253` | KF8253 PIT | MIT | [spark2k06/PCXT_MiSTer](https://github.com/spark2k06/PCXT_MiSTer) `af4f8a98` | PC/XT, pc386, PC286 speaker simulation |
| `sources/misteross/cores/fes-common/vendor/kf8259` | KF8259 PIC | MIT | same | PC/XT, pc386 |
| `sources/misteross/cores/fes-pcxt/vendor/kf8255` | KF8255 PPI | MIT | same | PC/XT |
| `sources/misteross/cores/fes-pcxt/vendor/mcl86` | MCL86 8088 (Ted Fried) | MIT files; GPL-3.0 for the unmarked microcode image | same, `rtl/8088` | PC/XT |
| `sources/misteross/cores/fes-pc286/vendor/spk286` | SPK286 80286 (Aitor Gómez García) | MIT | [aitorgomez-net/SPK286](https://github.com/aitorgomez-net/SPK286/tree/f1e40898645e256c220468b4a813c0b1fd302d74) `f1e40898` | PC286 simulation only |
| `sources/misteross/cores/fes-pc286/sim/reference` | SingleStepTests/80286 hardware trace subset (Daniel Balsom) | MIT | [SingleStepTests/80286](https://github.com/SingleStepTests/80286/tree/9f14df00aa67b14ac8f4d3b8e078fa558729ea06) `9f14df00` | PC286 simulation only |
| `sources/misteross/cores/fes-pc386/vendor/nuked-opl3` | Nuked-OPL3 (reference model) | LGPL-2.1-or-later | [nukeykt/Nuked-OPL3](https://github.com/nukeykt/Nuked-OPL3) `765ec962` | pc386 simulation only |
| `sources/misteross/cores/fes-pc386/vendor/opl2_fpga` | opl2_fpga (Greg Taylor) | LGPL-3.0-or-later | [gtaylormb/opl2_fpga_MiSTer](https://github.com/gtaylormb/opl2_fpga_MiSTer) `451e5b0b` | pc386 |
| `sources/misteross/cores/fes-c64/rtl/c64_sid.COPYING` (and the SID files beside it) | reSID-derived SID model and tables (Dag Lem) | GPL-2.0-or-later | reSID | C64 |
| `sources/misteross/cores/fes-c64/rtl/c64_cia.COPYING` (and the CIA file beside it) | VICE 3.10-derived CIA timer and interrupt RTL | GPL-2.0-or-later | VICE 3.10.0 (`VICE-Team/svn-mirror`) | C64 |
| `sources/misteross/cores/fes-atari-st/data`, `sources/misteross/cores/fes-atari-st/rtl/st_ym_mix_rom.sv` | YM2149 tables from Hatari and Paulo Simoes | GPL-2.0-or-later | Hatari v2.5.0, recorded in `data/source.json` | Atari ST |

## Firmware and media in Git

| Path | Component | Licence | Text in repo | Shipped in |
| --- | --- | --- | --- | --- |
| `sources/misteross/cores/fes-pcxt/firmware/GLABIOS_0.4.2_8X.ROM` | GLaBIOS 0.4.2 (fonts CC-BY-SA-4.0) | GPL-3.0 | yes | PC/XT package |
| `sources/misteross/cores/fes-pcxt/firmware/cga-font-8x8.bin`, `sources/misteross/cores/fes-pcxt/firmware/mda-font-8x14.bin` | CGA/MDA fonts from VGABios | public domain (stated upstream) | notices file | PC/XT package |
| `sources/misteross/cores/fes-pcxt/firmware/freedos-1.4-xt-360.img` | FreeDOS kernel 2043 + FreeCOM 0.86a | GPL-2.0-or-later / GPL-2.0 | yes | bundled disk |
| `sources/misteross/cores/fes-pc386/firmware/fes_at` | FES AT BIOS, Super VGA BIOS and FES Console glyphs | GPL-3.0-only | [COPYING](../../sources/misteross/cores/fes-pc386/firmware/fes_at/COPYING) | DE25 pc386 (486SX and 486DX) |
| `sources/misteross/cores/fes-pc386/firmware/rombios` | Bochs ROM BIOS | LGPL-2.1-or-later | yes | pc386 builds selecting Bochs firmware |
| `sources/misteross/cores/fes-pc386/firmware/vgabios` | LGPL VGABios | LGPL-2.1-or-later | yes | pc386 builds selecting Bochs firmware |
| `sources/FogCast/internal/zx81tapes/assets` | three ZX81 tapes | GPL-3.0 and MIT | yes | kit software |
| `sources/FogCast/ui/controller/gamecontrollerdb.txt` | SDL GameControllerDB | zlib | yes | kit software |
| `image/firmware/rtl_bt`, `platform/embedded/fesos/bt/hci/firmware` | Realtek Bluetooth firmware | redistributable binary, `LICENCE.rtlwifi_firmware.txt` | yes | base image, FesOS |

Bundled firmware outside Git (Spectrum ROMs under Amstrad's 1999 permission,
EmuTOS 1.4 under GPL-2.0-only) is covered by [bundled firmware](../bundled-firmware.md).

## Third-party code in kit software and base OS

| Path or source | Component | Licence | Shipped in |
| --- | --- | --- | --- |
| `sources/libmister-runtime/third_party/toml11` | toml11 | MIT | runtime |
| `sources/libmister-runtime/third_party/tinysoundfont` | TinySoundFont | MIT | runtime |
| `sources/FogCast/third_party/mameneogeo` | MAME Neo Geo set table and CMC, NEO-PCM2, SMA and PVC decryption ([mamedev/mame](https://github.com/mamedev/mame) `mame0289` `f34f0250`) | BSD-3-Clause | FogCast host and kit software |
| `platform/embedded/entry/vendor/puff` | puff from zlib (Mark Adler) | zlib | FesOS entry |
| `platform/embedded/firmware/nano_jitter_vendor` | jitterentropy (Stephan Mueller) | BSD-3-Clause or GPL-2.0 | DE25 firmware |
| `platform/embedded/firmware` (TF-A patches) | Trusted Firmware-A (Arm, Intel, Altera) | BSD-3-Clause | DE25 firmware |
| `sources/FogCast/go.mod`, `platform/go.mod`, `platform/embedded/fesos/go.mod` (Go modules) | tamago, gvisor, modernc sqlite, gopher-lua, go-smb2, dnssd, mdns, miekg/dns, golang.org/x/*, others | BSD-2/3-Clause, MIT, Apache-2.0 | kit software, FesOS |
| Buildroot packages (`image/buildroot`) | Linux, BusyBox, C library, BlueZ, util-linux, ntfs-3g, dropbear, curl, zlib, libpng, freetype, imlib2 | GPL-2.0, LGPL, BSD, MIT and others | DE10 and DE25 Linux images |
| Upstream MiSTer RBFs | fetched on the kit from MiSTer-devel by recipe; FES does not redistribute them | GPL | not shipped by FES |

## Gaps

None of these block publishing source. They block shipping a v1 image or
package that is compliant.

1. **Core package notice coverage is incomplete.** RAM Tester ships its
   notices in `image/licenses/fes.ramtest/`. The DE25 pc386 manifest carries
   the LGPLv3 and MIT texts, links to all four full licence files and a
   downloadable source archive at the build's exact commit. The full GPLv3
   text is available through its pinned link to fit the runtime's 16 KiB
   notice limit. DE25 Atari ST (`fes.atari-st`) and DE25 C64 (`fes.c64`)
   manifests also carry their `[source]` licence notices, pinned GPL licence
   and provenance links, exact-commit source archive URLs, and (for C64) the
   verbatim `verilog-6502` permission notice. The remaining DE25 and DE10
   `.fcore` producers containing GPL or LGPL RTL still need their licence texts
   and exact-commit corresponding-source notices. The TV80 and T80pa permission
   notices must also travel with the synthesized form. Proposed fix: generate `NOTICE` and
   `SOURCE.md` into every package from the rows above, as
   `image/scripts/ramtest-notices.py` does for RAM Tester.
2. **Source URLs point at `DeanoC/fes`.** `image/licenses/fes.ramtest/SOURCE.md`
   and any future notice name `github.com/DeanoC/fes`, which goes private at the
   cutover ([ADR 0005](../adr/0005-new-org-fresh-repositories.md)). Notices must
   point at the public `fes-system` repository, and sealed packages that already
   name the old URL need resealing or a durable mirror.
3. **Linux image sources.** Each DE10 image build packs
   `linux-sources.tar`: Buildroot `legal-info` (licence texts, exact
   sources and patches, and a package manifest) for the image packages and
   the toolchain (gcc, glibc, binutils, kernel headers), the `fes_window`
   module source, and a `SOURCE.md` naming the MiSTer kernel commit and
   defconfig behind the prebuilt kernel and Bluetooth modules, and the
   upstream U-Boot the boot media modify. `make release` places it beside each
   sealed DE10 release ([appliance releases](../appliance-releases.md)). Still
   open: the archive is not published
   ([#79](https://github.com/fes-system/fes/issues/79)); the shipped kernel,
   modules and U-Boot are MiSTer's prebuilt binaries, so their source is named
   by commit rather than proven
   ([#78](https://github.com/fes-system/fes/issues/78)); and DE25 images have
   no archive yet ([#80](https://github.com/fes-system/fes/issues/80)).
4. **Kit-software notices.** Every bundle ships
   `share/licenses/THIRD_PARTY_NOTICES.txt`, copied from
   `sources/FogCast/licenses/kit-software-notices.txt`. That file lists every Go
   module the kit binaries link on DE10 and DE25 with its licence files, the Go
   standard library, the Go fonts' licence (nested in `golang.org/x/image`),
   toml11 and TinySoundFont (compiled into `mister-runtime`), the GNU C Library 2.32 statically
   linked into `pc386-native-capture-reader` (texts copied verbatim from the
   Buildroot glibc source into `sources/FogCast/licenses/glibc-2.32`), and the
   third-party data embedded in the Go binaries (SDL GameControllerDB and the
   aritm and character-display ZX81 tapes). The GPL-3.0 aritm tape's complete
   source, `aritm-zx81.bas`, follows its licence in the notice, with its
   upstream commit and the ZXText2P command that builds `aritm.p`. Regenerate
   it with `go run ./cmd/kit-software-notices` from `sources/FogCast`; a FogCast test
   fails while it is stale, and the update packer refuses a payload whose copy
   differs. Image assembly from an artifact set ships the checkout's notice only
   when the set carries the same notice or comes from the same FogCast revision
   ([image artifacts](../image-artifacts.md)). First-party code and data
   (`fes_window.ko`, FES's own tapes and seeds) are not third-party. Still
   open: the static capture reader needs an LGPL-2.1 §6 relink or source
   provision for glibc.
5. **EmuTOS source offer.** GPL-2.0 §3 needs `emutos-src-1.4.tar.gz` offered
   from the release page (archive DeanoC/fes#1356).
