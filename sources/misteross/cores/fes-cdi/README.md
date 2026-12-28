# Original FES CD-i machine

A CD-i player written from the parts' own documents. Nothing here is taken
from another CD-i core or from an emulator. It has a board-neutral top,
`cdi_core`, with its memories in one SDRAM; `cdi_490` adds the 490's Digital
Video board. The [DE25 lane](../../boards/de25nano/cdi/README.md) builds it into
a development package and has run it on kits. Its recipe, `fes.cdi` in
`config/core-recipes.toml`, is for builds and kit tests; it is in no catalog. A mouse and two pads are its pointing devices; a light gun is not
connected yet.

## What it is today

| Part | State |
| --- | --- |
| Processor | The first-party SCC68070 in `cores/fes-common/rtl/m68070` |
| MCD212, system half | `rtl/cdi_mcd212.sv`: the reset memory swap, the address decode, the two DRAM banks shared in the slots of figure 4-1 (four-word bursts for the channels, a system slot every 16 clocks), the ROM's data acknowledge delay, the bus-error watchdog with its flag, the control and status registers, the interrupt equation, and the line and field counters behind the DA and PA status bits |
| MCD212, control programs | `rtl/cdi_mcd212_control.sv`, one for each channel inside `cdi_mcd212`: the ICA in the vertical retrace and the DCA after each active line, fetched from the DRAM the processor is using, with the pointer, video start, display parameter and interrupt instructions carried out. |
| MCD212, picture | `rtl/cdi_mcd212_picture.sv`: the decoder's registers and CLUT, bitmap files in CLUT7 and DYUV on either plane and CLUT8 on plane A, and run-length files in CLUT7 on either plane, at normal resolution; bitmap files in CLUT4 and run-length files of pixel pairs on either plane at double resolution, 768 pixels a line, beside a plane at normal resolution; RGB555 bitmaps on plane B with their transparency bit; the colour key with its mask, region control (both region flags in either mode, and weights changed along a line), overlay in either order and mixing by the weights, the backdrop, the cursor with its blink, HSYNC, VSYNC and blanking for the master mode, and VSD (`ext_video`), the external video signal, where the backdrop shows with EV set. The picture comes out one line late, from a line buffer. **Not written:** CLUT7+7, mosaic files and the slave sync modes. A plane in a mode not written is transparent. Nothing takes the picture to a display yet: no board shell has the core |
| Machine | `rtl/cdi_machine.sv` joins the two, deselects the MCD212 for the board's devices at `h300000`-`h3FFFFF`, holds the clock and the slave, and puts the MCD212's interrupt on INT1N and the slave's on IN2N with an autovector. The DRAM, the ROM, the rest of the board's devices, two pointers and the slave's channel to the CD drive are ports |
| Core and its memory | `rtl/cdi_core.sv`: the machine for a board, with the board's other devices answered (the rest of `h300000`-`h3FFFFF` reads zero, an address from `h800000` up ends in a bus error) and a pulse each second for the clock. `rtl/cdi_memory.sv` puts the two DRAM banks and the system ROM in one SDRAM through the shared `fes_sdram` controller's request port: a halfword a request, on a memory clock a whole multiple of the machine's from the same PLL (90 MHz against 30 MHz on the DE25), the MCD212's requests with the controller a memory clock after they are made and their words given back one a machine clock, the ROM loaded through a port while the machine is held, a ROM read sent as soon as the processor makes it and the word last read kept. The DRAM is in one chip in address order and the ROM in the other, so a ROM read never closes a row the channels read. The MCD212's `ram_refresh` becomes the controller's `refresh_allow` (in display time only to a cycle's 8th clock), and while its `ram_soon` is up no ROM read is sent. A third port takes the FMV board's memories (halfword requests in a region of 4M halfwords, the reads' words back in order): they go to the controller after the MCD212's and the ROM's, in banks 2 and 3 of the ROM's chip (the ROM's are 0 and 1, so neither closes the other's rows), never while a channel slot is about to start or is asking, near one (from the cycle's 8th clock) only in a row the board has open, a row change at most every 9 memory clocks, and now and then held for a few clocks while a refresh is allowed, and while the controller owes five refreshes (`fes_sdram`'s `refresh_owed`), so a channel's words are never late and the controller is never made to refresh in a slot, whatever the board asks. Once a channel slot is near, a refresh is allowed only with the board quiet a while: in display time the window is otherwise a clock or two of a cycle, often none while the processor reads, and a line of the display is more than the eight refreshes the controller may put off. (Mad Dog McCree's clip, the board writing pictures without a pause, once ran a line with no refresh until the controller refreshed in a channel slot; the core bench now checks that it is never owed more than five.) The DE25's shell is [`boards/de25nano/cdi`](../../boards/de25nano/cdi/README.md). The digital-video slot, where the 490's FMV board goes, is a port of `cdi_core`: with a board fitted it answers every processor cycle from h800000 up and the level 4 acknowledge, and has IN4N and DMA channel 2; empty, those cycles end in the MCD212's watchdog as before. **Not written:** the disc and the pointers from a board |
| Clock and non-volatile RAM | `rtl/cdi_m48t08.sv`: the M48T08's 8K bytes and its clock and calendar, with the read, write and stop bits. It takes a pulse each second from the machine. Nothing loads or saves its contents yet |
| Slave processor, host side | `rtl/cdi_hc05i8_host.sv`: the MC68HC05i8's M68000 interface as the 68070 sees it, four channels of four-byte FIFOs each way with their status, interrupt and mode registers. The microcontroller's side is ports |
| Slave processor, program | `rtl/cdi_slave.sv`: a stand-in, not the microcontroller's program, which is not public. It takes everything the host sends, answers a query (`hF0`-`hFF`) with a four-byte reply, resets the player on `h88`, and sends each of two pointers to the host as Philips' relative or absolute coordinate device: a relative one's movement and buttons at most 40 times a second, an absolute one's state at most about 29. `rtl/cdi_pointer.sv` makes a mouse and two eight-button pads the two relative devices; the absolute kind is for a light gun, and nothing drives it yet. The channel to the CD drive is passed out untouched. **Not written:** the front display, the keys and remote control, a relative device (mouse or pad), and what any other command does |
| MCD221 CD interface and audio processor | `rtl/cdi_mcd221.sv`: a sector's way to the host. Frames from the drive go into its two sets of data and Q buffers in turn, with the flags in BMAN, the bits in ISR and the interrupt on INT2N; the host takes a sector out through the 68070's DMA channel 1; CCR turns decoding on and off, and its bit 3 has the chip pick sectors by the file number in FILE and the channels set in TCM1 and ACM2, from the second sector after the write: a sector not picked gives only its Q and, if it is of the file, its trigger and end-of-file bits in ISR; the identification register reads `hCD02`. Sound: an audio sector of a channel set in TACS goes to the two ADPCM buffers in turn, the host given only its header, subheader and Q, and the audio processor plays them, started and stopped through APCR, at 37.8 or 18.9 kHz, in mono or stereo, each sample through `rtl/cdi_adpcm.sv`, the decoder of Philips' patent, at 4 bits or 8 (level A, laid out and scaled as the Green Book's chapter IV gives it); it answers a request for its interrupt, at once or when its sound has been played. The host can fill the ADPCM buffers itself, as ciapdriv plays a sound map: each buffer takes its format from A_SHDW when the host marks it full, and ISR bit 1 says a buffer has been played; `h25B4` says where in the two the player is, from which ciapdriv picks the buffer for a sound map queued behind another. **Not written:** emphasis, CD-DA, mixing and volume, a sector's or Q's error flags, R-W subcode, the self test. The microcode the ROM downloads is held and not run |
| CD drive | `rtl/cdi_drive.sv`: a stand-in for the drive half of the IKAT's program, the CD7 and the disc, on the slave's channel D. It answers status, disc start and drive kind, opens and closes a tray, goes to a time and sends frames at 75 a second (a sector from the media port and its Q), sends a table of contents in the lead-in, holds, goes on and stops. A sector the media port gives late starts the frame time again, so the next is never close behind it: in simulation The 7th Guest never finished a file when each run's first sector came about a millisecond before the next was due. The disc is one data track. **Not written:** audio tracks and CD-DA, more than one session, the drive's errors and its service tests, seek times that depend on distance. `cdi_disc_ring` feeds the media port |
| Disc from the runtime | `rtl/cdi_disc_ring.sv`: the media port's frames from the runtime's CD service (`fes.media.atapi-cd`, through `fes.fabric.pc386-atapi-cd`'s control page and ring in HPS DDR, unchanged), on a 64-bit memory port. READ CAPACITY gives the disc's length, taken as one track from 00:02:00 as `cdi_drive` has it; the host status word's present bit and media generation say when a disc comes, goes or changes. Frames are read ahead of the drive into memory for 16 of them (0.2 s), in runs of 75 (READ CD, every byte of each: sync, headers, data, EDC and ECC), and the next run is asked for as the last of a run is copied, so storage slow to answer does not make a frame late. A frame asked for that is neither held nor next drops those held and is copied from the last run or a new one. A run the service refuses is asked again as the one frame next to copy, and a frame it refuses alone is given as zeros (`errors`); a command with no progress for half a second is asked again. Its bench (`--case disc_ring`) links the runtime's own service and runs it on made-up Mode 2 discs: with the memory at once, far, jittery, and with the service's polls late and stalling for frame times, it checks each disc's length and lead-out (the insert's refused first command asked again), every byte of 946 frames in runs and after seeks, frames in a run on time and started within a few memory reads (read ahead), none late with every command answered up to eight frame times late, a disc change and an eject, a command lost as the service starts again, and an image short of its disc (only the frames past its end as zeros). With no disc, or a frame past the disc's end, the frame is zeros at once; `hold` (the window port's reset, until the runtime grants the window) makes no access, finishes a frame being given and gives any other wanted as zeros, and the disc is found again as it falls. The bench checks no access with no service, an eject and a disc change mid-run, and a hold part-way through a frame. On the DE25 (`boards/de25nano/cdi`) the mailbox declares `fes.media.atapi-cd` (bit 25) with no ATA disk: unit 3 is pc386's `pc386_atapi_media`, the other units answer as having no disk interface, and the ring reads through pc386's three-port HPS window beside the capture, its write bursts held to 12 unanswered; its sim links the runtime's service and checks the replies, the disc found through the window and found again after a hold. its sim also reads ABI minor 1 (identity needs it for a high capability) and checks the capture and the disc after write bursts answered late. **Not done:** a disc with more than one track (READ CAPACITY counts them all); a Quartus build with the new window and CD unit; a kit run; a package loaded on a kit (`boards/de25nano/producers/build_cdi_package.py` declares the capability, required at ABI 1.1, which is what the runtime starts the CD service for). |
| Digital video | `rtl/cdi_fmv_idct.sv`: the MPEG-1 video decoder's 8x8 inverse DCT in integer arithmetic, a choice (ISO 11172-2 fixes none) that meets the IEEE 1180 accuracy its annex A cites with a wide margin; its header gives the arithmetic, and its bench (`--case fmv_idct`) runs that test on it and checks it bit for bit against a twin of the arithmetic, on full-range blocks with the handshakes held. `rtl/cdi_fmv_recon.sv` builds a macroblock from the parser's record and its coefficients: dequantising, the inverse DCT, the forward, backward or averaged prediction at half-pel accuracy from seven picture stores behind a memory port of any latency (its rows asked ahead, up to 32 words, so the port's latency is paid about once a pass: Mad Dog McCree's B pictures, read a row at a time, took longer than a picture period, and a P picture was shown before its B pictures; asked ahead, the clip plays with every picture on time, but with little margin: in its heaviest stretch the decoder is never idle, held mostly by the board port's rules in `cdi_memory`), the residual added and the macroblock written back; its header gives the standard's arithmetic and marks each choice (a vector past the edge, a blank macroblock, a block abandoned, a macroblock dropped by a flush). Its bench (`--case fmv_recon`) checks every store after every macroblock against a reference written from the standard, over random records and references, with the memory at once, 25 clocks away and slow, taking bursts back to back, and macroblocks dropped part way; with the memory 25 clocks away a macroblock must take no more than 100 clocks longer than with it at once. `rtl/cdi_fmv_parse.sv` feeds it from the video elementary stream: the start codes, the sequence header and its matrices, the picture and slice headers, the macroblocks and blocks through annex B's code tables, the DC and motion vector predictions and skipped macroblocks; it asks for each picture's stores (a picture before any sequence header too, with nothing to decode it in), blanks the macroblocks no slice gave, and its header marks what it does with a stream the standard does not allow. Its bench (`--case fmv_parse`) writes streams from the standard's syntax, every code of every table among them, and checks each matrix write, record and coefficient the parser gives against what was written. `rtl/cdi_fmv_demux.sv` takes the chosen video stream out of the ISO 11172-1 system stream, with each packet's PTS on its first payload byte and each pack's SCR; its bench (`--case fmv_demux`) writes system streams from the standard's syntax and checks the bytes and times it gives, with the output held back and not. `rtl/cdi_fmv_ctrl.sv` reads the video stream on its way into the stream buffer (`rtl/cdi_fmv_fifo.sv`) and decides which picture is decoded into which store and which is shown each picture period, or, for a step, shows one picture and stops there (the driver's single-step play, which Mad Dog McCree's Practice holds its targets still with): its header gives the rules, all of them choices (the board model's; no document gives them), and the register values it keeps (the sequence, the time code, the buffer's room, the run of pictures to come on the driver's clock). Its bench (`--case fmv_ctrl`) runs it against a twin of those rules on streams it writes (flushes, pictures without a time or a sequence, broken and D pictures, times tied and a tick or three off) with a decoder that is now and then a period late, and checks every period's picture and every step's, the references and stores each picture is given, the run and the room. `rtl/cdi_fmv_video.sv` joins demux, control, buffer, parser and reconstruction. `rtl/cdi_fmv_regs.sv` is the MCD270's registers at `hE04000`-`hE07FFF`: every offset kept as written (cleared after a reset), and the video's registers, status, interrupt and timer over them, the stream taken by a register write or by DMA channel 2 into a small queue, the audio's stream and register writes passed on; its header gives each register and its rules (the board model's, from the drivers). The video status's bit 11 sets at the start of every display field, a film showing or not, a choice: the film driver, releasing the board, waits to read it set twice (CD-i Soccer does this on leaving its title, and hung without it), and what sets it in the chip is not known. The command it releases the board with (`hC0`, bit 13, also its first at its start) takes the film's last picture off the plane at the next field, a choice too: held, it showed behind the game's loading screen. A cycle that reads or acts on the stream waits until the bytes before it are in the decoder's state, as the model takes them at once, but at most 1024 clocks (then it is answered as things stand, a stream word dropped), well under the MCD212's watchdog; a flush drops the queue. Its bench (`--case fmv_regs`) runs it against a twin over processor cycles, words and bytes, the acknowledge and DMA words (some after the request dropped), with a decoder that takes the stream and answers a run at random, and a warm reset, and checks every read, strobe, level and stream byte. `rtl/cdi_fmv_board.sv` is the board in the slot: the registers, the decoder, the latches at `hE01000`, and the extension RAM, ROM and RAM (once GCR is written) through a port to the shell's memory, a bus error elsewhere; its bench (`--case fmv_board`) checks that decode, and channel 2 reading the board's own RAM. `rtl/cdi_fmv_window.sv` shows the decoded picture in its window where the MCD212's VSD asks, and the MCD212's own pixel elsewhere (the 490's switch), with no delay: each line's pixels are read from the picture store a line ahead on a read port of the window's own, the next burst asked before the last one's words are in (The 7th Guest's film, 368 pixels wide, had lines late when each waited), converted to RGB in integers and queued ahead of the MCD212. Its header gives the window's registers (`h66`-`h6A`, `h74`-`h7E`) and rules, all choices from the board model: the picture and the registers taken at a field's start, the picture at its own decoded size, a line not read in time shown as the border from the pixel that found nothing (`late`). Its bench (`--case fmv_window`) runs it against a twin over fields at 768 and 720 pixels and 280 and 240 lines, random windows, offsets and picture sizes, registers and picture changed at any clock, and a memory of random latency, and checks every pixel in the clock it is shown; then the widest picture with a memory far away, every line in time; then a memory too slow, for `late`. `rtl/cdi_490.sv` is the CDI 490 for a board: `cdi_core` with the board in its slot, the board's memories through `rtl/cdi_fmv_memory.sv` and the core's board port, and the picture out of the window's switch; its load port takes the FMV board's 64K-halfword ROM after the system ROM, and its `HZ` is the clock's rate for the board's timers and picture timing, apart from `cdi_core`'s calendar (`CLOCK_HZ`, 0 in the benches). `cdi_fmv_memory` maps the extension RAM, the board's RAM and ROM and the seven picture stores into the region and merges the board's ports into one stream of halfword requests: a processor cycle first, then the window's burst, the decoder's burst, the decoder's write; each read's words go back to whoever asked. Its bench (`--case fmv_memory`) asks on every port at random against a port of random readiness and latency, with resets, and checks each request's address, lanes and data, each word's way back and value, the order and that all are answered. The player bench (`--case player`, the core bench built with cdi_490) runs its own program through the board's memories, checks VTIM's period at the clock's rate, and shows the board's border through the switch where VSD is up. `rtl/cdi_fmv_audio.sv` is the board's MPEG audio, beside the registers in `cdi_490`: the audio stream the title chooses (`hC0` plus `h208`; chosen while running it holds from the next pack, and another stream then starts from nothing at its own first time stamp, AISR bit 1 telling of it once and `h20A` giving the one playing) taken out of its own system stream by a second `cdi_fmv_demux`, its status and clock by the board model's rules (its header gives them, all choices from the drivers: AVR counting 45 kHz except while running and not yet fed (stopped too: the video driver paces a film without sound by it), AISR bit 11 asking for a unit every ATIM ticks of 1406.25 Hz while no more than 5888 bytes are buffered (room for a unit in the 8 KiB), bit 15 at the stream's end, bit 8 a frame's time after the buffer ran out with nothing more come, playing from the first time stamp, on the driver's clock with a film and, for sound alone, on its own stream's, the level drained at the bit rate), and its sound: an 8 KiB buffer, the decoder, a queue of 256 samples played at the stream's rate once playing starts. A write of `h200` waits in the registers until every audio byte before it is counted. Its bench (`--case fmv_audio`) runs it against a twin written as the model has the rules (the clocks as floor(clocks x rate / HZ), the level in bytes x HZ, the next unit at an absolute clock) over streams with packs, packets, Layer II headers and end codes, the register writes, the video's map and resets at random, and checks AISR, AVR and the stream playing every clock, and feeds it as the player's driver does, a pack a request, from a stream of 75 packs a second, none of which may come late; `--case fmv_sound` builds it at 30 MHz and plays real Layer II streams through it, checking the first sample at the first stamp, every sample against the decoder's twin, each a period of its own rate after the last, silence after the end and after a stop, and of two tunes in one stream the one chosen alone, asked for before any of it has come and while the other plays. `rtl/cdi_fmv_mp2.sv` is the Layer II decoder (ISO 11172-3): header, CRC word skipped, allocation by tables B.2a-d, scale factor selection, grouped and plain codes, the joint stereo bound, and the synthesis, in integer arithmetic its header gives (a choice: the standard fixes the accuracy, not the arithmetic) with one multiplier, about 195,000 clocks a frame (measured on Mad Dog McCree's audio) against the 784,000 a frame lasts at 44.1 kHz and 30 MHz. On that audio its output is within 0.54 of a step of the same decoder's in floating point before rounding (an RMS of 0.289 steps, against 0.289 for the rounding alone), 1% of its samples a step from the floating point's rounded, and within one step of ffmpeg's decoder on every sample. The synthesis window was measured from ffmpeg's output for streams made to sound one subband sample at a time; every value fell on the 2^-16 grid the standard's table is given on. Its bench (`--case fmv_mp2`) writes streams from the standard's syntax (every bit rate, sampling frequency, mode and bound, the CRC word, padding, every quantisation class, codes past the last level, the four scale factor selections, frames whose allocation runs past their end, bytes between frames that are not one) and checks every sample bit for bit against a twin (`sim/fmv_mp2_twin.h`) that reads the window from the RTL's table and works out every other constant itself; a reset part way must leave what came out the start of the twin's. `cdi_490` sums the board's sound with the MCD221's, each held between its samples. **Not written:** the board's volume registers (`h20C`, `h20E`, kept as storage: what they do is not known). |

No Philips ROM is in this repository and none was downloaded for it. The
board facts below that come from a ROM were read from system ROM files the
owner supplied, kept outside the repository.

## The board

The target is the Philips CDI 490: the player whose system ROM names
Motorola's parts in its drivers (`ciapdriv` for CD and audio, and a
digital-video ROM whose configuration module is `csd_fmvimpeg`). Those are
the MCD221 and the MCD270, which have Motorola documents. That
identification rests on the driver names; no schematic of the 490 has been
found.

From the OS-9 device descriptors in the 490's system ROM (port address,
vector, interrupt level):

| Device | Port | Interrupt |
| --- | --- | --- |
| CD and audio (`cd`, `ap`) | `h300000` | on-chip level 4, vector 60 |
| Slave processor (`slave`, `ptr`, `pt1`, `pt2`, `ckey`, `kb1`, `pck`) | `h310000` | level 2 autovector, vector 26 |
| Clock and non-volatile RAM (`nvr`) | `h320010` | none |
| Video (`vid` and four more) | none | on-chip level 5, vector 61 |
| Digital video (`mv`, `ma`, in the cartridge ROM) | `hE04000` | level 4, vector 90 |
| 68070 UART (`t2`) | `h80002010` | on-chip level 5 |
| 68070 timer (`tim070`) | `h80002020` | on-chip level 6 |

The ROM's video driver sets the INT1 field of the 68070's LIR to level 5
and its CD driver sets the INT2 field to level 4, so the MCD212's INT is on
INT1N and the CD part's on INT2N. The slave processor is on IN2N with an
autovector. The CDI 210's circuit diagram, a different board, wires its
video and slave interrupts the same way.

The slave processor's ports are the registers of an MC68HC05i8's M68000
interface, register select on A4-A1: the ROM writes `h8F` to `h31001D`
(the mode register: interrupt on ready, four channels enabled), waits for
TFULL to clear before it writes a channel, and reads the interrupt status
at `h310019`. The ROM's own messages call the part IKAT, the name
Motorola's AN1244 gives its MC68HC05i8. One thing differs from Motorola's
document: the ROM reads data register 7 on interrupt bit 7, 6 on bit 5, 5
on bit 3 and 4 on bit 1, where the document's letters run the other way.
The ROM is followed.

The CD part's registers agree with the MCD221's table too: the ROM's
driver writes `h302584`, the MCD221's interrupt enable register. It also
reads `h3025C4`, which the technical summary does not list.

The 220-family system ROMs (`csd_220`) differ: their CD part is at the same
address but gives its own vector (128) on level 4, the slave's ports are at
`h310001`, `h310003` and `h310005`, and `nvr` is at `h320000`.

What is still not known:

- the board decoder's equations. The CDI 210's is a PAL on A23-A15 whose
  equations its service manual does not print; `cdi_machine` gives the
  board all of `h300000`-`h3FFFFF`;
- which clock and non-volatile RAM part the 490 has. The M48T08 here is
  the one in the CDI 210's parts list; a 1994 Philips fax says later 220s
  carry 32 KB. The ROM's driver looks for the repeat at `h324010` and so
  takes either;
- the slave processor's program. What it answers and sends is known
  only from what the ROM's drivers expect, and `cdi_slave` is no more
  than that: of its replies only the one to `hF6` has a value the ROM is
  seen to use (2 for 50 Hz), and the rest are zero;
- what `h88` to the slave does beyond resetting the player and the board in
  its digital-video slot, and how long
  the reset lasts. The ROM's reboot path sends it and then branches to
  itself, and the CDI 605's technical document says the routine the
  kernel runs when the last process ends resets the player; the reset
  here lasts 16 clocks and keeps the DRAM and the non-volatile RAM;
- how the slave marks a pointer packet as absolute, and that it pads a
  relative one to four bytes with a zero. The ROM's driver reads four
  bytes of every device and looks at bit 7 of the fourth; Philips' document gives a device's
  bytes seven bits and has it say its kind in an identification byte, so
  the slave is taken to set the bit for a device that said absolute;
- what the MCD221's and the MCD270's registers do, beyond the names in
  Motorola's technical summaries;
- any document for the bits of the MCD221's registers or for the drive's
  packets. What the two modules do is how the 490's ROM uses them, read
  twice: by this project from the ROM's `ciapdriv` and the programs that
  call it, and in the cdichips notes below, whose author read the same
  driver. Where the two agree it is followed (ISR bits 0, 2 and 3, the
  BMAN flags, DMACTL, CCR's stop and start words, the packets `B0`, `B1`,
  `B2`, `C0`, `E0`, `E1`, and FILE, TCM1, ACM2 and CCR's `h0008`, which
  select sectors); where only this project's reading has it, the
  module's header says so (ISR bits 9 and 10 for a sector not selected,
  the sector after CCR's `h0008` being given whatever it is, the status
  bytes, `hF` then `hE` around a
  seek, the tray's `A6` and `A7`, `C1` to `C3`); and BMAN's written ones
  clear here where the notes have them toggle. Not known at all: what a
  shut tray with no disc reports, the drive kinds `h10` and `h20`, and
  most bits of CCR, APCR and ASTAT. The one documented value is the
  identification register's: the CDI 470 service
  manual's low-level test reads it and shows `CD01` for CIAP 1.0 and
  `CD02` for CIAP 1.5, and lists the board's part as CIAP 1.5. The 490's
  ROM names its configuration `csd_470` and goes on only for `hCD02`,
  read at `h3025C4`, an address Motorola's table does not list;
- what answers at the MCD212's system I/O select, and the decode above
  `h800000` apart from the digital-video ports.

Addresses can also be found in emulator source. They are not used here,
because an emulator's map is not a document about the machine.

### What the 490's ROM does on this machine

Outside the repository, the 490's system ROM was run on `cdi_machine` with
a bench that answers the rest of the board's block with zeros, has no
disc in the drive and holds both pointers off the picture. The ROM starts the kernel, its drivers
and the player shell, which builds an ICA and a DCA for each channel, and
the MCD212's interrupt instruction then reaches the video driver once a
field. One field's instructions as the controllers carried them out, 4793
on channel 1 and 4639 on channel 2, are the ones a separate reading of the
DRAM gives. `cdi_machine`'s own picture output shows the shell's opening
picture: the Philips and Compact Disc Interactive marks on a graded
backdrop.

With a disc image on the media port (a CD-i title, one data track), the
ROM goes to three frames before the disc label, takes the label's sector
out by DMA, goes on to the path table and the directory it names, and
then reads on: the audio processor's interrupt asked for and answered,
and some hundreds of frames with seeks between them, each landing a few
frames before a file that directory names. The first try stopped where
the driver waits for the audio processor's interrupt, which is why that
much of it is written.

The title then puts its own video program in place of the shell's: plane
B in DYUV between two lines of the field, plane A a run-length file with
a weight of zero. `cdi_machine`'s picture output shows the title's
opening mark fading in on plane B, 10 to 11 seconds after reset, and the
same words come out of a separate decoding of the DRAM by section 7.1's
rules, done before the module was written. A later run compared the two:
with the DRAM and the picture taken at the same moment, 16.7 seconds in,
all 219 lines the title shows are equal pixel for pixel to that decoding
through the weight then in force, 47, with 4924 different colours among
them. Above and below those lines the picture is the backdrop, red: the
title's own ICA loads backdrop colour 4, and later 1. Before that mark
fades in, plane A shows the same maker's mark drawn and turning, in
run-length files; that was not in the picture until those were written,
and the 219 lines' comparison is unchanged by them. The title then goes
on to a program whose ICA has both planes in CLUT7 and whose DCA puts
them in DYUV, and the picture 22 seconds in is a second mark, whole as
far as looking at it tells. From 35 seconds to the end of the
run at 60 the title reads the disc without a break and its program has
both planes as CLUT7 run-length files: an animated film, each line's list
following the one before with no reload, many of them starting on a
word's second byte. With run-length files written the film is in
`cdi_machine`'s picture. A run took the DRAM, the picture and each
plane's pixels as the module decoded them, every 50 million clocks; at
each of the 26 moments that had run-length lines, the shell's and the
first mark's among them, every such line of both planes is equal to a
separate decoding of the DRAM by section 6.2.1's rules: 219 to 280 lines
a plane, up to 117 colours on one. One disc.

Sound, on the same disc: the ROM sets TACS to channel 15 and APCR to
h0142 about twelve frames later, and stops with h0200. A run of
600 million clocks recorded every sample `cdi_machine` gave. From the
first sound on, 8.0 seconds of it, every sample is equal to a separate
decoding of the disc's channel 15 audio sectors in order (149 stereo
ones, sectors 2592 to 3184, the logo's sound and what follows it), by
the patent's rules with the module's choices: no sector dropped, no gap.
The pictures of that run are equal to those of the run before sound.
The same disc in MAME gives the logo's sound too. Against MAME's at one
fixed offset, the core's correlates at 0.9998 or better in each channel
in every half second from 0.5 to 6.5 seconds, and at 0.9976 in the
first half second; the quiet end does not compare. This checks the parts
of the layout no document gives: which byte and which four bits are a
unit's, and which units are left and right. Samples differ from MAME's
by up to about 30, which a recording from another machine's mixer
cannot settle, so the precision kept and the rounding remain choices.

A second run, of 1300 million clocks, reached the film's sound: mono at
18.9 kHz, channel 15 again. The ROM starts play before the first sector
comes, so sector 3401 plays from the moment it lands, with the delays at
zero, and is equal to the decoding from there. Each sector after it
comes as the one before ends, and at the first join the last sample is
given once and two silent samples follow, about 50 microseconds; from
then on sectors 3417 to 4089, 43 of them and 9 seconds, are equal to the
decoding sample for sample and follow one another with no gap. Whether
a player gives the same break is not known.

Double resolution: in 1300 million clocks of the title no coding method
load chooses CLUT4 or RGB555 (only off, CLUT8, CLUT7 and DYUV), and CM is
never set, by a DCR write or by a display-parameters instruction (only
h70000000, h78000400 and h78000402 are loaded). Its 26 pictures and its sound are the same, byte for byte, with
768 pixels a line as with 384, and with RGB555 written. Only this title
has been run, so nothing here comes from a disc that uses CLUT4 or RGB555.

Backgammon, a second title, shows no CLUT4 or RGB555 in its first film.
The film's video sectors have a coding byte of 0, which reads as CLUT4,
but their bytes cluster at 0 and hF; in six of MAME's pictures of the
film no pixel pair has two different halves; and the core plays the film
as MAME does loading only CLUT7 and DYUV methods, with CM never set. So
the byte is taken as unset there. The rest of the disc is not checked.

The bumper stopped the core at first: after the player's start screen the picture stayed black while the ROM
played the whole of its first film, the AIM bumper, to the end of the
file and beyond, with both planes' weights left at 0. The ROM took every
data sector by DMA but never heard of the audio ones, which went
straight to the ADPCM buffers, and one of them carries the file's only
trigger bit. Given the audio sectors' subheaders with the data
interrupt, the ROM reads each, takes nothing by DMA and gives the buffer
back, which it has no reason to do unless the chip gives them, and the
bumper plays: in 620 million clocks the core's pictures follow MAME's
through the folding plane, the disc and the AIM logo to "A
Philips/PolyGram Company". The title's 26 pictures and its sound are
unchanged by it, byte for byte. This is a choice from one disc's
behaviour, not from a document.

Past the bumper, in 2000 million clocks, the core shows what MAME shows:
the Capitol Disc Interactive logo, the title, and the Choose Play Mode
menu, which it holds with the pointer idle. Each displayed line starts
384 bytes after the one before, all 280 of them; MAME's snapshot spreads
those lines over about 288 rows, most extra rows a blend of their
neighbours, so it is compared row by row with the MAME row nearest each:
93% of the menu's pixels within 8 of MAME's, the mean difference 3.5,
the rest at blended edges. The bumper's sound is its file's 192 audio
sectors of channel 15, 8-bit mono at 37.8 kHz (coding h10). With level A
written, a run of 650 million clocks gives 387072 samples, 10.2 seconds,
every one equal to a separate decoding of those sectors in order by the
Green Book's rules with the module's choices, no sector dropped and no
gap. Against MAME's recording at one fixed offset the core's correlates
at 0.999 or better in every half second from 0 to 7.5 seconds, falling
to 0.96 in the quiet fade at the end; MAME's is 0.4% quieter and about 20
higher, with the rest under 80, which as before a recording from another
machine's mixer cannot settle. After the bumper the ROM selects no audio
channel at all, and the menu gives no sound.

Played with the pointer, through Person vs Machine, Novice, silver, Play
All and Start Game, the core shows what MAME shows on every screen, then
the cartoon and the board. The Choose Music screen is where the h78 bit
below was found: before it, the Composer and Playlist lists were empty,
and on the Exit path the core held the last credits page where MAME goes
on to the copyright warning, which is the same CLUT4 plane. Both now show.
The music is a sound map. The game reads the music file's two data
sectors, then plays the file as data, taking only channel 12 (one of its
15 interleaved pieces) into memory, and feeds that to the ADPCM buffers
itself: A_SHDW h1800 (stereo, 18.9 kHz) before each buffer, BMAN, then
APCR h0140. The core played the first two buffers and stopped there, as
it raised no interrupt when a buffer had been played, and played them in
the last disc sector's format. After the copyright warning the game
ends, and with it the last process; the ROM's "Fatal System Error;
rebooting system" path sends h88 to the slave and waits for the reset.
The core's screen stayed dark there, as the stand-in ignored the byte.
It now resets the player, and the 490 boots again, starts the disc and
comes back to the game's first menu.

With the DRAM in the slots of figure 4-1, three runs give the same
pictures and sound, byte for byte, from a DRAM that answers in its next
clock and one two clocks slower: Hotel Mario to 1300 million clocks,
Backgammon played into a game with its music to 5200 million, and
Backgammon's Exit path through the reset and the second boot to 3700
million. No slot is missed, and no line's fetches are still open when
the next line starts. Before the slots a DRAM two clocks slow lost the
right of the DYUV and CLUT4 pictures. The processor now waits for its
slot during the display, so both titles run a little later than before:
their sound is the same, starting 0.7 and 0.9 seconds later. After the
reset the second boot's sound is equal to the first's, 59.2 seconds on.
The run with the slots was not compared with the older game run, whose
files are lost.

On `cdi_core`, with the DRAM and the ROM in the DE25's SDRAM model at 90
MHz (the controller, the DE25 PHY and timing-checking chips), the three
runs go as far: Hotel Mario 1300 million clocks, Backgammon into a game
5200 million and its Exit path 3700 million. No channel slot is late
(the latest has its words in on its 9th clock), no line's fetches are open
at the next line, the chips see no timing violation, and every refresh is
in the MCD212's window. The processor waits for about 0.5% of its clocks.
The pointer's clicks land where they did, and the last pictures of both
Backgammon runs are byte for byte the reference runs'. Of the pictures
kept every 5 or 10 million clocks, 63 of 77, 127 of 155 and 96 of 125 are
byte for byte among the core's; the rest are the same screens caught at
another step of an animation or a fade (those of Hotel Mario are the ones
a DRAM three clocks slow gives too). Sound, compared a second at a time:
every second of Hotel Mario's and the Exit path's is the reference's
samples, later by 12 to 801 samples; in Backgammon's game 88 of 101
seconds are, and in 13 seconds of its music (142-171 s) a few short
stretches differ, close in value and joining the reference again within
about a thousand samples, as an ADPCM decoder started from another
history would. Why is not yet known: it may be a buffer the processor now
fills a little later.

Getting there took four changes, each found by a channel slot late on
this ROM: the ROM alone in its own SDRAM chip, so a ROM read never closes
a DRAM row; requests with the controller a memory clock after they are
made, not a machine clock; no processor read and no ROM read sent while
`ram_soon` is up (the controller takes requests in order, so a read
changing row just before a channel slot held the channel's words up),
with the ROM's acknowledge held for its word; and the refresh window to
the 11th clock (Backgammon's two planes left the old window shut until
the controller had to refresh in a channel slot). With the ROM in the
DRAM's chip and nothing else changed, no slot is late, but the processor
waits for ROM words about four times as long.

With the FMV board's port driven flat out from the core bench (a request
every clock it is taken, reads and writes in runs of 1 to 15 halfwords at
random places, or every one a row change), with both planes shown and the
processor busy, no channel slot is late (the latest still has its words in
on its 9th clock), no refresh starts outside a window, and every word the
board reads back is the one written. The board's port takes 0.39 requests
a machine clock in the lines shown in runs, and 0.11 when every request
changes row. The bench drives the port as a machine-clock register does:
it puts a request just after the machine's edge and takes `brd_ready` just
before the next, as `cdi_fmv_memory` does, so the port's ready is decided
on the memory side's fresh edge and taken with on that same edge. `CDI_SEED` varies the bench's traffic (1, 7, 99, 1234 and 4242 pass). Getting there took: the board's rows in banks of their own;
nothing from the board while a channel asks, as it would queue ahead of the
channel's words; near a slot only requests in an open row, as a row change
then could not finish in time; one row change at a time; and the refresh
window ending at the near point, as a refresh the board held back to the
window's end, with a row to change after it, made the slot late.

Region control: in 1250 million clocks the title loads no region register
with anything in it, but the player's own start screen does, with the
disc in. From about 3 seconds channel 2's DCA loads region registers on
each line that change plane B's weight at double-resolution places 64,
224, 276 and 488, with the planes mixed. Against the run before region
control, the picture changes in columns 64 to 223 and 276 to 487 and
nowhere else: the Options button and the Philips logo's box, whose edges
those places are. Inside them plane B's weight goes to 0 and then to 18
for about 1.2 seconds, so both go dark and then stay dimmed until the
screen clears for the disc; before region control they stayed at full
brightness. Over the whole run, 26 pictures 50 million clocks apart, this
is the one picture that region control changes. No reference picture of this screen was found: MAME's
`cdimono1` runs another ROM that does not show it, and its `cdi490a`
machine stops at once with an exception, cause not found: this ROM is not
the dump it expects and two of its FMV ROMs were stand-ins.

The same disc was then run in MAME 0.276's `cdimono1` machine, a
different player's board with its own ROM, as a picture to compare with:
only its pictures were looked at, not its source. MAME's were taken
every half second. Of four of the film's pictures from `cdi_machine`,
two are equal to one of MAME's pixel for pixel in every line but the
first; the other two differ from the nearest in about one pixel in
eighty, which may be the film moving between MAME's samples and was not
followed up. The first line is the backdrop in both, at different
levels: 135 here for a half-brightness blue, 122 there. MAME shows the
red bars above and below the first mark too, darker than here. Of four
pictures of the first mark's run-length part, one is equal to one of
MAME's in all of the 200 lines between the bars, one differs in 918
pixels, and two, taken while it turns or fades, were not matched. The second mark, in DYUV on plane A at a weight of 63, is the
same picture as MAME's to look at and differs from it in 106,259 of
its 107,136 pixels, by one to three levels of a component in most and
by up to 55 where the colour changes sharply. A separate
decoding of the DRAM, which gives `cdi_machine`'s picture exactly as
section 7.1 is written here, gives MAME's exactly, all 279 lines, when
four things are changed, and with any one of them left out differs in
5,014 pixels or more:

- the pair's first pixel has the mean of its U and V and the pair
  before's, and the second has the pair's own. Section 7.1 has the first
  pixel with its own and the second "interpolated from the first and
  third", and figure 7-1 has the word's U and V with the index of its
  first Y, as here: MAME's colour is one pixel to the right of the data
  sheet's;
- each product of the equations is divided by 256 and cut towards zero
  on its own. The data sheet divides the sum and takes "the greatest
  integer less than or equal", as here;
- all eight bits come out. The data sheet gives "only the most
  significant 7 bits", as here;
- nothing comes out below 16. Section 8's mixing limits at 0, as here.

The mean is rounded down in both, which the data sheet does not say. The
same four changes give two of MAME's pictures of the first mark exactly
too, all 219 lines of plane B, at weights of 23 and 57 as it fades;
without the fourth, 1,264 pixels differ. So the differences are MAME's
departures from the data sheet's words, and the module stays with the
data sheet. Whether a player's picture is the data sheet's or MAME's in
these four is not known without a player. In the data sheet's equation
for green the sign before the 86 is missing in print; it is taken as
minus, and MAME's green agrees.

The shell opens its pointer on channel B and never sets channel A's mask.
The first pointer was then moved to three places in turn. Each time the
cursor position the ROM writes into its ICA is what its driver's
arithmetic gives for the packet: X 191, 575 and 143 for a quarter, three
quarters and three sixteenths across, and Y 209, 69 and 227 (half the
driver's figure) for three quarters, a quarter and thirteen sixteenths
down. Before any of that, 2.3 seconds after reset and with no button
pressed, the shell turns the cursor on at X 640, Y 195 and shows its
Options button; with the drive silent, as it was before the stand-in was
written, it did that only at the first press. With the button pressed at
the first place, which is on no button, the word OPEN appears and the
backdrop's colours change; the tray stays shut.
With the button pressed at the third place, which is inside Options, the
shell draws its options screen: CD-Audio, General, Time and Date, Storage
and Exit. The same ROM with the 60 Hz reply sets FD in DCR1 and gives 240
lines; that run was not taken past the first press. The pictures were
looked at, not compared value by value with anything. One run each, with
one bench, by the author of both.

The boot needed three corrections on the way: the 68070's UART enable (see that
README), the board's device block, and PA reading one without interlace.
This is not a test in this repository, and the bench is not here: it needs
the ROM.

## Choices

The data sheet leaves these open. Each is a marked `CHOICE` in the RTL:

- Nothing is selected at `h500000`-`h7FFFFF`, which table 3-1 leaves out.
- The watchdog watches every cycle, selected or not, and ends one at the
  second line start after it began.
- Table 3-2 gives the ROM delay as "11 >= 12" clocks and so on. The
  acknowledge comes in the 12th, 4th, 6th, 8th or 10th clock of the request.
- The DRAM is shared in the slots of figure 4-1: while a controller
  fetches or a line's pixels are read, periods of 32 clocks, channel 1's
  slot of 11 (a burst of up to four words, ending at a DRAM row's end by
  table 4-2: 512 words, or 1024 with TD set), a system slot of 5, channel 2's, another system slot. A
  channel slot whose channel has nothing to read is not given to anything
  else. The rest of the time the DRAM runs free and a system access starts
  when asked for, 5 clocks long. Channel 1's slot comes first and a period
  starts on an even cycle of the line; the refresh slots of figure 4-2 are
  left to the memory, which refreshes when `ram_refresh` lets it (below); a
  run-length line is read in its channel's slots like a bitmap, though the
  data sheet counts run-length files as free-running.
- Each channel slot takes its words on its last clock, however soon the
  memory answered, so its four words need only be back within 10 clocks.
  `ram_late` is set if they ever are not, and the slot then waits for
  them: the picture may then be wrong.
- A system slot answers the processor on its fifth clock. A write asks on
  the slot's first clock. A read goes to the memory as soon as the
  processor asks and the port is free (no request asking and no channel
  words still to come), often well before its slot. If the word is not back
  by the fifth clock the slot still ends then, so the channel slots keep
  their times, and the processor waits and is answered when the word comes;
  `ram_wait` is up for each clock it waits. A DRAM is never that late, so
  this is for memory slower than the part's, such as SDRAM: the processor
  then runs a little slower than on a CDI 490, and the picture and sound
  keep their times. In grid time a read does not ask on clocks 12-15 of a
  cycle, while `ram_soon` says a channel slot may start: a memory slow to
  change rows would still be busy with it when the channel asks. The read is
  answered in the next system slot all the same, as the slot under way was
  decided on clock 10.
- `ram_refresh` is up while a refresh of about four clocks started now would
  make no channel word late: in display time on the 2nd to 11th clocks of
  a cycle once the channel's words are back, and otherwise while the
  processor asks for nothing. A refresh then delays at most a processor
  read, which waits, or a write in the system slot, still answered on the
  slot's 5th clock. With SDRAM a channel's words are back on the 8th to
  10th clock, so a window ending on the 9th was too seldom open: the
  controller then had to refresh when it was owed 8, in a channel slot.
- `ram_near` is up from a display cycle's 8th clock, and `ram_channel`
  while a channel slot asks for its words: for the FMV board's requests,
  which `cdi_memory` sends only in a row already open while `ram_near` is
  up and not at all while `ram_soon` or `ram_channel` is (a request of the
  board's sent after the channel's goes to the controller after it, so it
  cannot make the channel late).
- A ROM read is held past its count of clocks until the memory says the
  word is there (`rom_ready`); a ROM chip says so at once. This is for a
  ROM in SDRAM: the processor then waits (`rom_wait`), and never reads a
  wrong word.
- In `cdi_core`, nothing answers the MCD212's CSIO (`h4FFC00`-`h4FFFDF`):
  no device there is known on the CDI 490, and the watchdog ends such a
  cycle.
- Only word accesses count toward the four of the memory swap.
- Write-only registers and unused status bits read zero.
- The line and field counters run from reset whether or not DE is set. The
  start-up sequence in section 3.2 waits on DA before it sets DE.
- An interlaced frame is a field of J lines and one of J + 1. The half lines
  of table 5-7 are not modelled.
- PA is one without interlace. The data sheet gives it for interlace alone;
  table 5-8 gives non-interlace the odd field's ICA pointer, and the CDI
  490's video driver waits for PA to be one with interlace off.
- The picture is one line late: a line's pixels are read and decoded in
  that line's time, after its DCA, and shown in the next. Each plane needs
  192 words of the DRAM in a line for 384 pixels, read in its channel's
  slots into a queue of eight words; what is not read in time shows the
  backdrop. A controller's slot reads four words from where it is
  fetching, which it takes while it asks for them in order.
- The rest of what the picture leaves open (reset values, the levels of
  the sixteen fixed colours, how the mix rounds, register bits the tables
  do not name) is listed in `cdi_mcd212_picture.sv`.
- A field starts at line 0 and its ICA with it; the ICA is ended a line
  before DA rises if nothing stopped it. A line's DCA runs after its display, as
  figure 4-2 draws it, and what it loads is for the following line, as the
  data sheet says of a video start address reloaded there. The 490's ROM
  is written for that: its shell's ICA makes both planes transparent, so
  the first line is the backdrop, and the first DCA line turns the planes
  on and carries the second bitmap line's address; channel 2's table has
  each line's address a DCA line early in the same way. An earlier state
  of this core ran each DCA before its own line, on a misreading of the
  channel 2 table; the shell's second screen then showed a line of memory
  past the bitmap at the bottom. The DCA's pointer is loaded from the
  DCP register as the field starts. The rest
  of what section 5.4 leaves open is listed in the two modules.
- DA is up for the K active lines of tables 5-6 and 5-7 and no others. The
  data sheet says only that it is the vertical display active information.
- The 68070's timer period is 192 clocks: 96 of its own, at half the
  MCD212's CLK. The 490's timer driver loads 1458, 1562 or 1573 periods for
  its 10 ms tick, which fits 28, 30 and 30.2097 MHz.
- `clk` is the MCD212's CLK and the processor runs on the same clock. The
  processor has no instruction timing of its own.
- `reset` is the system reset. The MCD212's own RSTOUT and HALT, held for
  eight frames after RSTIN, are not modelled, and the processor's RESET
  instruction does not reach the MCD212.
- An interrupt acknowledge cycle is kept from the MCD212, so the watchdog
  does not end one that nothing answers.

Where the data sheet disagrees with itself:

- Section 3.6 and table 9-3 say DI1 set to 1 keeps IT1 from the INT pin.
  The text under table 9-7 says INT goes low "if the DI1 bit is set to 1".
  The first two are followed.
- Section 5.2 says FD and ST affect the display only without interlace;
  table 5-7 gives interlaced timings that vary with both. The table is
  followed.
- The PA bit's text names an "interlace field repeat mode" that table 5-3
  does not have. SM alone selects interlace here.
- Table 5-16 says NR clear means "one region flag is used"; table 5-31's RF
  bit, "only valid if the NR bit ... is 0", and figure 8-4 let it set
  either. The second pair is followed.
- The table of contents gives the region control registers as hC0-hD7 and
  the backdrop as hC8; their sections give hD0-hD7 and hD8, followed here.
- Figure 7-2 labels both of CLUT4's sixteen-colour ranges "PLANE A", one
  for each channel; the one in bank 2 is taken to be plane B's, as for
  CLUT7.
- Section 6.2.2 says a 3-bit colour has "a 0 in the MSB" above it; figure
  6-4 draws bit 3 of the byte as 1 for a single pair and 0 for a run. Bit 3
  is not looked at: the fourth bit is always 0, as the Green Book has it
  (V.4.4.8: "the most significant bit set to 0 by the decoder").

The data sheet does not say how RGB555 takes its pixels from the two
channels. The Green Book's chapter V (V.4.4.4) does: the 16-bit pixel "is
split into two halves, upper and lower, the first in image store 0 and the
second in image store 1". Store 0 is taken to be channel 1's, as path 0 is
plane A: T, red and green's top two bits come from channel 1. The Green
Book also gives the transparency bit to RGB555 pixels only (V.5.7.2.1) and
the colour key to CLUT pixels only, "not RGB555 or DYUV" (V.5.7.2.2), as
written here.

The MCD212 and the Green Book disagree on where the load display
parameters instruction (h78) says four bits a pixel: table 5-12 has CM in
bit 4, the Green Book (V.4.6.1) a two-bit BP field in bits 9-8, with a 1
in bit 10. The title loads h78000400 and h78000402, so it writes the Green
Book's form, bit 10 and all, which agrees with the MCD212's in bits 3-0.
Backgammon settles it for bit 8: its Choose Music screen loads h78000500
for plane B's lists, with C0 selecting CLUT4 (1011) for plane B, and in
MAME the lists show. With CM from bit 4 alone the core showed that band
transparent. CM is taken from bit 8 or bit 4: bit 8 because a disc made
for real players uses it, bit 4 because table 5-12 says so, which no disc
seen contradicts.

## Verification

`make sim-fes-cdi` runs these Verilator benches.

`mcd212` drives `cdi_mcd212` as the bus master and checks it against the data
sheet's tables: the four swapped accesses and the fifth; every row of the
address map; the five ROM delays; the DRAM bank map for both device types
and a bank that is not fitted; the line length, lines in a field and active
lines for four modes; DA and PA in the status register; interlace; the
watchdog off and on with its flag; the interrupt bits and both disables,
raised by interrupt instructions; byte accesses to the registers and during
the swap; an ICA through a jump to its stop with each register it loads; a
DCA line by line with the eight and sixteen instruction limits and the two
instructions that differ from the ICA's; the even field's ICA on both
channels at once; channel 2's DCA and registers alone; an ICA that never stops, ended by the active lines, with
the processor reading and writing the DRAM throughout, again with a DRAM
four clocks slow; a status read in each clock around an interrupt
instruction; and the picture, set up through both ICAs: its size and sync
widths at 50 Hz and 30 MHz and at 60 Hz and 28 MHz, plane A and plane B
through the CLUT, the colour key, its mask and five transparency codes,
both plane orders, mixing with two weights, the backdrop, CLUT8 against
CLUT7, CLUT4 with CM clear, the cursor's pattern at both widths with its
colour and blink, lines following on and a DCA reload of the video start,
the picture whole while the processor uses the DRAM, with an access for
it at least every 16 clocks, the same picture with a DRAM one, two, four
and five clocks slower (from four the processor waits for some words, and
at three a read asked for once the port is free is still answered at its
slot's end in 12 or more of 16 places, where one asked for only in its
slot is in 1), a memory that refreshes for four clocks at
every chance `ram_refresh` gives it with no slot missed and a window at
least every 22 clocks, and, running free, a word a clock late answered a
clock late. Double
resolution is checked against sections 5.2, 6.2.2 and 7.2 restated in the
bench, every one of the 768 pixels of two or three lines, with each of the
256 CLUT entries a colour of its own: a CLUT4 bitmap on each plane alone,
over and under a CLUT7 plane at normal resolution, over and under a DYUV
plane on either plane, over the other in CLUT4, and mixed with each; run-length files of
pixel pairs on each plane, with bit 3 of their bytes either way, runs cut
at the line's width and runs to the end; CM and the coding method
disagreeing, both ways, on each plane, in bitmap and run-length files; and both planes in
CLUT4 with a DRAM a clock slow. RGB555 is checked the same way against
section 7.3, figure 7-4 and the Green Book's split: two lines of random
pixels, with plane A in CLUT7 or CLUT8's code and hidden; never
transparent, transparent where T is set and where it is clear, the colour
key false with every colour masked, region flag 0, and mixed with a
weight; either CM bit set or a run-length file on either channel; and a
DRAM a clock slow; and codes 2 and 10 on a CLUT7 plane, which has no
transparency bit. It fails if the two bytes are swapped, if T is ignored,
if T is seen on a CLUT plane, if the colour key can be true, if the pixel goes through the CLUT, if plane
A shows, if channel 1's address does not advance, if the colour fields are
a bit out, or if a CM bit or a run-length file is allowed. Double
resolution fails if a byte's two nibbles are
swapped, if plane B's sixteen colours come from bank 0, if a pixel at
normal resolution is not shown twice, if DYUV steps at each of the 768,
if bit 3 of a pair is looked at, if CM set allows another method on
either plane, or if
only every other pixel is shown. Region
control is checked against section 8.1 and tables 5-31 and 5-32 restated in
the bench, each register acting at its own double-resolution pixel: ten sets
of the eight registers, half with NR clear and half set: two aimed at the
line's edges (places 0, 1, 2, 766, 767 and 768), two
with ends in the middle of a run before registers that would act and a
first register at 1023, which no pixel reaches, and six random, with
places repeated and already passed and every operation, the seven N.U.
ones among them; registers 0-3 loaded by channel 1 and 4-7 by channel 2. Plane A is
red or its key colour and plane B blue or its key colour, pixel by pixel,
on two lines, and each set is shown seventeen ways: each plane under each
of the eight transparency codes that look at a region flag, and the two
mixed, so that both flags, both keys and both weights decide pixels. The
bench fails if an N.U. operation changes a flag, if NR set swaps the flags,
if RF is ignored, if plane B's weight is not changed, if `0000` does not
end a run, if a register acts at the odd place beside its own, if the flags are not reset at
a line, or if plane A's weight is not changed. Channel 2's load ignored for
channel 1's at the same moment is not checked: the bench cannot make the
two land together.

`m48t08` checks `cdi_m48t08` against its data sheet: the RAM beside the
clock's eight bytes; counting through the minute, hour, day, month and year,
with February in 1993, 1996 and year 00; the registers held by R while the
clock goes on; the clock loaded when W is cleared; ST stopping it; and the
bits that read back.

`hc05i8_host` checks `cdi_hc05i8_host` against Motorola's section 10, each
channel in turn: the FIFOs' order and their status bits at one, three and
four bytes; a fifth byte lost with its overrun flag, and what clears it; the
interrupt bits in both modes, the masks and the request; a disabled
channel; and FCLR.

`slave` checks `cdi_slave` as the ROM uses it: a query's reply at 50 and
60 Hz, with and without the interrupt mask; a reply read three bytes at a
time, as the ROM's driver does, with the next one whole after it; commands
that are not queries; boot's bytes on channels A and B never finding the
FIFO full; FCLR; each pointer's packet bit for bit, and where the ROM's
arithmetic, restated in the bench, puts it; the rest between packets; a
pointer leaving the picture; the two ports apart and with a reply at once;
on each port as a relative device, a packet's bytes and the movement the ROM
reads from them, movement added up in the rest and none lost when it is more
than a packet carries, a click shorter than the rest, and a held button sent
once; and the drive's channel both ways.

`pointer` checks `cdi_pointer`: a mouse report's movement and buttons, each
pad's movements at the packets' rate and their three speeds, opposite
directions, the buttons, and the mouse and first pad together.

For DYUV, the bench holds section 7.1's rules restated and compares every
pixel of two lines of pseudo-random data on each plane, from two start
values on plane A, with pixels inside and outside the limits; and it
checks that a coding method a DCA loads is the following line's, as a
reloaded video start is. The choice in DYUV (the mean rounded down) and
the reading of "the most significant 7 bits" as the lowest bit cleared
are in the bench's restatement as they are in the module, so the bench
does not test them.

For run-length files, the bench holds section 6.2.1's rules restated and
makes its own lists of single pixels, counted runs and runs to the line's
end. It compares every pixel of six lines of plane A that follow one
another with no reload, some starting on a word's second byte, one of them
with no count of zero and its last run cut at the width; of two lines a
DCA's reload points at; of three lines of plane B alone and under plane
A's bitmap; and of lines of single pixels on both planes at once, the most
bytes a line can have, also with a DRAM a clock slow and the processor in
it. What happens after a line that fills its width with no count of zero
is a choice, and the restatement has it as the module does.

`cd` checks the drive stand-in and the MCD221 together through the slave,
as the ROM drives them, with a disc of the bench's own: the status, start
and kind packets, the tray, a seek with its two status packets, a sector
in the data buffer without its sync and whole, its Q, the flags, the
interrupt and its clearing, 1024 words taken by DMA as the ROM takes a
sector, the next frame a frame time later in the other buffers, hold and
go on, decoding off, stop, a seek given while storage still owes a frame asked
for before it (the arrival waits for that frame, and the first sector read is
the one named), words into the chip by DMA, the table of
contents' four Q frames, the track's last sector and the lead-out after
it, and the audio processor's answer. Its disc also has seven regions of
audio sectors with random sound groups, stereo and mono at 37.8 and
18.9 kHz, and 8-bit stereo and mono at 37.8 kHz: an audio sector of a TACS channel gives the host its subheader in a data
buffer, with ISR bit 0, and its Q, and lands in an ADPCM buffer; every sector played comes out whole and equal to
the decoder restated in the bench from the patent with the module's
choices, one after another when sectors come as fast as they play; a
sector that comes with both buffers full is dropped and silence is played
where it would have been; stopping empties the buffers and gives silence.
Sound the host writes into the ADPCM buffers, three sectors' sound in
three formats (stereo 18.9 kHz, mono 37.8 kHz, 8-bit mono) each with its
A_SHDW, played from buffer 0 and refilled on each interrupt, gives ISR
bit 1 and the emptied buffer in BMAN each time, and all three sectors
exact and one after another; this is where an 18.9 kHz sample before a
change of rate was found to lose its second giving.
The bench's frame is 12000 clocks: the module needs 16 clocks a sample.

`machine` runs a program of this bench's own from the ROM: reset vectors
through the swap, all four DRAM quarters, an absent address ending in the
processor's bus-error exception with the flag set in the MCD212, the
start-up sequence followed by polling DA, a board device at `h330001`
that the DRAM under it does not see, the non-volatile RAM on the even
addresses at `h320010`, repeating at `h324010`, the MCD221's identification register, and a query to the slave
whose reply arrives through one level 2 autovectored interrupt. A second program puts a backdrop colour and an interrupt
instruction in the ICA, takes the interrupt as level 5 through vector 61,
and the machine's picture is that colour. A third sends h88 on the
slave's channel C and boots twice, with the vectors from the ROM again
and the slave's mask cleared; on channel A the same byte does nothing.

`player` runs `cdi_490` on the same SDRAM: the board's memories and ROM through
the slot, its timer's period, its field status bit once a field, the 490's
switch between the MCD212's picture and the board's border, and h88 on the
slave's channel C, which stops the board's timer and keeps its memory.

`core` runs `cdi_core` on the DE25's board SDRAM: the shared `fes_sdram`
bench with the real DE25 PHY and two timing-checking chips at 90 MHz, CAS 3,
the machine at 30 MHz with its edges on the memory clock's. The ROM goes in
through the load port; its program reads and writes both banks by word and
by byte, reads ROM words and bytes, fills a CLUT8 bitmap and shows it on
plane A in front of plane B (in plane A's SDRAM bank, another row, so that
each channel's burst changes row), keeps the DRAM busy for 3000 copies while both
channels fetch every line, then runs a chain of code blocks 8K bytes apart
in the ROM, each reading a word 2K bytes on in the DRAM, so that the ROM and
the DRAM change rows at every step. Each value read is right, every ROM
word the processor is given is the ROM's, every active pixel is the
bitmap's colour, every channel slot has its words in by its 9th clock (one
to spare), the queue never overruns, the chips see no timing violation,
every refresh starts inside the MCD212's window and none had to start
outside it, and refresh keeps up.
These changes fail it: a refresh at any time, a processor read asked
while `ram_soon` is up (a channel slot's words late), a ROM read answered
before its word is there, the ROM byte or a byte read from the wrong half,
a byte written to the wrong lane, the ROM word kept for any address, and
words given every memory clock. Two are not caught here, though each
made a channel slot late with the 490's own ROM (below): a ROM read sent
while `ram_soon` is up, which the program cannot line up with a channel's
own row change, and the refresh window ending on the 9th clock, which the
program's picture leaves open in each line's blanking. A reset that keeps the ROM word is not caught either: that
needs a reloaded ROM that differs at the word kept. The read sample time is
the 100 MHz CAS 3 row's, not measured at 90 MHz.

Not tested: the CD path through `cdi_machine` in a repository bench (the
68070's DMA channel with the MCD221, and INT2N); the pointers through
`cdi_machine` in a repository bench;
interlace in the picture; the DCA changing a CLUT entry or a
register between lines; `cdi_machine`'s picture beyond one backdrop colour; an odd byte address in the
non-volatile RAM's block, which nothing answers; and the clock counting
inside the machine.

These are host simulations. They establish no timing, area or hardware
behaviour; the DE25 lane's README has what builds and kits have shown. No
Philips ROM runs in them.

## Sources

Read for this, with SHA-256 of the copy read:

- Motorola, *MCD212 Video Decoder and System Controller*, revision 0, 87
  pages (<http://www.icdia.co.uk/docs/mcd212rev0.pdf>,
  `fac8b26b1830bd7899245c6f0bd56d2c42991ac80a3960578ff16dc7b1bb5947`).
  Sections 3, 4.1, 5.3 and 9.1; tables 3-1, 3-2, 4-1, 5-5, 5-6 and 9-2 to
  9-8 were read from the page images, not from extracted text.

For the clock and non-volatile RAM: SGS-Thomson, *M48T08, M48T18* data
sheet (<http://www.icdia.co.uk/docs/m48t08.pdf>,
`fccd50a5c00109c94ff7e16fae896e9be96c729e54a23c7525379641e154b9aa`).

For the slave processor: Motorola, *MC68HC05i8 advance information*
(<http://www.icdia.co.uk/docs/mc68hc05i8ai.pdf>,
`3d54dc007b934a67cb862929b16221c8766da25525be4084c90468cbbec8324a`), section
10, read from the page images.

For the board:

- The system ROMs of a CDI 490 (`0708ec2cbe0528f7511ab2bc84526457e7f6c2bd7d9ca377f969b295d05a0945`)
  with its digital-video ROM (`e3131518b608fe444e03828db91ed05f0c5065a482b2635ce982e27e0ff93ff8`),
  and of the 220 family (`5987947cb6b9330459ffba59bee44bd843134fe91baccb39d11cf9bf99fb4613`,
  `fd123e66beadaf844cb220a44166ea33f9fd0d64bafb9e6399febff445429db2`,
  `24e388c72df21237a89d8d775d41a90208af24c4112c61429b8e47f190ac18c6`),
  supplied by the owner. SHA-256 of each file; the files are not here.
- Philips, *CD-i 210 /20 /25 service manual*
  (<https://archive.org/details/cd-i-210-20-25-service-manual>,
  `e9e718bd4b1ebf49000a43a77fa026c6c3b38a9048a8a1ef96689006f7d27acf`): the
  processor's circuit diagram, the decoder and the signal list of a
  different board, read from the page images.
- Philips Media fax, *MonoII Player Status*, 9 February 1994
  (<http://www.icdia.co.uk/docs/mono2status.zip>,
  `082a8e67d7f4f114d27cc98f222b5a506c50e9d085b7adb86552f5ca7112b969` for the
  PDF inside): the three Philips main boards and their parts.
- Motorola technical summaries for the MCD221
  (<http://www.icdia.co.uk/docs/mcd221tsrev0.pdf>,
  `a9939eb7e0e9c42b1add2723addca1b118499aa4023ad941bbcce5a5b6e462c9`), the
  MCD270 (<http://www.icdia.co.uk/docs/mcd270ts.pdf>,
  `cf9583fb9725139c9b04a335178cab4ef4ead3d3cb4d64d473e45a5cef13e95f`) and
  the MCD251 (<http://www.icdia.co.uk/docs/mcd251ts.pdf>,
  `fbf214d5c167459aad69d9e19cf1973358b689203c69e68eb3a09058667d8ba2`), and
  application note AN1244, *A Single Board CD-i Player with MPEG*, in the
  1995 data book below: Motorola's own board with an MC68341, not a Philips
  player. Not yet used.
- Philips' US patent 5,483,619, *Method and apparatus for editing an audio
  signal* (<https://patents.google.com/patent/US5483619A/en>, page images
  from <https://image-ppubs.uspto.gov/dirsearch-public/print/downloadPdf/5483619>,
  `c2ab439de3aef954054e0f9f55f78af1d8e81c8ff822ee5c19146a318f14412d`),
  columns 5 to 7, figure 2 and table 1: the CD-i ADPCM decoder, its gains,
  its four filters' coefficients, the sound unit of 28 words and the
  delays set to zero at the start. Read from the page images.
- Pioneer's US patent 5,336,844, *Information storage medium and apparatus
  for reproducing information therefrom*
  (<https://patents.google.com/patent/US5336844A/en>, page images from
  <https://image-ppubs.uspto.gov/dirsearch-public/print/downloadPdf/5336844>,
  `d580b60cbb1c6f088b33b8249be2fffa4b9e3a250886d23a4be4c986e14db80a`),
  figures 3 and 5: an audio sector's 18 sound groups of 128 bytes, each a
  16-byte parameter part and 112 bytes of samples, and the levels' rates.

Read and found not to settle the open points:

- Motorola application note AN492/D, *A video display board for CD-i
  development* (<http://www.icdia.co.uk/docs/an492d.pdf>,
  `6b8b6e10278c1caafafd0afe3fddef0d721d2ce65d43b231b49228803a21f095`). Its
  board gives the MCD212's interrupt a programmable level; it is not a
  player.
- Motorola, *Multimedia Device Data* (1995), the MCD212 technical summary
  (<https://bitsavers.org/components/motorola/_dataBooks/1995_Motorola_Multimedia_Device_Data.pdf>,
  `e7e95a6e49e0bd75bc115dba6e23d1f31e700a292abe7efd96596e584f4d1730`). Its
  CD-i example is Motorola's own chip set (MC68341, MCD221, an HC05), not a
  Philips player.

Fetched from the same site and not yet used:

- *Technical Training Manual, Philips CDI910*
  (<http://www.icdia.co.uk/techdocs/tech_training_cdi910.pdf>,
  `71f98fcd453b5fbc4e48a662589e847a630e2e39875ca62896d890d56e3ff484`). It
  describes a board with two video system controllers, not an MCD212.
- *CDI 605 technical documentation*
  (<http://www.icdia.co.uk/techdocs/cdi605_techdoc.pdf>,
  `00f4b338945b426e68158dc0df650f4bbca34528ffd500b88cb81e83926a0d99`) and
  *CDI660/CDI670 technical documentation*
  (<http://www.icdia.co.uk/techdocs/cdi660_cdi670_techdoc.pdf>,
  `7ba23b025795e53c26a24af6d44cd8614e724d18ebdc23028ab6eee95ccf3553`).
- The cdichips repository (<https://github.com/cdifan/cdichips>, commit
  `c1cf836421146bc20b2972d8ee7f608da39030a0`), `mcd221ciap.md` and
  `mc6805ikat.md`. They are an emulator author's notes from reverse
  engineering the same driver, not a manufacturer's document, and state
  no licence; nothing is copied from them, and they are used as a second
  reading beside this project's own. No emulator source was read.
- Philips, *CDI 470 service manual*, 4822 725 24768
  (<http://icdia.co.uk/svcmanuals/cdi470.pdf>,
  `d787d5ea8f2cf75926e3d82086bf22933fdf1021b6ea163652e05b756b84b728`, 34
  scanned pages): the short descriptions of the parts in section 6.1 (the
  IKAT is an MC68HC05i8 that is servo and slave processor in one, the CIAP
  is version 1.5, the CD7 is the servo and decoder), and the low-level test
  in section 5.1 with the identification register's values and the IKAT
  release number's example. The 490's own manual was not found; the ROM's
  `csd_470` is the reason this one is taken to describe its board.
- *Pointing devices* (<http://www.icdia.co.uk/docs/pointing_devices.pdf>,
  `660cf0d8cabfaf37236b2c11b1c522d07a0e39d60ee5a0abf0e55f96479c64ee`) and
  the digital video extension note
  (<http://www.icdia.co.uk/docs/fmv_extension.pdf>,
  `2e24208dd5db8f6a99fa41925585cb930a3a75642eabd2115d3cad15b57aaa81`).

MAME 0.276 (Debian's package, unpacked in a directory outside this
repository and not installed) was run with one title as a picture to
compare `cdi_machine`'s with, as said above. Its source and its memory
maps were not read, and nothing of it is here.

A web search summary quoted an emulator's memory map for a player. It was
not opened and nothing rests on it.
