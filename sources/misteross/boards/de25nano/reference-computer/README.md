# DE25 reference computer

The runtime drives every DE25 computer core through two clients: one for the
register transport and `fes.computer` mailbox, one for partial reconfiguration
(PR). This directory holds the machine those clients are tested against. It
belongs to no core, so a core can change or leave this repository without
touching the test ([ADR 0013](../../../../../docs/adr/0013-native-cores-in-family-repositories.md),
[ADR 0015](../../../../../docs/adr/0015-fes-is-a-leaf-distribution-repository.md)).

It is a simulation bench. No package, catalog entry or image contains it.

## The machine

- The shared NMOS Z80 at 12.5 MHz with a 1 KiB monitor (`monitor.asm`).
- 1 KiB of base RAM at `4000h`. Slot persona B replaces it with 16 KiB;
  persona A is an empty slot.
- A 20-column text screen at `8000h`, shown at 1280x720.
- The USB HID key rows and one uploaded medium, as I/O ports.

`reference_machine.sv` has the memory and port map. The monitor sizes the RAM,
shows typed keys, and on ENTER obeys two commands: `L` copies the medium to
`4000h` and `R` calls it. The medium uses the mailbox's `zx81-tape` interface,
which is the one the runtime's DE25 computer client requires. Its bytes mean
nothing to this machine.

The CPU runs only while the transport is healthy, the slot is running and the
mailbox says RUN. A lost transport blanks the picture at the next frame.

## The tests

```sh
make -C sources/misteross sim-fes-de25-combined        # native client
make -C sources/misteross sim-fes-de25-combined-full   # and AArch64 under QEMU
```

`proof.py` builds the RTL with Verilator and the runtime's own client sources
with the native compiler, joins them by a private socket (`cosim/`), and runs
each scenario in a fresh simulator:

- `session` boots with both personas, uploads programs of 517 and 16375 bytes,
  loads and runs them by typed commands, compares every loaded byte, checks the
  picture, and freezes the slot in the middle of a copy. A stopped pixel clock
  must not hold up any of it.
- `media-bounds` uploads the smallest and largest medium, and has one with a
  wrong checksum and one too large refused.
- The other scenarios each inject one fault: a wrong build ID, a lost or late
  answer, a reset, a stray register write, or a failed or wrong persona. The
  client must stop without repeating a command, and the CPU must stay held.

`scripts/test_policy.py` declares the files the proof reads. A pull request
that changes one runs the native client; the nightly runs both.

Choosing a persona is a mux in simulation. FPGA configuration, timing and real
HPS access are proved on a kit by the cores that ship.
