# Settings Control Panel

**Status:** Approved design (16 December 2026) and first implementation pass in
`sources/FogCast/ui/tenfoot`. Replaces the floating modal text list in
`drawSettings` with a vintage icon-grid Control Panel aligned with the live
late-90s `Retro()` look (`sources/FogCast/ui/theme/theme.go`,
`sources/FogCast/ui/rooms/stdlib/retro.lua`), while adding dedicated DE25
Screen FX, HDMI refresh rate (Hz) control, and a
three-tier **All Systems → System → Game** override cascade.

## Design principles

1. **Vintage Control Panel, not a modern vertical list.** Modelled on Classic
   Mac OS Control Panels / System Preferences, Amiga Workbench Prefs
   (`ScreenMode`, `Input`, `Sound`), and Windows 95 Control Panel: grouped
   `16×16` pixel-art icon tiles on a zero-scroll 2D grid, opening into focused
   two-column preference sheets with a live preview pane on the left and
   structured controls on the right.
2. **One visual language with live Home.** Renders on the exact 2× integer
   pixel grid (`640×360` logical at `1280×720`, `512×300` logical at
   `1024×600`) using the active `Theme` tokens (`Background` → `BackgroundEnd`,
   `HeaderBar`/`FooterBar`/`LabelBar`, `Secondary`/`Divider`, `Raised` with
   `BevelLight`/`BevelDark`, `Highlight` → `HighlightEnd`, and `WeightPixel` /
   `WeightTerminal` faces).
3. **Capability-honest across DE25 and DE10.** DE25 exposes live AArch64 NEON
   CPU HDMI screen effects (`Off`, `Scanlines`, `Aperture grille`,
   `Shadow mask`, `CRT full`, `Bilinear`/`Nearest` scale, and
   `Beam`/`Stripe`/`Frame` sync) and a 50/60 Hz output rate with a 15-second
   revert guard. Boards without those capabilities
   keep their honest hardware options (for example, DE10's CRAM-linked
   Direct/Scanlines FPGA video part and fixed `1280×720` HDMI).
4. **Transparent overrides without mystery state.** A three-tier linear cascade
   (`All Systems` → `System` → `Game`) stores only sparse deltas, marks
   overridden tiles and rows with shape + colour + label (`CUSTOM` + orange
   left bar), shows inherited provenance (`← Default` / `← <System>`), dims
   kit-wide tiles when scoped to a System or Game, and provides an **Active
   Overrides** view to inspect or clear every custom override in one place.

## Layout on the 2× pixel grid

### Control Panel root (zero scrolling at 1280×720 & 1024×600)

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ FES   GAMES   SYSTEMS                            Get More  [Settings]   │ Header (#080810 + #96DCFF)
├─────────────────────────────────────────────────────────────────────────┤
│ SCOPE: [All Systems] › [System: <id>] › [Game: <id>]     [Overrides: N] │ Scope bar (Up, then Left/Right)
├─────────────────────────────────────────────────────────────────────────┤
│ HARDWARE & PICTURE                 Supports per-system & game overrides │
│ [Display]    [Screen FX]  [Controllers] [Bluetooth]                     │ Row 1 (icon tiles)
│                                                                         │
│ LIBRARY & SYSTEM                                  Shared by all systems │
│ [Folders]    [Firmware]   [Storage]     [Network]   [Updates]  [About]  │ Row 2 (icon tiles)
│                                                                         │
│ ┌─────────────────────────────────────────────────────────────────────┐ │ Recessed #080810
│ │ <SECTION>  <live summary>                                   [A Open]│ │ inspector strip
│ │ <plain one-line description of what this section controls>          │ │
│ └─────────────────────────────────────────────────────────────────────┘ │
├─────────────────────────────────────────────────────────────────────────┤
│ A open · LB/RB menu · B close                                 FES name  │ Footer (#96DCFF + #080810)
└─────────────────────────────────────────────────────────────────────────┘
```

- Sections appear only when available on the current kit/host (matching
  `settingsSectionsLocked()`): e.g. `Controllers` when a pad is attached,
  `Bluetooth` when a local BT controller is attached, `Storage` when local
  storage reporting is available, and `Attract` when `Show all cores`
  is enabled.
- Each tile renders a crisp `16×16` integer-pixel icon sprite inside a recessed
  `#080810` well, the section name (highlighted with the gold-to-orange
  `select_bar` and blinking `▶` when focused, plus a 2-logical-px `#FFD640`
  focus frame), a compact live status readout, and any active alert or override
  count badge.
- `LB`/`RB` step along the top bar (GAMES, SYSTEMS, Get More, Settings), as on
  the other three places. A section opened from the Control Panel shows FES
  SETTINGS there instead, and `LB`/`RB` pick the scope in Display and Screen FX.
- `Up` from the top row of tiles moves to the scope bar, where `Left`/`Right`
  pick the scope and `Down` returns to the tiles.
- Moving with `Left`/`Right`/`Up`/`Down` traverses the 2D tile grid directly;
  `Tab`/`TabPrev` steps linearly through tiles for accessibility and keyboard
  compatibility.

### Section sheets (two-column Amiga `ScreenMode` layout)

Opening an icon tile displays a two-column bevelled sheet inside the same
`FES | Settings` frame:

- **Left column (preview & summary card):**
  - **Display:** Recessed monitor diagram showing current output mode, dashed
    safe-area frame (`0%–10%`), TV surround bezel preview, and apply timing.
  - **Screen FX:** Recessed live retro sample drawn with the active DE25 CPU
    HDMI CRT preset (`Off`, `Scanlines`, `Aperture grille`, `Shadow mask`,
    `CRT full`) and scaler (`Bilinear`, `Nearest`), plus `Beam`/`Stripe`/`Frame`
    path readout.
  - **Other sections:** Large `16×16` pixel icon, live summary, plain-language
    purpose, and scope/apply notes.
- **Right column (bevelled control rows):**
  - Uses the theme's `select_bar` (`#FFD640` → `#FF8C20`) on the focused row
    with black ink (`#080810`), and recessed wells on unfocused rows.
  - Rows editable in the active override scope show either `CUSTOM` (with a
    6px orange-gold left marker and `X` reset-to-inherited action) or
    `← Default` / `← <System>` provenance.
- **Bottom recessed info strip:** Explains the focused setting and its apply
  consequence (`Applies now`, `Applies next start`, or `15s revert guard`).

## Display modes & DE25 CPU Screen Effects

### Display (`section-display`)
- **Resolution** (`resolution`): Read-only fixed output (`1280×720`).
- **Refresh rate** (`refresh-rate`, DE25): `60 Hz` or `50 Hz (PAL)`, applied to
  the running output at once and to every core started later. A game's or
  system's override applies while that game runs. Picking 50 Hz for the whole
  kit waits 15 seconds for `A keep  B revert` and is saved only when kept, so a
  TV that shows nothing comes back by itself. While the menu shows, the kit
  reads the TV's EDID: when that does not list 720p at 50 Hz, only 60 Hz is
  offered and output, the row says so, and a saved 50 Hz waits for a TV that
  has it. A missing, damaged or longer EDID than the kit reads (256 bytes)
  counts as unknown, and both rates are offered. A core sealed without output modes stays at 60 Hz and says so. The
  row is hidden until sealed cores carry the modes; show it with
  `FOGCAST_TENFOOT_EXPERIMENTAL_DISPLAY_MODES=1` on Linux or a FesOS build with
  `--display-modes`.
- **Safe area** (`safe-area`): `0%–20%` (`0.5%` steps), reflected live in the
  preview monitor.
- **Theme** (`theme`): Kit-wide front-end theme (`Retro`, `Paper`, `Arcade`,
  `Night`).
- **Reduced motion** (`reduced-motion`): Freezes blinking `▶` cursor and
  transitions immediately.
- **TV surround** (`surround`): Kit HDMI cabinet surround (`On`/`Off`, applies
  on next start).
- **Video preference** (`video-profile`, host/DE10 FPGA video socket): `Direct`
  or `Scanlines` for next launch.

### Screen FX (`section-effects`)
Separates the DE25 CPU HDMI CRT pipeline from general display geometry so
neither panel becomes a long list:
- **CPU HDMI CRT** (`cpu-hdmi-crt`): `Off` (`none`), `Scanlines` (`scanlines`),
  `Aperture grille` (`grille`), `Shadow mask` (`shadow_mask`), `CRT full`
  (`crt_full`).
- **CPU HDMI scale** (`cpu-hdmi-scale`): `Bilinear` (`bilinear`), `Nearest`
  (`nearest`).
- **CPU HDMI mode** (`cpu-hdmi-mode`): `Beam` (`beam`), `Stripe` (`stripe`),
  `Frame` (`frame`).

### Core settings (`section-core-options`)
[Core settings](../core-options.md) has its own scope selector. On DE25
FesOS, pick a core and title or enter through Game info. Left/Right changes
one setting, LB/RB switches between Core, Hard disk and This game where
available, and X resets that setting to its parent. The inspector names
the source, shows help and explains a more specific override.

During a Linux MiSTer session the same section reads the running menu.
The kit offers Core and, for a bound cartridge, This game. It applies most
changes immediately and marks options that wait for the next launch.
Back leaves the section without opening kit-wide settings over a game.

## Override cascade (`All Systems → System → Game`)

Stored sparsely in `tenfoot.json` under `overrides`:

```json
{
  "overrides": {
    "systems": {
      "pc386": {
        "display_refresh": "70hz",
        "cpu_hdmi_crt": "crt_full",
        "cpu_hdmi_mode": "beam"
      }
    },
    "games": {
      "pc386::doom": {
        "cpu_hdmi_crt": "none",
        "surround": false
      }
    }
  }
}
```

- **Overridable keys:** `display_refresh`, `surround`,
  `cpu_hdmi_mode`, `cpu_hdmi_crt`, `cpu_hdmi_scale` (extensible to `sound` and
  `controllers` as those controls land).
- **Effective resolution at launch / live sync:**
  `Effective(system, game)` resolves `game override → system override → default`.
  Setting a field back to its inherited parent value automatically prunes the
  redundant override key, and empty override maps are pruned cleanly.
- **Non-overridable sections** (`Folders`, `Firmware`, `Bluetooth`,
  `Network`, `Updates`, `Storage`, `About & help`, `Diagnostics`, `Attract`) stay
  kit-wide; opening one from a System/Game scope switches back to `All Systems`
  with an honest status message.
- **Active Overrides view:** Reachable from the Scope bar or `Y` on the Control
  Panel root; lists every System and Game with custom overrides, lets you jump
  straight to editing that scope, or clear it in one action.
