# ADV7513 HDMI transmitter & EDID driver (`adv7513/`)

`adv7513` provides a bare-metal Analog Devices ADV7513 HDMI TX driver and pure-Go
EDID 1.4 / CEA-861 parser over [i2c](../i2c/README.md).

- **Register parity:** Initialization (`Menu720p60Initialization`), mode selection
  (`Menu720p60Mode`), EDID trigger (`HDMIWake`), 48 kHz I2S audio setup
  (`ApplicationAudio48k`), and DE-generator packing match
  [adv7513.hpp](../../../../sources/libmister-runtime/src/native/adv7513.hpp).
- **Driver lifecycle (`Device`):** `ChipRevision`, `Status` (HPD, monitor sense,
  power, PLL lock, detected VIC), `PowerUp`/`PowerDown`, `Quiesce`,
  `InitMenu720p60`, `ConfigureAudio48k`, `BringUpMenu720p60` (revision check +
  720p60 init + non-fatal EDID/audio policy), and `ReadEDID` (polling `0x96[2]`
  and fetching base + CEA-861 extension blocks).
- **Board integration (`HDMIController`, `HDMISpec`):** Thread-safe
  `NewHDMIController` (`BringUp`, `Summary`, `PollHotplug`, `Quiesce`) and
  opt-in spec helpers `ParseHDMISpec`/`ValidateHDMISpec` consumed by `board`,
  `agentapi`, `cmd/tenfoot`, `cmd/fpgaload`, and `cmd/display`.
- **EDID parser (`ParseEDID`):** Validates block checksums and extracts monitor
  name, detailed timing descriptors (`PreferredTiming`), CEA VICs
  (`SupportsVIC`), HDMI VSDB physical address, and LPCM audio formats
  (`SupportsAudio48kLPCM`).

## DE25-Nano status (dormant on shipped `fpgaload` SD profiles)

- **`display --hdmi-*`:** Accepts any schema-8 firmware profile explicitly
  declaring `hdmi_i2c` (`owner: "hps-i2c"`, `bus: 0..4`,
  `fpga_i2c_excluded: true`).
- **`fpgaload --hdmi-*` (intentionally dormant):** `fpgaload` builds only from
  the byte-pinned [sd-profile.json](../../nano/sd-profile.json) or
  [sd-dma-profile.json](../../nano/sd-dma-profile.json). Neither declares
  `hdmi_i2c` because matched scanout designs still drive FPGA
  `HDMI_I2C_SCL`/`HDMI_I2C_SDA`, so every `fpgaload --hdmi-*` opt-in is refused
  by `hdmi_option` or the byte-exact profile pin in `build.py`
  (`tests/test_tamago_hdmi_build.py` enforces this refusal).
- **Fail-closed runtime gate:** Even a hand-linked binary or `FES/BOOT.JSON`
  override fails closed at runtime in `de25nano.OpenHDMI` (`authorizeHDMII2C`)
  against the compiled `profileHDMII2C*` constants. Enabling Nano `fpgaload`
  HDMI requires shipping a source-derived HPS-I2C routed SD profile excluding
  the FPGA I2C owner.
