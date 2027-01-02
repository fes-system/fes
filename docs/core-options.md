# Core options in Tenfoot

Set a sound port once for a DOS disk, then change just the interrupt for a
game that needs it. The disk can move or be renamed. Other games keep using
its settings, and the original machine record stays intact.

![Tenfoot showing a 386 PC with the port inherited from the hard disk and an IRQ 5 override for Doom](ux/references/core-options/pc386.png)

The screenshot uses the Tenfoot renderer, the 386 declaration and example
library data. It illustrates the DE25 FesOS launcher.

## Editing a setting

Open **Settings → Core settings**, or press Y on a core's own page and choose
**Core settings**, which starts on that core and returns to its page. A MiSTer
port on DE25 Linux lists its settings itself, so play a game on it once first.
From **Game info**, opening Settings goes
straight to the selected game when it has options. The panel only appears
when the backend can offer controls. Pick a core and title, then choose
where the change belongs.

| Scope | Who uses it | Identity |
| --- | --- | --- |
| Core | All titles on that core | Core ID and settings layout |
| Hard disk | Titles using that base ATA disk on that core | SHA-256 of the base image |
| This game | One title on that core | Library game ID or anonymous cartridge digest |

Use up and down to select a row. Left and right cycle choices. **A** advances,
**LB/RB** change scope, **X** removes the selected override and **B** goes
back. On a keyboard use the arrows, Return, `[` and `]`, X and Escape.

Each option resolves separately. A game pick wins over a disk pick, which
wins over a core pick. A custom value stays pinned even if it matches its
parent. Resetting that row resumes inheritance. When editing a shared scope,
the inspector tells you if a more specific setting wins for this title.

For example, set **Hard disk → Base port → 240h** and **This game → Interrupt
→ IRQ 5**. Another title on the same disk gets 240h and keeps its own
interrupt. Press X on the first game's interrupt to follow the parent again.

On FesOS changes apply on the **next launch**. The editor uses the existing preference
store and its pending-write indicator. A launch takes a snapshot, so editing
a setting cannot change a running guest or alter what Stop saves. With no
explicit pick, a restored PC keeps its existing machine word. The displayed
Default is the core's factory value. A machine customised separately through
the older machine API can have a different stored value.

## Adding controls to a native core

Keep the declaration in the core source at `fes/options.json`. See the
[386](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/fes/options.json) and
[XT](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pcxt/fes/options.json) files. A complete
single-control declaration looks like this.

```json
{
  "layout": "fes.pc386.machine",
  "options": [
    {
      "key": "sb_base",
      "word": 4,
      "group": "Sound Blaster",
      "label": "Base port",
      "help": "Match the port in the game's sound setup.",
      "default": "220h",
      "choices": [
        {"id": "220h", "label": "220h", "value": 544},
        {"id": "240h", "label": "240h", "value": 576}
      ]
    }
  ]
}
```

1. Choose a required 1.x machine layout from the package. Bind each option
   to one independent writable word. The default encoding must match the
   machine factory record. Use two choices for a switch.
2. Keep the key and choice IDs stable across releases. Use lowercase ASCII
   letters, digits, dots, underscores or hyphens, up to 64 bytes. Labels,
   help, grouping and display order can change freely. A removed choice is
   ignored when resolving a saved profile. Give a new meaning a new ID.
3. Publish the declaration with the core's [catalog row](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/README.md#core-options).
   The publisher checks the sealed package, interface, duplicate words and
   schema. The signed entry carries the definition. A refresh can update
   labels and choices for the same package. Reopen Settings to pick it up.
4. Test two titles on one disk, reset a single field, stop, relaunch and
   reboot offline. Check that unrelated saved data survives.

The [shared model](../sources/FogCast/coreoptions/options.go) accepts up to
96 options, each with 2–64 distinct choices, 16-bit values, 64-byte labels
and 240-byte help. Tenfoot draws the array in order. Preferences store only
explicit key and choice IDs in `tenfoot.json` under `core_options`. The current
preference file and the offline catalog record set each have a 64 KiB budget.

The [native adapter](../platform/embedded/fesos/nativefabric/program_options.go)
checks package identity and validates the whole declaration against the
layout. It applies the selected words before the guest starts, restores
their original values in the Stop capture and leaves CMOS and other guest
changes intact. Reserved words, CMOS and coupled preset/frequency fields
are unavailable. A new machine layout needs an adapter with safe writable
fields and validation. Adding a choice within an existing binding requires
no Tenfoot changes. Sound-card enable and floppy drive type need real core
controls before they can be offered.

## MiSTer cores

The [shell adapter](../platform/de25runtime/mistershell/options.go)
reads the running core's `CONF_STR`. For example, a core could declare
`O[72:70],System Type,Auto,NTSC,PAL;` and `H8O[73],DIP 1,Off,On;`.
The core must implement the corresponding status bits. Standard finite
`O` and `o` choices, page names and supported hide/disable masks become
ordinary options. Reset, actions, overlapping fields and unsupported
encodings are excluded. This does not implement external arcade DIP files.

### FesOS on DE25

The first persistent launch discovers the menu. Return to Settings to edit
it. Unconditional choices apply under reset on subsequent launches. The
shell checks the live visibility mask after start and media load.

A library stream supplies a game ID and a base image digest. FesOS verifies
the digest over the game bytes, excluding any boot ROMs in the FESBOOT1
envelope. An anonymous upload uses the full digest as its identity.
The driver selects the declared file type and applies the title's settings
before FileIO. A post-load check applies newly visible switches. If a
cartridge swap needs another region setting on NES, SNES, Neo Geo or Mega Drive, stop
and launch the new title. The rejected swap leaves the previous game intact.

Discovery is in memory. Conditional rows and host-only targets are available
for the latest launch. Saved choices survive reboot. A change to the bit
range, label or ordered choices retires the previous field ID.

### Choosing a machine on the Linux kits

A family core such as the [ZX81](fes-zx81.md) is several machines in one
package. While no game runs, **Settings → Core settings** lists its titles, each
with a **Model** and a **Memory** row. Pick a title, then change it with left and
right. From **Game info**, opening Settings goes straight to that title. The
choice is saved on the kit for that title and applies the next time it starts;
there is no scope that covers every title. X puts a row back to the core's
default. The names come from the core's `fes/options.json` through its catalog
entry, so a core installed without one shows no rows.

### Linux MiSTer sessions

During play, press **Guide** or **F12** for the play menu, or hold **Select**
on a pad without a Guide button, then choose **Core settings**.
Press **B** once to return to the play menu and again to resume play. The kit
offers **This game** when it has confirmed a library cartridge and **Core**
for the shared defaults. Unavailable settings cannot be changed. Most changes
apply immediately. The inspector identifies changes that wait until the next
launch, including the region on cores that retune the memory clock.

The Linux agent binds a title to a successful stream, a running instance,
a package and a generation. After an agent restart the next bound stream
restores title scope. It keeps existing per-core settings and saves separate
[per-game files](mister-ports.md) on the kit. The two backends have their
own stores. PC machine and hard disk profiles currently use FesOS.

## Rollout and verification

Volatile FesOS development launches bypass preferences. Existing global
Display and Screen FX overrides remain separate.

A feed carries the declarations in `core-options.json`, signed beside
`index.json`. Kit software that predates the file ignores it and shows no
settings. If the file is missing or its signature fails, the kit uses its cached
copy or shows no settings; the core list still loads.
On writable kits the catalog caches exact installed records for offline
use. An unrelated package for the same platform cannot inherit a binding.

For a hardware check, use a test feed and a DE25 with the matching packages.
Verify the port and interrupt inside a DOS sound setup, confirm the second
title inherits only the port, then restart offline and repeat. On a MiSTer
port verify the region after reset, switch cartridges and check that hidden
DIPs clear. Include a title with no options to confirm normal launch.
