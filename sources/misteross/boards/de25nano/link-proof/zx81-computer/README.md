# Combined DE25 ZX81 computer and PR RAM-pack diagnostic

This profile combines the HPS computer mailbox, real NMOS ZX81/BASIC, HID,
CRC-checked tape delivery and coherent 720p display with the registered
empty/16 KiB RAM personas. Both endpoints share the static base's build ID.
CPU execution requires transport health, PR RUNNING and mailbox RUN. HOLD or
PR freeze captures an idle CPU bus independently of enable-scheduled reset;
the existing drain and four-cycle settle complete before Frozen. Transport
readiness is registered in the system domain, crosses two pixel-clock stages
with locally synchronized reset release, and gates RGB/DE/HS/VS only at a 720p
frame boundary. The raster keeps running across a transport reset so the mask
can close at its next frame tick; common reset still invalidates frame ownership
asynchronously. Internal Design Assistant failures stop the base build before
either persona is compiled. Selection
resets/reboots BASIC and does not preserve a running program.

The PR bus retains its protected 46-bit request and 20-bit response, five
sampled edges/four elapsed cycles and six-cycle contract. The empty persona
uses the machine's internal 1 KiB; the RAM persona uses the actual
`zx81_ram_pack` in M20K. The static mailbox/tape/display and HPS/DDR remain
outside the PR region. Its separate interface identity is
`fes.de25-zx81-computer-empty-ram16k.v1`.

Run from `link-proof/`:

```sh
python3 build.py build --profile zx81-computer --output /absolute/new-build \
  --quartus-root /data/altera_pro/26.3 --vendor-archive /absolute/vendor.zip \
  --placement 'X2 Y7 X26 Y20' --routing 'X1 Y6 X27 Y21'
python3 proof.py --artifacts /absolute/new-build/hps/project/artifacts.json \
  --output /absolute/new-composition --qemu /absolute/qemu-aarch64-static
```

The runtime's clients are tested against the
[reference computer](../../reference-computer/README.md), not this profile.

Production constructors, physical MMIO/device binding, global
reset fencing and exact-board HDMI/DDR/PR acceptance remain open. Builds and
proofs never program an FPGA, modify boot media or install software.

The [BASIC round-trip record](../../../../../../docs/validation/2026-10-30-de25-zx81-load-roundtrip/README.md)
describes the client proof this profile had until December 2026.
