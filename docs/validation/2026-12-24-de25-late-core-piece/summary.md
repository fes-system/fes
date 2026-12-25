# A late piece of a core hangs the DE25's FPGA controller

On 24 December 2026, DE25 kit J8G tested the cause of
[issue 96](https://github.com/fes-system/fes/issues/96): a kit refuses every
FPGA load until its power is switched off. The kit ran kernel
6.12.11-fes-de25-owner built from `8ee27841dd9e340ff5fd4dce748d95d7848ea42e`
and kit software `05783db8`. Deano approved one deliberate hang.

That kernel hands a core to the FPGA's controller (the SDM) in pieces of
512 KiB. For the test a temporary module did this step in the kernel's place.
It sent the same pieces, held one back on purpose, or sent the whole core from
one buffer, as the kernel profile does since
[PR 1070](https://github.com/fes-system/fes/pull/1070). Each start and stop of a
Game Boy game was two loads, `mister.gameboy` (2,048,000 bytes) and the Menu
(1,294,336 bytes).

| Loads | CPU 0 | Count | Result |
| --- | --- | ---: | --- |
| by the kernel, in pieces | idle | 6 | good |
| by the module, in pieces | idle | 6 | good |
| by the module, whole | busy for 30 of every 35 ms | 200 | good, 31.7 to 74.0 ms each |
| by the module, in pieces | busy for 30 of every 35 ms | 100 | good, at most 2.9 ms between two pieces |
| by the module, second piece 20 ms late | idle | 1 | the SDM hung |

The busy CPU alone made no piece late. A load waited for the next gap in the
busy time, and all its pieces fitted into that.

## The hang

- The kernel gave up after 2 s with `buffer claim failed, status 0x1`. That is
  the line of the three hangs that kits had logged on their own: CBL on
  9 December, and J8G twice on 24 December.
- Linux, the network and the kit software went on running.
- Over JTAG the configuration state was `IDLE`, with `nSTATUS`, `nCONFIG` and
  `CONF_DONE` at 1, `INIT_DONE` at 0, and no error location.
- The SDM did not answer requests for its status and its chip ID. It took no new
  core, in pieces or whole.
- After a power cycle, four loads were good and the kit's restore check passed
  21 of 21.

This is one hang, at the first try of that pause. It was not repeated, because
only the power switch ends it. The shortest pause that hangs the SDM is not
known.

## The pace

In the good loads in pieces, the second piece came back about 14 ms after the
first. Each later piece of the Game Boy core was back when the kernel asked
again, about 2 ms after the one before. So in the later part of a core, 512 KiB
last the SDM a few milliseconds at most. The exact time was not measured.

The logs, the module and the test script are in the [archive](ARCHIVE.md).
