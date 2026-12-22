"""CLI parser and argument validation for the TamaGo QEMU/Nano runner."""
import argparse
from pathlib import Path
import subprocess


def build_parser(root, doc):
    parser = argparse.ArgumentParser(description=doc)
    parser.add_argument("program", choices=("probe", "mapcheck", "smp", "fabric", "packages", "admission", "play", "tenfoot", "storage", "sdwrite", "sdfile", "keyboard", "network", "programfetch", "display", "fpga", "sdpackages", "hpsio", "usbcheck", "fpgaload"))
    parser.add_argument("--export-root", type=Path, help="private Nano export root containing FES/CORESEL.JSN and FES/UI.JSON (programfetch only)")
    parser.add_argument("--program-id", help="catalogue ID from the selected export (programfetch only)")
    parser.add_argument("--compiler", required=True, type=Path)
    parser.add_argument("--qemu", type=Path)
    parser.add_argument("--board", choices=("qemu", "de25-nano"), default="qemu")
    parser.add_argument("--arm64-features", action="store_true",
                        help="opt-in EL1 system-register CPU feature discovery for the pinned Nano compiler; no ISA flags are forced")
    parser.add_argument("--profile", type=Path, help="required firmware handoff JSON for Nano cross-build")
    parser.add_argument("--package-id", help="independently expected package ID for the Nano sdpackages diagnostic")
    parser.add_argument("--sd-write-plan", type=Path, help="independently bound spare-card plan; Nano sdwrite or sdfile only")
    parser.add_argument("--writable-storage-plan", type=Path, help="trusted card/recovery plan for the selected native Tenfoot installer")
    parser.add_argument("--appliance-writable-storage", action="store_true",
                        help="dual-boot appliance writable FAT mount without build-time card CID/MBR pinning (mutually exclusive with --writable-storage-plan)")
    parser.add_argument("--fesdata3-writable", action="store_true",
                        help="mount shared FESDATA3 ext4 partition read-write alongside --appliance-writable-storage")
    parser.add_argument("--panic-reboot", action="store_true",
                        help="log panic stack trace and invoke PSCI system reset on unhandled main panic (dual-boot Linux fallback)")
    parser.add_argument("--de25-parity-profile", action="store_true",
                        help="enable DE25-Nano dual-boot parity defaults (shared shell, PR shell + shared SD on PIO profile, standard cores, writable appliance+FESDATA3, fast SD, 20s WDT, panic-reboot, shared USB, DHCP)")
    parser.add_argument("--sd-transfer-clock", type=int, choices=(25000000, 50000000), default=0,
                        help="opt in to 25 MHz or 50 MHz data transfers for bound Nano sdfile or writable native Tenfoot")
    parser.add_argument("--sd-bus-width", type=int, choices=(1, 4), default=1,
                        help="opt in to 4-bit SD bus width on Nano fpgaload (default 1)")
    parser.add_argument("--sd-multi-block", action="store_true",
                        help="opt in to CMD18/CMD25 multi-sector SD transfers on Nano fpgaload")
    parser.add_argument("--sd-cmd23", action="store_true",
                        help="opt in to CMD23 pre-defined block count on Nano fpgaload (requires --sd-multi-block)")
    parser.add_argument("--sd-adma2", action="store_true",
                        help="opt in to SDHCI ADMA2 DMA transfers on Nano fpgaload (requires EL3 SMMU SD-DMA bypass)")
    parser.add_argument("--sd-shared", action="store_true",
                        help="opt in to concurrent PIO SD ownership alongside active FPGA cores and confirmed Ethernet (requires --nano-shared-sd in BL31)")
    parser.add_argument("--sd-scratch-inspect", action="store_true", help="read-only candidate plan discovery; Nano storage diagnostic only")
    parser.add_argument("--hps-first-project", type=Path, help="sealed HPS-first project for the Nano context diagnostics")
    parser.add_argument("--shared-core-shell", action="store_true", help="opt-in fixed upload shell for trusted SD packages")
    parser.add_argument("--de25-standard-cores", action="store_true",
                        help="opt in to loading and running all 13 DE25 standard cores on the shared native upload shell")
    parser.add_argument("--pr-shell", action="store_true",
                        help="opt in to persistent HDMI+PR static shell support (de25-hdmi-pr-shell-v1)")
    parser.add_argument("--hps-window-base", default="",
                        help="optional physical HPS DDR base address for DE25 HPS window cores")
    parser.add_argument("--hps-window-span", default="",
                        help="optional byte span for DE25 HPS window cores (requires --hps-window-base)")
    parser.add_argument("--c64-build", type=Path, help="native C64 FPGA producer build with its signoff fit")
    parser.add_argument("--c64-package", type=Path, help="sealed native C64 archive")
    parser.add_argument("--c64-rom", type=Path, help="36 KiB C64 firmware bundle")
    parser.add_argument("--c64-d64", type=Path, help="optional read-only 35-track D64")
    parser.add_argument("--c64-network-scope", action="store_true",
                        help="pair the MAC client with one source-verified C64 control endpoint")
    parser.add_argument("--paired-ethernet", action="store_true",
                        help="build the matched C64 PIO launcher MAC0 client; requires --network-dhcp")
    parser.add_argument("--spectrum48-build", type=Path, help="native Spectrum FPGA producer build with its signoff fit")
    parser.add_argument("--spectrum48-package", type=Path, help="sealed native Spectrum companion archive")
    parser.add_argument("--spectrum48-rom", type=Path, help="16 KiB ROM for the native Spectrum companion")
    parser.add_argument("--spectrum48-tape", type=Path, help="optional tape file for the Spectrum SD catalogue")
    parser.add_argument("--menu-project", type=Path, help="separately sealed menu companion for selected Nano computer programs")
    parser.add_argument("--usb-input", choices=("boot-keyboard", "gamepad"), help="explicit input protocol for the Nano usbcheck diagnostic")
    parser.add_argument("--shared-usb-input", choices=("boot-keyboard", "gamepad", "multi"), help="retain owned USB with selected serial Tenfoot/core/SD transitions")
    parser.add_argument("--tenfoot-uart-only", action="store_true", help="use UART input with the matched native Tenfoot profile while leaving USB unclaimed")
    parser.add_argument("--ddr-read", action="store_true", help="opt in to the fixed read-only FPGA DDR diagnostic (Nano fpgaload only)")
    parser.add_argument("--menu-present", action="store_true", help="present three Tenfoot frames through the sealed two-slot menu and independently close through firmware (Nano fpgaload only)")
    parser.add_argument("--computer-control", action="store_true", help="opt in to the owned control-only ZX81 command diagnostic (Nano fpgaload only)")
    parser.add_argument("--computer-reload", action="store_true", help="run two fixed-package load/Run/return cycles; requires --computer-control")
    parser.add_argument("--computer-storage-return", action="store_true", help="enable owned SD return and fresh retention between computer sessions")
    parser.add_argument("--selected-programs", action="store_true", help="enable repeated selected-program execution for native Tenfoot (requires computer control, rearming, storage return and --tenfoot-serial)")
    parser.add_argument("--firmware-rom", type=Path, help="separate exact firmware image for the sealed Nano held-ROM profile")
    parser.add_argument("--rom-host-go", type=Path, help="host Go compiler for the shared retained ROM linker; required with --firmware-rom")
    parser.add_argument("--zx81-tape", type=Path, help="optional ZX81 .P image for the shared-shell SD catalogue")
    parser.add_argument("--initial-tape", action="store_true", help="select the matched secure initial-tape service; requires native computer ROM, shared USB and selected Tenfoot")
    parser.add_argument("--retain-configuration", action="store_true", help="retain the first program source and metadata after completion; reject reuse until reboot")
    parser.add_argument("--tenfoot-serial", action="store_true", help="run the full native Tenfoot app with explicit state-only UART output; requires --selected-programs, no HDMI grant")
    parser.add_argument("--c64-disk-swap", action="store_true",
                        help="opt in to retaining a native C64 disk set from FES/DISKSET.JSON")
    parser.add_argument("--display-modes", action="store_true",
                        help="offer the experimental 50 Hz HDMI output setting in Tenfoot")
    parser.add_argument("--lifecycle-trace", action="store_true",
                        help="record native launch checkpoints and USB shortcut state changes (Nano fpgaload only)")
    parser.add_argument("--verify-menu-arena", action="store_true",
                        help="verify full 7.37 MB menu arena readback on every frame (DE25 fpgaload --tenfoot-serial diagnostic)")
    parser.add_argument("--watchdog-timeout", type=int, default=0,
                        help="opt-in DesignWare APB watchdog timeout in seconds [1, 60] (Nano fpgaload --tenfoot-serial only; requires --watchdog-clock-hz)")
    parser.add_argument("--watchdog-clock-hz", type=int, default=0,
                        help="explicit Agilex 5 L4 watchdog clock frequency in Hz [1000000, 400000000] (requires --watchdog-timeout)")
    parser.add_argument("--hdmi-bus", type=int, default=None,
                        help="opt-in Agilex 5 DW_apb_i2c bus index [0, 4] for ADV7513 HDMI TX (Nano display with hdmi_i2c profile; dormant on shipped fpgaload SD profiles)")
    parser.add_argument("--hdmi-clock-hz", type=int, default=0,
                        help="optional Agilex 5 I2C input clock frequency in Hz [2000000, 400000000] (requires --hdmi-bus)")
    parser.add_argument("--hdmi-addr", default="",
                        help="optional ADV7513 7-bit I2C address 0x39 or 0x3d (requires --hdmi-bus; default 0x39)")
    parser.add_argument("--hdmi-audio", action="store_true",
                        help="opt in to 48 kHz LPCM HDMI audio packets when supported by EDID (requires --hdmi-bus)")
    parser.add_argument("--network-dhcp", action="store_true",
                        help="opt in to DHCPv4 + T1/T2 lease renewal on network-enabled Nano fpgaload --tenfoot-serial")
    parser.add_argument("--network-dhcp-hostname", default="",
                        help="optional DHCPv4 option 12 hostname (requires --network-dhcp)")
    parser.add_argument("--network-sntp-server", default="",
                        help="optional IPv4 SNTPv4 server to sync UTC clock on network-enabled Nano fpgaload --tenfoot-serial")
    parser.add_argument("--network-sntp-port", type=int, default=0,
                        help="optional UDP port for --network-sntp-server (default 123)")
    parser.add_argument("--network-allow-100m", action="store_true",
                        help="opt in to XGMAC 100BASE-TX full duplex alongside 1000BASE-T on network-enabled Nano fpgaload --tenfoot-serial")
    parser.add_argument("--network-recover-link-flap", action="store_true",
                        help="opt in to non-fatal PHY carrier flap recovery + link-up DHCP verification on network-enabled Nano fpgaload --tenfoot-serial")
    parser.add_argument("--agent-port", type=int, default=0,
                        help="opt-in TCP port [1, 65535] for FogCast targethttp API on network-enabled Nano fpgaload --tenfoot-serial (dormant on shipped SD profiles)")
    parser.add_argument("--agent-target-id", default="",
                        help="opt-in lowercase UUID target_id for Nano fpgaload agentapi (required with --agent-mdns)")
    parser.add_argument("--agent-allow-unauthenticated", action="store_true",
                        help="allow unauthenticated Nano agentapi requests instead of loading FES/AGENT.TOK from FAT32 (for closed tests only)")
    parser.add_argument("--agent-mdns", action="store_true",
                        help="opt in to _fogcast._tcp mDNS advertisement on network-enabled Nano fpgaload (requires --agent-target-id)")
    parser.add_argument("--agent-instance", default="",
                        help="optional mDNS service instance name (requires --agent-mdns)")
    parser.add_argument("--agent-host", default="",
                        help="optional mDNS .local hostname (requires --agent-mdns)")
    parser.add_argument("--agent-ota", action="store_true",
                        help="opt in to /v1/ota* A/B endpoints on network-enabled Nano fpgaload (requires --writable-storage-plan)")
    parser.add_argument("--agent-packages", action="store_true",
                        help="opt in to /v1/core-packages and /v1/core-selections endpoints on network-enabled Nano fpgaload (requires --writable-storage-plan)")
    parser.add_argument("--agent-controllable", action="store_true",
                        help="opt in to remote launch/stop control on native agentapi (requires paired-menu Tenfoot and authenticated network)")
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--module-cache", type=Path,
                        default=root / "out/embedded-base-tools/tamago/mod")
    parser.add_argument("--host", type=Path, default=root / "out/embedded-base-tools/fogcast-host",
                        help="FogCast embedded host executable (tenfoot only)")
    parser.add_argument("--disk", type=Path,
                        help="persistent regular FAT32 image beneath out/; created if absent")
    parser.add_argument("--input", choices=("usb", "uart"), default="usb",
                        help="explicit keyboard backend (tenfoot only)")
    parser.add_argument("--dhcp", action="store_true",
                        help="acquire guest IPv4 via DHCPv4 instead of static addressing (QEMU network only)")
    parser.add_argument("--interactive", action="store_true",
                        help="keep tenfoot running; USB keys use the QEMU window, Ctrl-] in terminal exits")
    parser.add_argument("--display", default=None,
                        help="QEMU display backend: defaults to sdl interactively, none for checks")
    parser.add_argument("--timeout", type=float, default=90,
                        help="startup or per-action deadline, seconds (not interactive runtime)")
    return parser


def parse_and_validate_args(root, require_experiment, doc, argv=None):
    parser = build_parser(root, doc)
    args = parser.parse_args(argv)
    try:
        require_experiment()
    except ValueError as error:
        parser.error(str(error))
    if args.program == "programfetch":
        if args.board != "qemu" or args.export_root is None or not args.program_id:
            parser.error("programfetch requires QEMU, --export-root and --program-id")
    elif args.export_root is not None or args.program_id is not None:
        parser.error("--export-root and --program-id require programfetch")
    if args.dhcp and (args.board != "qemu" or args.program != "network"):
        parser.error("--dhcp requires QEMU network")
    if args.board == "de25-nano":
        from build import build
        try:
            build(args)
        except (ValueError, OSError, subprocess.CalledProcessError) as error:
            parser.error(str(error))
        return None, None, None
    if any((args.shared_core_shell, args.de25_standard_cores, args.pr_shell, args.spectrum48_build, args.spectrum48_package, args.spectrum48_rom, args.spectrum48_tape,
            args.c64_build, args.c64_package, args.c64_rom, args.c64_d64, args.c64_disk_swap, args.zx81_tape, args.tenfoot_uart_only)):
        parser.error("native upload shell requires --board de25-nano")
    if args.arm64_features:
        parser.error("--arm64-features requires --board de25-nano")
    if (args.sd_write_plan is not None or args.writable_storage_plan is not None or args.appliance_writable_storage
            or args.fesdata3_writable or args.program in ("sdwrite", "sdfile") or args.sd_scratch_inspect or args.sd_transfer_clock):
        parser.error("SD write diagnostics require --board de25-nano")
    if args.sd_bus_width != 1 or args.sd_multi_block or args.sd_cmd23 or args.sd_adma2 or args.sd_shared:
        parser.error("SD transport options require --board de25-nano")
    if (args.menu_project is not None or args.firmware_rom is not None or args.rom_host_go is not None or args.shared_usb_input is not None
            or args.usb_input is not None or args.profile is not None or args.package_id is not None or args.hps_first_project is not None
            or args.ddr_read or args.menu_present or args.computer_control or args.computer_reload or args.computer_storage_return
            or args.selected_programs or args.tenfoot_serial or args.retain_configuration or args.initial_tape or args.lifecycle_trace
            or args.verify_menu_arena or args.display_modes
            or args.watchdog_timeout or args.watchdog_clock_hz or args.hdmi_bus is not None or args.hdmi_clock_hz or args.hdmi_addr
            or args.hdmi_audio or args.c64_network_scope or args.paired_ethernet or args.network_dhcp or args.network_dhcp_hostname or args.network_sntp_server or args.network_sntp_port
            or args.network_allow_100m or args.network_recover_link_flap or args.agent_port or args.agent_target_id
            or args.agent_allow_unauthenticated or args.agent_mdns or args.agent_instance or args.agent_host or args.agent_ota or args.agent_packages
            or args.agent_controllable or args.hps_window_base or args.hps_window_span
            or args.panic_reboot or args.de25_parity_profile):
        parser.error("--profile, --package-id and --hps-first-project require --board de25-nano")
    if args.program in ("fpga", "sdpackages", "hpsio", "usbcheck", "fpgaload"):
        parser.error("this diagnostic requires the Nano firmware service; QEMU does not emulate it")
    if args.qemu is None:
        parser.error("--board qemu requires --qemu")
    output = args.output.resolve()
    if output.exists():
        parser.error("output exists; choose a new directory to retain earlier evidence")
    if not output.is_relative_to(root / "out"):
        parser.error("output must be beneath this worktree's out/ directory")
    if args.timeout <= 0 or args.timeout > 300:
        parser.error("timeout must be in (0, 300] seconds")
    if args.interactive and args.program != "tenfoot":
        parser.error("--interactive requires tenfoot")
    disk = (args.disk or output / "fat32.img").resolve()
    if args.program in ("packages", "admission", "play", "programfetch") and disk.exists():
        parser.error("package diagnostics require a fresh disk image")
    if not disk.is_relative_to(root / "out") or (disk.exists() and not disk.is_file()):
        parser.error("disk must be a regular file beneath this worktree's out/")
    if args.program == "storage" and not disk.is_file():
        parser.error("storage requires --disk with an existing FAT32 regular-file image")
    if "," in str(output) or "," in str(disk):
        parser.error("output/disk paths cannot contain a comma (QEMU option separator)")
    return args, output, disk
