# PC/XT hardware DOS package notices

`freedos-1.4-xt-360.img` is a 360 KiB FAT12 image made from the FreeDOS 1.4
kernel 2043 and FreeCOM 0.86a. The kernel boot sector and `KERNEL.SYS` come from
[`FreeDOS/base/kernel`](https://gitlab.com/FreeDOS/base/kernel) at
`9afeadbdf7e38b5b988152944a96331d13868ad8` under GPL-2.0-or-later.
`COMMAND.COM` comes from [`FreeDOS/base/freecom`](https://gitlab.com/FreeDOS/base/freecom)
at `5df932d608cc9ba6a4bc830627cad7bd2da70d8e` under GPL-2.0. Their upstream
license texts are included beside the image. The filesystem boot-sector BPB,
FAT12 directory, `FDCONFIG.SYS`, `AUTOEXEC.BAT`, and `FESXT.TXT` marker are
assembled by the tracked `build_pcxt_freedos_image.py` script. The exact image
is SHA-256 `140a2d0a507f7452790e73416dd4dab2c66a89e09a71e26b2ca8f95d1f3c5e5c`.

The normal system ROM, `fes_xt/fes-xt.bin`, is original FES GPL-3.0-only firmware.
Its complete source and GPL licence are in `fes_xt/`.
`fes-xt-bios.rom` is the image the packages upload: that ROM and the two fonts below.

`GLABIOS_0.4.2_8X.ROM` is the comparison fixture, the pinned GLaBIOS 0.4.2 8088 XT/5160 ROM from
[the upstream release](https://github.com/640-KB/GLaBIOS/releases/tag/v0.4.2),
licensed GPL-3.0. The ROM includes font bitmaps credited upstream to VileR
under CC-BY-SA-4.0. See `LICENSE-GLaBIOS.txt` and
[`LICENSE-CC-BY-SA-4.0.txt`](https://creativecommons.org/licenses/by-sa/4.0/legalcode.txt).

`cga-font-8x8.bin` is the CGA character ROM: 256 CP437 characters of 8 rows,
2048 bytes, SHA-256
`75c79a7e7fa423dda67ec6d6d76cec86b63f85677726368750c75b0920ddf319`. It is the
`vgafont8` table of the LGPL VGABios 0.9d `vgafonts.h`
([`bochs-emu/VGABIOS`](https://github.com/bochs-emu/VGABIOS) at
`12d978bd86fe88ee6b8620b0f1e91c7fb81bc2e6`), whose header credits the fonts to
Joseph Gil's fntcol16 collection and states that the fonts are public domain.
The raw table is distributed with that upstream provenance and status; it is
not assigned VileR's CC-BY-SA-4.0 licence. The first 128 characters are
byte-identical to the GLaBIOS graphics table.

The table has an IBM CGA relationship: 252 of its 256 characters match the
double-dot font in the IBM CGA character ROM (5788005); only 05h, 06h, 0Fh and
53h differ. This is not an exact dump of that IBM table. VileR's terms for
[The Oldschool PC Font Resource](https://int10h.org/oldschool-pc-fonts/readme/#legal_stuff)
cover the author's TTF/FON remakes and enhancements, while the author
disclaims rights to the original raster data. That licence is not applied to
this VGABIOS raster table.

`mda-font-8x14.bin` is the MDA/Hercules character ROM: 256 CP437 characters of
14 rows, 3,584 bytes, SHA-256
`657ca6588b6bf729f0ed71a3d3c781a465bd30cdfb11eb5fc7e27594c0717ea1`. It is the
`vgafont14` table of the same LGPL VGABios 0.9d `vgafonts.h`
(`12d978bd86fe88ee6b8620b0f1e91c7fb81bc2e6`), credited to Joseph Gil's
fntcol16 collection as public domain.
