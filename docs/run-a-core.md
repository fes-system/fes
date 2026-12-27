# Run a core on a kit

**Running a core does not need an SD card, an OS image or a reboot.** This
holds for a new core, a rebuilt core, a MiSTer port and a raw development
bitstream, on DE10-Nano and DE25-Nano. A core is a `.fcore` package. You send
it over the network to a kit that is already running, and FogCast programs the
FPGA.

Do not run `make dev`, `make image`, `make media` or `make appliance-media`,
and do not ask anyone to write or swap a card, to try a core. Older plans and
validation records that build an image around a core describe a retired route.

## Which update does my change need?

| You changed | Send to the kit | SD card? |
| --- | --- | --- |
| A core or a MiSTer port | Its `.fcore` package (below) | No |
| The host (`fogcast-api`, `fogcast`) | Nothing: run your own private host | No |
| The kit's agent, runtime, launcher or Tenfoot | A [kit software bundle](kit-software-releases.md) | No |
| The kernel, drivers, init, boot files or `image/` | An [image update](ops/kit-provisioning.md#re-image-and-update-an-existing-kit) of the running kit, with Deano's OK | Normally no |
| Nothing: the kit is new, or its card no longer boots | A card ([kit provisioning](ops/kit-provisioning.md)) | Yes |

`python3 scripts/hil_plan.py classify` gives the same answer for a branch
([HIL plan](hil-plan.md)): `overlay` means no new image.

If the kit refuses a package because it lacks an interface or an ABI version,
the kit software is too old for that core. Install a newer kit software bundle.
A new card is not the fix.

## Load a package

1. **Get the `.fcore`.** Install a published core from the catalog in Tenfoot,
   or build one: [core developer workflow](core-development.md) for a native
   core, [MiSTer ports](mister-ports.md) for a port. Neither builds an image.
2. **Claim a kit** of the right type
   ([shared kits](ops/shared-kits-and-powerboat.md)) and use a private host for
   a branch ([kit sharing](kit-sharing.md#development-host-protocol)). Let the
   queue pick the kit.
3. **Install, add a title, play and stop**, through that host's API origin:

   ```sh
   API=http://127.0.0.1:8787   # your private host's address
   fogcast --api $API --json core-install /absolute/path/core.fcore
   fogcast --api $API --json core-check PACKAGE_ID
   fogcast --api $API --json core-entry 'My core test' PACKAGE_ID
   fogcast --api $API --json launch GAME_ID
   fogcast --api $API --json stop
   ```

   `core-install` prints the package ID and `core-entry` the game ID. A core
   that needs a ROM, disk or tape takes it in `core-entry`
   ([core package library](../sources/FogCast/docs/core-package-library.md#operator-commands)).
   Stop returns the kit to its menu.

For a merge-gate result, use the runners in [DE25 kit HIL](de25-kit-hil.md) or
[package acceptance](package-acceptance.md). They load the package the same way
and restore the kit afterwards.

Two shorter routes are for diagnostics only. `fogcast core-load
/absolute/path/core.fcore` loads a package without adding a title.
`POST /api/v1/session/development-rbf` loads a raw bitstream, with no input or
media ([example](../sources/FogCast/docs/DEVELOPMENT.md#deploy-and-exercise-the-kit)).

To keep a core on the kit itself, install it in the
[durable kit core library](kit-core-library.md). That needs no reboot either.
