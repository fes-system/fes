# Shared GPUs and Design Identity

Policy root: [AGENTS.md](../../AGENTS.md). Decided by Deano, 10 Dec 2026.

HIP, CUDA, Metal and CPU are equal nextpnr evidence. Don't require a specific
GPU, vendor or host unless a tool cannot run there, and don't discount a
reference, pin, seed result or replay because of which backend produced it.
nextpnr routing on those four backends gives bit-identical route outcomes.

Every GPU job goes through `gpu-run`: one `flock` per physical GPU, first
come, first served, so two jobs never share a device. `gpu-status` shows the
holders. There is no per-owner GPU cap, and no owner yields to another.
`GPU_LEASE_MAX_PER_OWNER` stays an optional knob (unset means unlimited).
Nobody kills a GPU job. Deano's Codex harness jobs wait their turn like
everyone else. An Apple silicon Mac (nextpnr built with `-DGPU_ROUTER=METAL`)
uses the same `gpu-run` and leases its Metal GPU as id 0.

A job that took a GPU lease must use that device. The wrapper rejects
CPU-reference fallback (`NEXTPNR_REQUIRE_GPU=1` and the leased-device check).
An intentional CPU run is evidence; a silent fallback off a leased GPU is not.
Don't set `GPU_LEASE_IDS` or `GPU_LEASE_VENDOR` per job. They describe the host.

The build records the backend it actually used and the toolchain slot that
matches that backend. HIP, CUDA and Metal builds share a design-v1 `BUILD_ID`
when their design inputs match; backend remains part of toolchain and recording
identity. misteross seal and promotion validators still authenticate HIP and
CUDA toolchain slots. Accepting Metal in that whitelist is a separate change.
The front end that elaborates the logic is the same kind of input: on a design-v1 record `front_end`
(`yosys`, `quartus-lite`, `quartus-pro`) and its program digest are toolchain
parameters, so which compiler elaborates a design does not move that design's
`BUILD_ID`, and a front-end change is advisory for an already sealed design
rather than a rebuild. The record's `device_family` parameter is the deliberate exception (distinct
from the `device_family` a toolchain lock entry carries, which rides in
`toolchain_pins`): it names what the design is compiled *for* rather than what compiled
it, so it is a design input and a Cyclone V build and an Agilex 5 build of one
source set do not share a design identity. Exact artifacts are
identified by package/payload hashes, and hardware acceptance follows those
exact bytes even though timing and route evidence is interchangeable. Historical combined identities are unchanged. Among current core
package producers, Apple II, Atari ST, C64, Coleco socket-v2, Menu, Pong,
RAM Tester, RISC-V, SG-1000, SMS and Spectrum accept `--gpu-router {HIP,CUDA}`.
The ZX81 family's registered producer is Quartus Lite and takes no GPU option;
its advisory nextpnr producer still accepts `--gpu-router`. The pc386 Quartus
sealer accepts it too, but only to select which toolchain slot it
authenticates; it routes nothing on a GPU. The build uses the accelerator
compiler the host has, and the toolchain slot that matches that backend.
`gpu-run` leases a device, not a backend; record the backend in the build
record. Never require a second run on another backend.

`scripts/gpu-run` holds one flock per GPU in the wrapper and runs the command
as a child. That child does not inherit the lock, so the lease ends when the
command exits even if it backgrounded other processes, and the kernel drops
it if the wrapper exits or crashes. `scripts/gpu-status` shows each GPU as
free or held, the holder metadata and age, and the waiting queue. Leases live
in `/var/tmp/gpu-leases` (directory mode `0700`, files mode `0600`) unless
`GPU_LEASE_DIR` is set. The directory must be on a local filesystem. A waiter
is admitted under the optional cap it started with, so a capped waiter already
at its allowance does not block another job from taking a free GPU. Unset
means unlimited.

On macOS `gpu-run` reads process identity from libproc instead of `/proc` and
checks the lease directory with `statfs(2)`. The Metal GPU comes from ioreg:
a Mac with one Metal device (every Apple silicon Mac) leases it as id 0, which
is also nextpnr's Metal device index; a Mac with several needs `GPU_LEASE_IDS`
and `GPU_LEASE_VENDOR=apple`. Metal has no visibility mask, so a grant exports
no mask and `GPU_RUN_DEVICE` is the physical id. Metal has no device nodes
either. A GPU route proves it used the leased GPU when ioreg shows a Metal user
client that nextpnr opened on it, or when nextpnr logs
`backend metal:<registry id>:... ready` with the leased GPU's registry id. CPU
fallback output fails the route, as on Linux.

Install on a host by symlinking the scripts into `~/bin` (the link target is
the checkout, so the scripts keep finding each other):

```sh
mkdir -p "$HOME/bin"
ln -sfn "$HOME/fes/scripts/gpu-run" "$HOME/bin/gpu-run"
ln -sfn "$HOME/fes/scripts/gpu-status" "$HOME/bin/gpu-status"
```

A Mac installs the same links from its checkout. macOS does not put `~/bin`
on `PATH`, so add it to the login shell too:

```sh
FES="$HOME/Projects/fes"   # the main checkout, not a task worktree
mkdir -p "$HOME/bin"
ln -sfn "$FES/scripts/gpu-run" "$HOME/bin/gpu-run"
ln -sfn "$FES/scripts/gpu-status" "$HOME/bin/gpu-status"
grep -qs 'HOME/bin' "$HOME/.zprofile" || echo 'export PATH="$HOME/bin:$PATH"' >> "$HOME/.zprofile"
```

`gpu-run --help` lists the flags. Waiting is the default; `--no-wait` exits 75
when the GPUs are not free.
