# Native UI references

Use this page with the [UX brief](../README.md), [visual language](../visual-language.md)
and [acceptance journeys](../acceptance.md). [Home, Game info and the system
view](#home-game-info-and-the-system-view) are the current screens in the
late-90s look; the earlier reviewed baseline, the October pass and the design
sheet remain dated references below.

## What each picture establishes

| Reference | Kind | How to use it |
| --- | --- | --- |
| [Home, Game info and the system view](#home-game-info-and-the-system-view) | Production software-renderer captures of the current screens, with test fixtures, at 1280×720 and 1024×600 | Check layout, hierarchy and text against the shipped rooms. They are not physical HDMI captures or evidence that the fixture games can run. |
| [First-run setup](#first-run-setup) | Production software-renderer captures of the four setup steps, with test fixtures, at 1280×720 and 1024×600 | Check the setup steps against the same retro look as Home. The fixture kit has three computers and one test pad. |
| The two baseline PNGs below | Production native software-renderer captures with test fixtures | Identify the current layout and specific presentation gaps at the recorded source. They are not physical HDMI captures or evidence that the fixture games can run. |
| [Library target](library-target.svg) | Editable vector design sheet with a 1280×720 product viewport | Implement the hierarchy, readable selection and visible action routes through the existing Library. The surrounding annotations are documentation, not product UI. |
| [Original room concepts](../concepts/README.md) | Portable browser design studies and screenshots | Understand the wider Lounge, Club and Workshop direction. Their geometry and fictional device states do not specify native capabilities. |
| [v1 first boot, Home and Settings](v1/README.md) | Proposed screens drawn by a throwaway room through the production rooms engine and software renderer, at 1280×720 and 1024×600 | Build the v1 first-run flow, Home and Settings (#1342). They are proposals, not captures of product screens. |
| [Core screens for the tier 1 computers](core-screens/README.md) | Proposed screens made the same way, at 1280×720 and 1024×600 | Design the screen each computer family opens to: its model, drives, games, and making and keeping disks. They are proposals, not captures of product screens. |

## Home, Game info and the system view

Source: the GAMES / SYSTEMS Home (`example.home`), Game info
(`example.game-info`) and the system view (`example.core`) in the built-in
`retro` theme, which is the kit default. Captured on 12 December 2026 from the
tests named below with `FES_ROOM_SCREENSHOT_DIR` set, at 1280×720 and
1024×600. The fixture games have no cover art, so the shelf shows generated
box art.

![Home, GAMES: Continue strip, filter rail, cover shelf and info line](home/games-1280x720.png)

GAMES lists one entry per game across systems. The info line carries the
readiness word and one chip per system the game has a release for. X jumps
the shelf to the next letter.

![Home, GAMES Search: the search field, results and the on-screen keys](home/search-1280x720.png)

Search sits at the top of the GAMES rail. A keyboard types straight in; on a
pad the on-screen keys type, B deletes and DONE puts the keys away.

![Game info: Play on lists each release with the cores that run it](home/gameinfo-1280x720.png)

![Home, SYSTEMS: class rail with counts and the machine wall by maker](home/systems-1280x720.png)

![System view for the ZX Spectrum 48K: model row, machine card, drive and games](home/system-view-1280x720.png)

![System view menu: About, Firmware and the other setup items under Y](home/system-view-menu-1280x720.png)

![System view search: the field over the list, the results and the on-screen keys](home/system-view-search-1280x720.png)

A list longer than the screen has a search field over it. This capture is
from 30 December 2026.

The same screens at 1024×600: [GAMES](home/games-1024x600.png),
[Search](home/search-1024x600.png), [Game info](home/gameinfo-1024x600.png), [SYSTEMS](home/systems-1024x600.png),
[system view](home/system-view-1024x600.png),
[its menu](home/system-view-menu-1024x600.png) and
[its search](home/system-view-search-1024x600.png).

The same layouts draw in every built-in theme. Each text colour passes through
`room.ink`, and `TestRetroRoomsReadInEveryBuiltinTheme` checks every text
against the panel under it in Default, Paper, Arcade, Night and Retro.

```sh
cd sources/FogCast
FES_ROOM_SCREENSHOT_DIR="$PWD/../../out/ux-native-captures" \
  CGO_ENABLED=0 go test ./ui/tenfoot \
  -run '^(TestNewHomeGamesShelfAndGameInfo|TestSystemViewDrawsItsMenu|TestSystemViewSearchesItsGames)$' \
  -count=1
```

| Reference | Test output |
| --- | --- |
| `home/games-*.png`, `home/gameinfo-*.png`, `home/search-*.png` | `home-new-games-*.png`, `home-new-gameinfo-*.png`, `home-new-search-*.png` |
| `home/systems-*.png` | `home-new-systems-*.png` |
| `home/system-view-*.png`, `home/system-view-menu-*.png` | `home-system-view-*.png`, `home-system-view-menu-*.png` |
| `home/system-view-search-*.png` | `home-system-view-search-*.png` |

## First-run setup

Source: the first-run setup rooms (`example.setup-controllers`,
`example.setup-network`, `example.setup-update`, `example.setup-start`,
`example.setup-folders`, `example.setup-ready`) in the `retro` theme,
captured on 18 December 2026 by `TestFirstRunNativeRender` at 1280×720 and
1024×600. They share Home's grid, header bar, select bar and footer; the
header's five tabs (Controls, Network, Update, Start, Ready) track the step,
and the guided Games step sits under Start. Network shows only while the kit
has no address, so the test run skips it.

![Controls: players, the pad picture lighting held buttons, Swap A / B, Skip setup](setup/controllers-1280x720.png)

![Update: storage, kit software, system image and installed systems, the lane](setup/update-1280x720.png)

![Start: Get me playing or Set up myself](setup/start-1280x720.png)

![Games: one folder row per system an installed machine plays](setup/folders-1280x720.png)

![Ready: games found, machines ready, machines needing firmware](setup/ready-1280x720.png)

The same steps at 1024×600: [Controls](setup/controllers-1024x600.png),
[Update](setup/update-1024x600.png), [Start](setup/start-1024x600.png),
[Games](setup/folders-1024x600.png) and [Ready](setup/ready-1024x600.png).

```sh
cd sources/FogCast
FES_ROOM_SCREENSHOT_DIR="$PWD/../../out/ux-native-captures" \
  CGO_ENABLED=0 go test ./ui/tenfoot -run '^TestFirstRunNativeRender$' -count=1
```

`home-controllers-found-*.png`, `home-update-*.png`, `home-start-*.png`,
`home-folders-*.png` and `home-ready-*.png` in the output are these
references.

## Reviewed native baseline

Source: `9b463dcee641e3622ace0fffe6f516d8e7848632` (archive DeanoC/fes commit `9b463dcee641`),
reviewed and captured on 18 October 2026. Each PNG is **1280×720**. The tests
render production UI code into a software framebuffer, using committed fixture
data. Rendering checks relax timing constraints; they do not qualify callback
budgets, input-to-picture latency, transport, scanout or a physical controller.

### Library

![Native Library at 9b463dce with the first fixture title selected](fes-library-main-9b463dce-1280x720.png)

This is the main presentation gap: the older FOGCAST header, small shortcut
line and dark/amber styling differ from Home and Workshop. The selected title
uses `#ECF0F8` on `#FFB830` (about 1.51:1 contrast). Correct its rendered
foreground/background pair and preserve a separate focus indicator. The
current data, browsing and launch paths remain the starting point.

### Workshop

![Native Workshop at 9b463dce with a running fixture and next-start setup](fes-workshop-main-9b463dce-1280x720.png)

Keep Previewing, Next start and Running distinct. The fixture supplies a valid
running setup; it does not reproduce #768's missing-composition branch. It also
does not establish that a paired kit can save: its Hardware read is admitted,
while the current paired launcher rejects the expansion-selection PUT. Use the
real client/listener path when testing Fit/Remove. Missing write support should
be visible before activation; successful saving must leave the running machine
and its memory unchanged.

## Proposed Library target

![Proposed FES Library with a native-size viewport and implementation callouts](library-target.svg)

The sheet shows a selected title while focus is on its **Details** control.
Selection and action focus are deliberately different states. Confirm on a
Ready shelf item must still Play directly; a user can also move into the
visible action group and open Details, then return to that item.

Treat the following as the design requirements:

- Warm shared FES chrome and existing proportional font roles.
- A readable title on a stable surface, with known creator/machine metadata.
- Focus indicated independently of readiness and of the retained selection.
- A truthful picture destination and one useful next action for the selection.
- Full-word prompts and stable missing-art/empty-result treatment.
- UI contained within the supported safe area at 1280×720.

The exact layout may adapt to existing grid/list geometry and text metrics.
Preserve view modes, filters, import behavior and Back context; record the
chosen directional transition in the implementation PR. The sheet's fictional
titles, creators and sample readiness are design fixtures. It does not require
new catalog categories, a destination chooser, a new theme framework or new
platform support. Actual control prompts must follow the user's mapping.

The SVG is self-contained editable source. It contains no external art, fonts
or scripts. It can be opened directly in a browser or vector editor. Change the
source and inspect a fresh render when revising it; preserve the distinction
between the product viewport and documentation annotations.

## Reproduce native captures

Use a FES worktree at the source you intend to review and the Go toolchain
selected by `sources/FogCast/go.mod`. From the repository root:

```sh
git rev-parse HEAD
cd sources/FogCast
FES_ROOM_SCREENSHOT_DIR="$PWD/../../out/ux-native-captures" \
  CGO_ENABLED=0 go test ./ui/tenfoot \
  -run '^(TestLibraryNativeRender|TestHardwareRoomNativeRender)$' \
  -count=1
```

The current capture tests also produce blocked, Checking, empty, failed-launch,
missing-art and smaller-layout cases. Review those relevant to the change.
The two baseline references map to these test outputs:

| Retained reference | Test output | Source entry point |
| --- | --- | --- |
| Library PNG | `library-grid-1280x720.png` | `sources/FogCast/ui/tenfoot/library_render_test.go` |
| Workshop PNG | `hardware-running-1280x720.png` | `sources/FogCast/ui/tenfoot/hardware_render_test.go` |

When refreshing these current references, update the source/date, image names,
captions and comparison notes together. Git history retains earlier versions;
do not accumulate competing current screenshots. Record actual controller,
display, software bundle, base image and content identities separately when
collecting kit evidence, following [acceptance](../acceptance.md#evidence-record).


## Current native pass

The 28 October pass covers Home, Library grid/list/Details, Settings and media
pickers, Home, Systems and their two internal setup templates. Eight obsolete
demo/wrapper packs are removed. Independently installed rooms remain supported. Native fixtures
were rendered at 1280×720 and 1024×600, with empty/missing-art, blocked, long-title,
variant and running-overlay states. These are software-framebuffer captures;
they establish no physical viewing-distance, controller or scanout acceptance.
Source, checks, fixture limitations and the kit follow-up are in the
[current naming and room cleanup record](../../validation/2026-10-28-tenfoot-names/README.md).

Library uses Down from its bottom visible row to reach its actions.
Left/Right selects Play or Details and Back returns to the same title.
Selection, action focus and readiness remain separate.
The shared dialogs and workbenches use larger proportional labels and neutral
secondary controls. Machine names omit package prefixes and diagnostic tags;
Internal setup templates stay out of startup and room pickers. The pass's
Home, its hero panel and the family workbench have since been replaced by
the screens [above](#home-game-info-and-the-system-view).

![Library with directional Details focus](tenfoot-polish/library-1280x720.png)

![Family workbench at the smaller viewport](tenfoot-polish/system-1024x600.png)

![Sinclair setup with the machine illustration](tenfoot-polish/workshop-1280x720.png)

![Settings with readable controls at the smaller viewport](tenfoot-polish/settings-1024x600.png)

![Systems with plain machine and setup names](tenfoot-polish/systems-1280x720.png)


Complete room and selector overview at the reviewed viewports:

- [All embedded rooms, 1280×720](tenfoot-polish/contact-rooms-1280x720.jpg)
- [All embedded rooms, 1024×600](tenfoot-polish/contact-rooms-1024x600.jpg)
- [Variants and running overlays, 1024×600](tenfoot-polish/contact-variants-1024x600.jpg)
- [Native menus and selectors, 1024×600](tenfoot-polish/contact-native-1024x600.jpg)

[Long room Details and curator notes, 1024×600](tenfoot-polish/details-notes-1024x600.png)
