# FES UX design

**Status:** The kit opens on the GAMES / SYSTEMS Home in the late-90s
front-end look, with Game info and one system view for every machine
([decisions](#home-games-and-systems)). Library/Details and the ZX81 Workshop
are implemented, with slice-specific kit evidence. The next milestone is a coherent, dependable
native play-and-setup journey. Remaining design changes are labelled below;
the individual slice results do not establish acceptance of every journey on
the combined current build.

**Product owner:** Deano. **UI owner:** FogCast.
FES commit `9b463dcee641e3622ace0fffe6f516d8e7848632` (archive DeanoC/fes commit `9b463dcee641`)
was reviewed on 18 October 2026. Each implementation task must inspect its own
current base, issue comments and related work before editing. Product direction
was agreed on 17 October; this update reconciles it with the native result.

## Start here

| Read | Purpose |
| --- | --- |
| This brief | Product direction, navigation, core journeys and implementation scope |
| [Visual language](visual-language.md) | Visual hierarchy, typography, focus, artwork and display rules |
| [Concepts](concepts/README.md) | Portable interactive sketches, editable source and screenshots |
| [Native references and Library target](references/README.md) | Current renderer captures, a proposed Library layout and reproduction commands |
| [Core screens](references/core-screens/README.md) | Proposed per-computer screens for the tier 1 set and pc386: model, drives, games and disk creation |
| [Settings Control Panel](settings-control-panel.md) | Vintage late-90s icon-grid Settings menu, DE25 Screen FX, Resolution/Hz modes and System/Game overrides |
| [Acceptance](acceptance.md) | User tasks and the evidence required to assess the native result |

Delivery status, owners, dependencies and PRs belong in GitHub issues and PRs
under the [agent workflow](../agent-workflow.md#github-delivery-workflow). Keep
this section as the maintained design; do not turn it into a second live task
board.

**Delivery issue:** #770 — welcoming Home, clear game actions and machine setup (archive DeanoC/fes#770).

## Direction

FES should be a welcoming place to play homebrew across a household of machines,
with a comprehensible workshop for real and fictional computers. Its immediate
UI target is the supported DE10-Nano-compatible FPGA path. The longer-term
direction includes other FPGA kits, Pis, PCs and Macs, followed by approachable
creation tools for retro and dream machines.

The everyday starting point is a calm game shelf. Authored rooms provide places
to explore. A visual workshop makes machine configurations and expansions
understandable. All three share dependable navigation, readiness, destination
selection and launch/return behavior.

The first useful outcome is a complete journey: choose a real supported game,
understand where it will appear, resolve a requirement if necessary, play, and
return to the same place. Visual polish is judged alongside that journey.

## Next native milestone

The current implementation gives us useful Home and Workshop presentations.
The next work should make those promises dependable across the everyday path:
**arrive, choose, inspect, play, stop, and return**, plus **inspect, save a setup,
and use it on the next start**. Follow the task links in archive DeanoC/fes#770
for current owners, ordering and evidence.

1. **Complete visible actions.** A Ready Home item needs a direction-and-Confirm
   route to Details while keeping direct Play. The kit Workshop needs a guarded
   Next start save through the kit's own host (#863 slice 6); the paired-API
   route is retired with that change.
   Unsupported hosts must expose a truthful read-only state. Resolve Running
   setup uncertainty without claiming the machine has stopped (#768), and
   qualify the kit Library's stop/lease behavior (#805).
2. **Make the native surfaces read as one FES product.** Migrate the Library
   grid, list, header and prompts to the shared visual language. Correct the
   selected-title contrast first. Keep existing browsing, readiness, Details,
   import and session behavior. The [Library target](references/README.md#proposed-library-target)
   explains the intended hierarchy; it is a design reference, not a new catalog.
3. **Make arrival reliable.** Tenfoot is now the only kit UI (#728); complete
   network-startup recovery (#730). An older launcher configuration,
   unpaired kit, empty library and temporarily unreachable host each need a
   usable, truthful first screen. These are separate implementation scopes.
4. **Real games are in the foreground.** Home's GAMES tab lists the library's
   titles grouped by game across systems, and each system view lists its
   games. Machine startup and Utilities stay explicit on the SYSTEMS wall; do
   not invent recents, creators or compatibility.
5. **Qualify the assembled journey.** Exercise the remaining readiness and
   Workshop cases, input routes, cold entry and frame timings on the actual
   combined result. Use the existing trace tools and #811; a faster old sample
   does not accept a new layout or erase a watchdog failure.

Homebrew Club can then grow through a small authored collection of real games
and creator material. Streaming, save migration, Studio and dream-machine
authoring retain their longer-term scope. They do not block this native pass.

## Authority and current behavior

This brief supplies presentation direction and scope. Existing documents retain
ownership of the underlying rules:

| Subject | Existing source |
| --- | --- |
| Component ownership and current execution boundaries | [Project map](../project-map.md), [component boundaries](../component-boundaries.md), [FogCast architecture](../../sources/FogCast/docs/ARCHITECTURE.md) |
| Room navigation, shared actions, readiness and return | [Room experience](../../sources/FogCast/docs/rooms-experience.md), particularly its current availability section |
| Input actions and physical controller bindings | [Controller bindings](../../sources/FogCast/docs/rooms-controller-bindings.md) |
| Package, firmware, media and expansion readiness | [Launch composition](../../sources/FogCast/docs/launch-composition.md) |
| ZX81 configuration, running state and media behavior | [Hardware rooms](../hardware-rooms.md) |
| Destination defaults and mesh capabilities | [Mesh under kit-as-host](../mesh-kit-host.md); earlier mesh LAN placement drafts are historical for the kit |
| Persistence and capability-specific progress | [Core persistence](../core-persistence.md) |
| Build and hardware evidence | [Development](../development.md), [core status](../core-status.md), [kit sharing](../kit-sharing.md) |

When a design decision changes one of these rules, update that definition in
the same change and link the decision here. Do not independently implement
readiness or physical lifecycle in a room. The room experience guide's four
current availability names take precedence over older five-name summaries in
dated prose. Resolve other disagreements against code and observed behavior.

The [documentation index](../README.md) treats Git history as the archive for
superseded plans. Older native renderer briefs are provenance, not a
replacement for the current component guides, code or acceptance evidence.

## Three complementary room concepts

### Cartridge Lounge: the everyday starting point

A selected game has a strong title, recognizable art, its creator, important
control requirements, current readiness and one clear primary action. A modest
shelf offers nearby choices. Recent and favourite content appears only when
real data supports it; empty sections disappear gracefully.

The GAMES tab of today's Home grew out of this concept: a cover shelf, a
Continue strip and an info line with readiness. Home remains the household's
chosen starting room, with dependable routes to the Library and room selector.
The concept's names, content and compositions are illustrative.

### Homebrew Club: authored discovery

A room can feature a game, introduce its creator and offer an explanation of
how it was made. Editorial layouts and more spatial environments are possible
within the same navigation rules. A list of room destinations provides a direct
route to useful content without requiring avatar movement or hotspot hunting.

Curated room content is enough to begin. Accounts, comments, ratings and a live
community feed are separate future decisions. A room can have a distinctive
visual personality while Back, Home, Details and launch behavior stay familiar.

### Retro Workshop: understandable machine setups

A machine illustration explains compatible configuration choices and their
effect. The ZX81 example uses the workbench's single rear connector and a RAM
expansion to explore the interaction. It does not define a generic hot-plug
model or establish availability for other expansion families.

The workshop distinguishes a selected preview, a saved next-start setup and the
actual running setup. It makes restart and memory consequences visible before
the user acts. Expansion configuration should work entirely with directional
input and confirmation; dragging may be an additional interaction.

## Navigation and vocabulary

| Term | Meaning and user purpose |
| --- | --- |
| Home | The household's chosen starting room, familiar content and shortcuts |
| Library | The dependable way to find the same available content across rooms |
| Rooms | Authored environments and collections through which to explore content |
| Device | A physical participant, such as the living-room FPGA kit or a Mac |
| Machine | A real retro or fictional computer/console being run |
| Machine setup | The chosen machine configuration, including admitted expansions |
| Utilities | Diagnostic and maintenance tools, clearly identified as tools |
| Studio | A future workspace for editable projects and building playable outputs |

Home, Library and Rooms are navigation concepts, not a requirement for three
permanent TV tabs. Keep Settings, Utilities and the room selector reachable
through the established FES menu. Do not create competing starting points.

Within the Library, distinguish Games and Machines. Starting a computer in BASIC
is a valid intention even without a selected game. A game, a computer and a RAM
tester need different identities and action labels. Different entrances to a
machine setup must operate on the same configuration.

For an authored room, restore its last selection and position on return. The
first visit uses its authored starting location. Asynchronous artwork, metadata
and content updates must not move focus beneath the user. A selectable Home
route must remain available alongside any shortcut.

## The everyday play journey

### Arrive and choose

Paint a useful initial screen with text and fallback artwork as soon as the
existing path permits it. Add richer art without shifting selection. The
selected item answers: what is it, how is it controlled, where will the picture
appear, and can it start now?

A keyboard requirement, player count or other material input requirement is
visible before Play. Do not infer a controller mapping merely from the presence
of a connected pad.

### Understand readiness

Use the existing four names: **Checking**, **Ready**, **Needs a choice** and
**Unavailable**. Pair them with text and the appropriate next action. Colour
alone never carries the distinction.

- **Checking:** show a meaningful wait while the selected game and route resolve.
  Do not claim Ready or initiate duplicate launches. Resolve how a Confirm
  received during warm-up is acknowledged; never silently launch a different
  item after focus changes.
- **Ready:** Confirm launches directly; Details remains optional.
- **Needs a choice:** present viable editions or execution choices that matter
  to the user. Reuse existing household preference behavior.
- **Unavailable:** state the specific requirement or condition and offer the
  supported remedy. Missing content is a reason in this family.

Readiness describes the exact selected game, destination, composition and
current capability. An installed core, discovered node or saved configuration
alone does not establish it.

Prefer a headline, a short explanation and a useful action. For example,
"Needs the 16K RAM setup" can lead to machine setup. A required system file can
lead to the supported import picker, or to clear instructions naming the
computer where import is available. Inspect current capability before deciding
which remedy to present. Operational identifiers remain available in Details
or inspection tools when needed.

### Start and return

Show real launch stages in plain language and keep game identity visible. Use
percentages only when the underlying operation supplies meaningful progress.
The shared session path owns launch, cancellation, save completion and return.

Distinguish an in-session menu, suspension, stopping and exiting. Opening
controls for a supported running machine does not necessarily pause its CPU.
Changing the FPGA configuration may require leaving the current session. Where
exit is required, say so and describe the actual persistence behavior.

Do not label a recently played title Resume unless a compatible resumable state
exists. A required save write must succeed before exit is reported complete.
Restore the same room, selection and browsing position after returning, and
preserve them after a failed launch.

## Express the mesh through user intentions

Show a compact destination control in shared chrome, such as **Plays on:
Living-room TV**. The chooser first answers where the picture should appear;
Details can explain the execution device and route. Opening a menu on a Mac
does not itself change the household's chosen display.

| Intention | Meaning |
| --- | --- |
| Make a game available on another device | Transfer or ensure required content |
| Start on a chosen screen | Start a new session using a compatible execution and output route |
| Watch/control a running game on this screen | Use an explicitly supported picture/audio/input streaming route |
| Continue from saved progress on another device | Restore compatible saved progress/state using the admitted target |

Keep these actions distinct. Remote control of a TV does not imply that its
picture is streamed to the controlling screen. A capture preview does not
establish a supported play destination. On a kit there is one execution
device, its own; a desktop chooses a kit by addressing that kit's host (#863).
Advanced overrides can remain available when useful.

The first UI slice displays and operates supported existing destination
behavior. It does not add a placement algorithm, streaming, save migration or
live session transfer. Mesh capabilities and defaults must be read from the
current implementation and canonical mesh contract.

For a busy destination, explain that it is in use and offer an available
alternative. Loss of contact during play leaves the running state unknown; it
does not prove that the game stopped or make a replacement session safe.

First setup explains that this kit manages its own library and which
computers it reads as sources. A kit with no sources, an empty library and a
source going offline need different screens. Preserve a useful cached
browse state where supported. Offline launch eligibility is capability-specific:
verify the selected native path rather than copying behavior from a different
launcher or inferring that all offline entries can play.

## Expansion and machine configuration

Present an expansion's name, effect, fit and restart consequence before package
details. Show only choices admitted by the current machine/package contract;
unavailable or in-progress entries must be identified truthfully.

Keep three states visible when they differ:

1. **Selected:** the choice being previewed.
2. **Next start:** the setup successfully saved for a later start.
3. **Running:** the configuration the active machine actually uses.

Saving a setup does not rewrite the running configuration or save the program
in its memory. In the ZX81 example, explain that stopping clears running memory.
A saved expansion must not make the running machine appear upgraded. Apply
changes through the established lifecycle and refresh from its real result.

Named reusable setups may follow when users need to switch configurations.
Games can recommend compatible setups. The first workshop does not need a
general profile manager or arbitrary combinations of expansion cards.

## Homebrew and the future studio

Give the creator a visible identity beside the title. Details should support
controls, target machine, release information, credits and a short description.
Missing cover art should still produce a deliberate, recognizable entry.

Keep **Play**, **How it was made**, and **Make your own version** as separate
invitations. A playable release does not establish shared source or remix
permission. Offer project actions only when the content and permissions support
them, retain credit and give edits their own project copy.

The future studio begins with a short success loop: choose a working example,
change one thing, preview it, test it on a named device, and deliberately add a
playable result to the library. Substantial editing should first suit a PC/Mac;
the kit provides a named place to test and play. TV editing is a separate
interaction decision.

Distinguish the editable **project**, generated **build**, deliberately shared
or finished **release**, and target **machine setup**. A dream machine needs a
stable, versioned identity covering display, input, audio, memory/storage,
expansion rules and supported tools. It should be a learnable target. Studio
and dream-machine authoring are future work, not requirements for the first
native Home implementation.

## Implementation sequence

The initial Home, Library/Details and Workshop slices landed through #776/#787,
#790/#796 and #799. Continue with the [next native milestone](#next-native-milestone)
and [acceptance journeys](acceptance.md); do not restart those slices from the
browser concept or copy an old implementation branch.

Resolve the specific dependency before broadening a task. For example, #619
owns offline/local library fallback, #493 owns particular local platform
coverage, and #730 owns network-startup retries. #451 has later fix evidence to
reconcile before treating its original report as a current blocker. The Home
content pass consumes the existing catalog contracts; it does not absorb all
of these source and transport tasks.

Use one FES task worktree and an explicit file scope. FogCast owns the UI;
physical transitions remain in libmister-runtime. Do not create another launcher,
parallel catalog, generic theme framework or new lifecycle coordinator for this
design. Extend existing room and native UI facilities.

Review each slice with target-resolution screenshots, a short interaction
demonstration and the evidence class it actually earned. Concept/browser checks,
host checks, hardware diagnostics and exact-artifact acceptance are distinct.
The design package alone establishes none of the latter. See [acceptance](acceptance.md).

## Home: GAMES and SYSTEMS

**Status:** the kit default since December 2026 (`example.home`, with
`example.game-info` and the system view `example.core`), in the built-in
`retro` theme. It replaced the cover Home (`example.fes-cores`) and its hero
destination panel, which were removed. Captures are in the
[references](references/README.md#home-game-info-and-the-system-view).

- **Two tabs.** LB/RB switch between GAMES and SYSTEMS; the last tab used
  opens next time. Home publishes its own destination
  (`destination_panel = "none"`), so the launcher draws no panel over it.
- **GAMES.** A Continue strip (recently played, or a Finish setup banner
  while setup is unfinished), a filter rail and a cover shelf read a page at
  a time from `library.window{by_game = true}`. One entry stands for a game
  on every system (`game_key`). The info line gives the title, year, a
  readiness word and one chip per system. Confirm plays a game that runs on
  exactly one Ready system and core; any other opens Game info, whose Play on
  list pairs each release with the cores that run it. X jumps to the next
  first letter.
- **SYSTEMS.** A class rail (Computers, Consoles, Handhelds, Arcade,
  Utilities) with counts, and a wall of machine tiles grouped by maker under
  headings. A tile names the machine and its game count. Only a machine with
  a MiSTer port is badged (PORT, or +PORT beside FES models). The wall turns
  whole pages as focus moves.
- **System view.** Every machine opens the same screen: the model row
  (LB/RB), a machine card with an FES or PORT badge, readiness and up to five
  facts over one Start button, the drive row, and every game for the model,
  read 50 at a time as the list scrolls, with X jumping by letter. Y opens the
  menu: About (facts, origin and catalog credits), Firmware, Expansions, Your
  disks and Add a disk.
- **Readiness.** The shelf and Play on list use the four names (Checking,
  Ready, Needs a choice, Unavailable) with a mark beside the word, so colour
  never carries the state alone.
- **Routes and return.** Settings is the only header route in the default
  scope; Show all cores adds Library and Systems, and Get More appears with a
  catalog. Up from the top row reaches them. Back at Home's root keeps Home
  open. The room is suspended during play, so Stop returns to the same tab
  and selection, and Home's store remembers them for the next visit.
- **Idle.** After the host's idle time, attract cycles the playlist's clips
  and covers over Home; the press that dismisses it does nothing else.
- **Themes.** The layout draws in every built-in theme; `room.ink` keeps each
  text colour readable on the panel under it.
- **Scale.** 150 cores and 5,000 titles stay within the kit's Lua work budget
  on every Home and system view callback (`TestHomeAtScale`,
  `TestSystemViewAtScale`).
- **Not yet.** Menu sounds need an audio path in the MENU core
  ([#211](https://github.com/fes-system/fes/issues/211)).
- **Gameplay exit.** Holding Select+Start on one pad for one second stops
  the active kit session. F12 and Guide can open playing controls when
  available; in supported roomless sessions they stop instead.

## Library and Details: second-slice decisions

**Status:** implemented in #790 and #796 (tasks #789 and #795), with
kit evidence (archive DeanoC/fes#790)
and the combined slice handoff (archive DeanoC/fes#770).
The shared chrome migration remains a new bounded task; it is not part of that
completed presentation/behavior scope.

- **Back returns to its origin.** Back from a nested room resumes its parent
  with its selection; Back at Home keeps Home open. Nothing opens the old
  Library or room picker.
- **Same rules as Home.** Library Details uses the same readiness pill and
  wording family as the launcher's readiness copy, on the dark pane's seed roles. The block's
  short name is the headline and the launcher's sentence is the explanation,
  for example "Needs BIOS" with "Coleco BIOS required. Import household
  firmware before Play." Ready on a paired kit says "Plays on this TV": a
  paired client launches on its own target. A host-only title, or an unpaired
  launcher, shows the pill alone because the picture is elsewhere or
  unknown. An unknown paired-kit status keeps the title's own block empty and
  uses "Can't tell if this machine is free." as the headline; the Library
  header's readiness word, list rows and cover cells use the same classifier.
- **Actions follow Confirm.** Details offers A only when Confirm will play or
  import. A blocked Confirm opens Details for the title that was refused,
  including a Home recent that is not the focused Library row, instead of
  only changing header text. Favorite, pointer confirm, and presentation
  follow that title. Cancelling the BIOS picker returns to that
  Details.
- **Creator.** `Studio` appears as "by …" beside the title.
- **Cells.** A title that cannot play carries a labelled tag on a solid plate
  with a leading bar ("Needs BIOS", "Browse only", "Offline", "Needs a
  cartridge"). A playable title the classifier refuses for an unknown kit
  status or a foreign lease carries that same Details headline. A catalog
  reason such as Needs BIOS stays. Missing art names the platform instead of
  showing initials.
- **Not yet.** The grid, list and header chrome keep their dark sofa styling
  and debug-font prompts. The browse prompt still says "launch". Edition choice
  stays in rooms because Library rows are single editions.
  The selected grid title uses light text over the amber selection fill, about
  1.51:1 contrast. The [visual contract](visual-language.md#library-migration)
  requires readable title surfaces and a separate focus indicator.

## ZX81 Workshop: third-slice decisions

**Status:** implemented in #799 (task #797). The
Workshop kit run (archive DeanoC/fes#799)
checks live opening, focus, labels and return to play. Z1–Z3's save/read-back,
restart, BASIC continuity and two-client cases still need their own evidence.

- **The workbench is restyled, not rebuilt.** `example.hardware` keeps its
  host-owned setup, guarded saves, live tape, Stop and session-display
  behaviour. Only its layout and styling change. Since 2026-12 it uses the
  retro look of the system view (integer-scaled 512×300 grid, theme tokens,
  pixel/terminal faces, bevels, the highlight focus frame and ▶) and draws
  its own FES header and A/B footer; captures in
  [references/workshop](references/workshop/).
- **Three states together.** The setup column reads "Running: …", "Next start:
  …" and, while an unsaved card is inspected, "Previewing: … (not saved)".
  "Restart needed" says what to do. Without a session reading, Running is
  "unknown", and a stale reading is marked "may be out of date".
- **Preview is not fitted.** The illustration draws a ready saved card solid
  ("Next start") and a ready inspected card outlined ("Preview") beside it.
  A saved card the host marks unavailable keeps the Next start label and uses
  the shelf's unavailable colour. An unavailable preview is not drawn on the
  connector.
- **Consequences beside the change.** A warm box under Fit & save says that a
  setup change needs a restart, that stopping clears memory, and that saving
  never saves RAM.
- **Grouped actions.** The machine row holds Start/Stop, cassette/tape, Return
  to play, Next setup and Set up ZX81. The host cassette label is a wide row
  above those controls. A starter uses its display name; an import uses its
  recorded filename, with the digest label as a fallback (#801). A label that
  does not fit keeps its start and its end. Shelf tools (More cards, Refresh,
  Import expansion) sit on the shelf heading.
  Control IDs and guards are unchanged.
- **Not yet.** "Games for this machine" needs its own focus and launch design.
  On the reviewed paired-kit path, Hardware reads work but the host-owned
  expansion-selection PUT is denied by the launcher API. The room can still
  offer Fit & save. A mock that accepts the service call does not demonstrate
  that a kit can save. #850 added a narrowly admitted paired save as an
  interim; under #863 the save goes through the kit's own host once slice 6
  lands, keeping the expected-package/expected-selection guards and a
  read-only explanation when that capability is absent. Physical runtime
  ownership remains unchanged.

## Coleco cartridge picker: retro restyle

`example.coleco-arcade`, the in-play title selector for a running Coleco
cartridge, uses the retro look (2026-12): FES header with the TMS9918 chips,
the found cabinets as a list, box art or cover and the cabinet note, and its
own legend (A Choose, B Back). It draws its own panel (`destination_panel =
"none"`). The launcher's status for any no-panel room now sits on the right
of the room's retro footer bar, in an ink that reads on it, so it no longer
covers the legend; here it says the running cartridge is fixed. Capture in
[references/coleco](references/coleco/).

## Get More: retro restyle

`example.catalog` uses the retro look (2026-12): FES header, CORES / ROOMS /
THEMES / ACTIVITY tabs (LB/RB from anywhere), core class filters, a list with
a detail panel, and its own legend (A install/apply, Y remove or cancel, X
refresh, B back). It publishes no destination, so Confirm and Y reach the
room. Captures in [references/get-more](references/get-more/).

## In-game menu: retro restyle

The machine setup menu (`example.system`, stdlib `widgets/system_workbench`),
opened over a running machine and for setups without their own room, uses
the retro look (2026-12): FES header, the family's setup title and running
line, the machine panel (saved entry, media, hint), selected expansion cards,
and a three-column action grid with Start first. It draws its own legend
(A Choose, B Back, Hold B Home) and `destination_panel = "none"`. The Go
workbench footer (a 52 px strip under the room) is gone; the session, health
and lease line it carried now shows on the right of the retro footer.
Disabled actions are sunk, not faded, so their labels keep full contrast.
Captures in [references/in-game-menu](references/in-game-menu/).

## Remaining validation and later decisions

- Observe Checking and Needs a choice on the native target path with controlled
  inputs; retain the reviewed retry-Confirm policy.
- Complete the Ready Details focus route and the paired Workshop's save,
  read-back, restart and conflict journeys. Check known versus unknown Running
  setup without deriving it from Next start (#768).
- Qualify the Library's selected text, full-word prompts, safe margins and
  long titles after its shared-style migration. Larger-text reflow is a design
  goal, not a setting claimed by this document.
- Check the combined build's stop/return/lease behavior (#805), cold room entry
  and input-to-picture trace (#811). Preserve intentional host sofa Soft-stop
  retention; qualify the kit Library exit separately.
- The first acceptance baseline is 1280x720 HDMI. CRT modes require an
  explicitly added scope and their own layout and hardware evidence.
- Which existing offline and alternate-destination capabilities can be exposed
  on the selected native path.
- The first machine, template and edit operation for a later Studio prototype.

## Research references

These precedents informed the design. They are not evidence of FES support.

| Reference | Observation and design use |
| --- | --- |
| [Degauss](https://misterdegauss.com/) and [ES-DE](https://es-de.org/) | Artwork-led browsing and controller-oriented libraries inform recognition and a dependable catalog beneath authored rooms. |
| [Steam Deck compatibility](https://www.steamdeck.com/en/verified) | Understandable compatibility categories and specific reasons inform the selected destination's readiness explanation. |
| [PICO-8](https://www.lexaloffle.com/pico-8.php) and [SPLORE/manual](https://www.lexaloffle.com/dl/docs/pico-8_manual.html) | A coherent machine, integrated tools and controller browsing inform the play-to-create direction. |
| [Pulp](https://play.date/pulp/) and [GB Studio getting started](https://www.gbstudio.dev/docs/getting-started/) | Approachable tools and working sample projects inform a short first creative success. |
| [GB Studio build/export](https://www.gbstudio.dev/docs/build/) and [Playdate device deployment](https://help.play.date/developer/deploying-your-pdx/) | Explicit build/export and device test steps inform separation of preview, hardware test and release. |
| [Spotify Connect](https://support.spotify.com/us/article/spotify-connect/) and [Steam Remote Play](https://store.steampowered.com/remoteplay?l=english) | Destination control and explicit streaming behavior inform distinct mesh intentions. |
| [itch.io install choices](https://itch.io/docs/itch/using/downloading.html) | Compatible choices first, with deliberate access to alternatives, informs progressive disclosure. |
| [Xbox navigation guidance](https://learn.microsoft.com/en-us/xbox/accessibility/xbox-accessibility-guidelines/112) and [text guidance](https://learn.microsoft.com/en-us/xbox/accessibility/xbox-accessibility-guidelines/101) | Predictable focus, alternative routes and text legibility inform native validation. |

The initial visual review also used the repository's
[17 October menu capture](../validation/2026-10-17-same-process-host-recovery/final-menu.png).
It is a dated observation of that artifact, not a complete current live UI audit.
