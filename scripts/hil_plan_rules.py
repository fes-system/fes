"""Path classification rules, glob matching, and git commit helpers for HIL planning."""

import importlib
import importlib.util
from pathlib import Path
import re
import subprocess
import sys

_HERE = Path(__file__).resolve().parent


def load_sibling(module_name, package=None):
    """Load a sibling module in scripts/ across package, path, and isolated imports."""
    target = _HERE / f'{module_name}.py'
    if package:
        return importlib.import_module(f'{package}.{module_name}')
    existing = sys.modules.get(module_name)
    if existing is not None and getattr(existing, '__file__', None) == str(target):
        return existing
    if str(_HERE) in sys.path:
        return importlib.import_module(module_name)
    cache_name = f'_hil_plan_sibling_{module_name}'
    cached = sys.modules.get(cache_name)
    if cached is not None and getattr(cached, '__file__', None) == str(target):
        return cached
    spec = importlib.util.spec_from_file_location(cache_name, target)
    module = importlib.util.module_from_spec(spec)
    sys.modules[cache_name] = module
    spec.loader.exec_module(module)
    return module


# Rules with more than one deployed consumer. The rule names one and
# these are the others. Match the rule so that a more specific exclusion
# (e.g. documentation) always takes priority.
SHARED_CONSUMERS = {
    'sources/misteross/firmware/c64/**': ('core:de25-c64',),
    'sources/misteross/scripts/build_c64_openrom.py': ('core:de25-c64',),
    'sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v': ('core:de25-ramtest', 'core:de25-dreamcast'),
    'sources/misteross/cores/fes-common/rtl/sdram/fes_sdram_de25.v': ('core:de25-dreamcast',),
}

RULES = [
    ('scripts/parent_affected.py', 'none', None),
    # Development/checking tools produce no deployed bytes. Keep this list
    # explicit: build, image and package producers below still need their
    # artifact-specific hardware plan.
    *[(path, 'none', None) for path in (
        'scripts/affected.py', 'scripts/test_changed.py', 'scripts/ci_gate.py',
        'scripts/ci_simulations.py', 'scripts/ci_verilator.sh',
        'scripts/ci_tamago.sh', 'scripts/fesos_ci.py',
        'scripts/test_policy.py', 'scripts/parent_tests.py', 'scripts/host_tests.py',
        'scripts/check_deadcode.py', 'scripts/check_govet.py', 'scripts/check_diff.py', 'scripts/changed_paths.py',
        'scripts/check_doc_links.py', 'scripts/coordination.py', 'scripts/de25_runtime.py',
        'scripts/de25_dma_descriptor.py',
        'scripts/hil_plan.py', 'scripts/hil_plan_rules.py',
        'scripts/hil_plan_scripts.py', 'scripts/hil_plan_go.py',
        'scripts/hil_go_inventory.py', 'scripts/hil_go_imports.go',
        'scripts/de25_restore.py',
        'scripts/consistency.py', 'scripts/generate.py',
        'scripts/host_affected.py', 'scripts/runtime_tests.py', 'scripts/input_diagnostic.py',
        'scripts/bundle.py', 'scripts/core_catalog.py', 'scripts/nightly_qualification.py',
        'scripts/native_core.py', 'scripts/archive_validation.py',
    )],
    # Host-side HIL capture, conformance, smoke, and benchmark tools: they read
    # frames/audio or drive the FogCast CLI/API from the host and deploy zero
    # bytes to kit images, bundles, or core packages.
    *[(path, 'none', None) for path in (
        'config/de25-conformance.json',
        'config/de25-hil-games.toml',
        'scripts/de25_boot_screen.py',
        'scripts/de25_conformance.py',
        'scripts/de25_nds_fixture.py',
        'scripts/de25_pc386_smoke.py',
        'scripts/de25_quake_benchmark.py',
        'scripts/pcxt_game_audio_capture.py',
    )],
    # Powerboat's HILQ seal and D25 run scripts, and the plan that picks which
    # registered DE25 packages a head seals. They drive Quartus and the kit
    # from the host and deploy no bytes themselves; the packages they build are
    # planned by their own producer inputs.
    ('scripts/de25_seal_plan.py', 'none', None),
    ('scripts/powerboat/**', 'none', None),
    # The native permanent-owner kernel now compiles this same DMA driver.
    # Only its disabled KUnit translation unit remains software-test-only.
    ('image/kernel/de25-dma/de25_dma_test.c', 'none', None),
    ('image/kernel/de25-dma/*.md', 'none', None),
    ('image/kernel/de25-dma/**', 'full', 'de25-nano-linux'),
    # These helpers are inputs of the native owner-image/kernel recipe too,
    # despite their original off-board/test-oriented names.
    *[(path, 'full', 'de25-nano-linux') for path in (
        'scripts/de25_kernel_test.py', 'scripts/de25_kernel_platform.py', 'scripts/de25_kernel_sources.py',
        'scripts/de25_owner_image.py', 'scripts/de25_boot_contract.py', 'scripts/de25_boot_script.py',
        'scripts/de25_first_boot.py', 'scripts/de25_pr_bl31_fix.py',
        'scripts/de25_sdm_diagnostic.py',
    )],
    # This separate headless image needs a DE25 serial/SSH boot check. It is
    # never installed as a DE10 kit software bundle or native-integration image.
    ('image/de25-nano/**', 'full', 'de25-nano-linux'),
    ('image/**', 'full', 'image'), ('boot-media.lock.toml', 'full', 'boot-media'),
    ('containers/**', 'full', 'boot-media'), ('profiles/**', 'full', 'profile'),
    # Display metadata for the separately published host catalog; it is not
    # embedded in the image, kit software bundle or core package.
    ('config/core-library.toml', 'none', None),
    # Checked-in development inventory; it is not a deployed image input.
    ('config/hil-go-consumers.json', 'none', None),
    # Python workspace metadata and linter/test tool configuration only.
    ('pyproject.toml', 'none', None),
    ('config/**', 'full', 'config'), ('Makefile', 'full', 'build-system'),
    ('scripts/build.py', 'full', 'build-system'),
    ('scripts/environment.py', 'full', 'build-system'),
    # Docs, host tests and fixtures under the bare-metal tree deploy nothing.
    # Source does: TamaGo needs DE25 kit HIL, same as Linux. QEMU, host tests
    # and cross-builds stay the CI lane and do not replace that kit run.
    ('platform/embedded/**/*.md', 'none', None),
    ('platform/embedded/**/*_test.go', 'none', None),
    ('platform/embedded/**/*_test.c', 'none', None),
    ('platform/embedded/**/*_test.cpp', 'none', None),
    ('platform/embedded/**/tests/**', 'none', None),
    ('platform/embedded/**/testdata/**', 'none', None),
    ('platform/embedded/**', 'overlay', 'fesos'),
    ('scripts/media*.py', 'full', 'boot-media'), ('platform/**', 'full', 'platform'),
    ('sources/FogCast/build/**', 'full', 'image'),
    ('sources/FogCast/Makefile', 'full', 'build-system'),
    ('docs/**', 'none', None), ('**/docs/**', 'none', None), ('**/*.md', 'none', None),
    ('tests/**', 'none', None), ('sources/*/tests/**', 'none', None),
    ('**/*_test.go', 'none', None), ('**/testdata/**', 'none', None),
    ('examples/**', 'none', None), ('AGENTS.md', 'none', None),
    ('.github/**', 'none', None), ('.superpowers/**', 'none', None),
    ('**/.superpowers/**', 'none', None),
    ('sources/misteross/cores/*/sim/**', 'none', None),
    ('sources/libmister-runtime/tests/**', 'none', None),
    ('sources/misteross/scripts/sim_*', 'none', None),
    # The HIL run guards are the harness that drives a hardware run from
    # Powerboat: end of run, the cleanup gate and the run's verdict. They
    # deploy no bytes to a kit, so a change to them needs no core's overlay.
    # Their behaviour is checked in sources/misteross/tests/test_kit_hil.py,
    # and their hardware evidence is the next run that uses them. The lease
    # client kit.py beside them keeps its producer classification: the import
    # graph reaches it from an acceptance producer.
    ('sources/misteross/scripts/kit_hil.py', 'none', None),
    ('sources/misteross/tools/identity.py', 'none', None),
    ('sources/misteross/tools/audit_video_part_reads.py', 'none', None),
    ('sources/misteross/tools/source_view.py', 'none', None),
    # Definitions are checked through their generated deployed consumers below.
    ('sources/mister-packages/packages/board/de25_nano.yaml', 'none', None),
    ('sources/mister-packages/packages/fabric/fes_fabric_de25_ddr_probe.yaml', 'none', None),
    ('sources/mister-packages/packages/fabric/fes_fabric_de25_scanout.yaml', 'none', None),
    ('sources/mister-packages/packages/fabric/fes_fabric_de25_computer.yaml', 'none', None),
    ('sources/mister-packages/packages/fabric/fes_fabric_de25_ramtest.yaml', 'none', None),
    ('sources/mister-packages/packages/fabric/fes_fabric_de25_pr_control.yaml', 'none', None),
    # DE25 now has deployed MENU and ZX81 packages. Keep board-qualified names:
    # a DE10 package/HIL run cannot satisfy these consumers. Shared board code
    # conservatively selects both DE25 packages; it does not require an OS image.
    ('sources/misteross/boards/de25nano/producers/build_menu_package.py', 'overlay', 'core:de25-menu'),
    ('sources/misteross/boards/de25nano/producers/build_zx81_package.py', 'overlay', 'core:de25-zx81'),
    ('sources/misteross/boards/de25nano/producers/review_audio_clocks.py', 'overlay', 'core:de25-zx81'),
    ('sources/misteross/boards/de25nano/**/test_*.py', 'none', None),
    ('sources/misteross/boards/de25nano/**/*_tb.cpp', 'none', None),
    ('sources/misteross/boards/de25nano/**/*_harness.v', 'none', None),
    ('sources/misteross/boards/de25nano/**/sim.py', 'none', None),
    ('sources/misteross/boards/de25nano/**/*_sim.py', 'none', None),
    # Only the Verilator benches consume this board-specific lint config.
    ('sources/misteross/boards/de25nano/pcxt/video.vlt', 'none', None),
    # The managed SDRAM smoke embeds the scanner and controller from the
    # standalone lane; those files now have deployed DE25 consumers.
    ('sources/misteross/boards/de25nano/ramtest/managed/**', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/boards/de25nano/ramtest/scan.v', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/boards/de25nano/ramtest/sdram.v', 'overlay', 'core:de25-ALL'),
    ('sources/misteross/boards/de25nano/ramtest_managed/**', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/boards/de25nano/producers/build_ramtest_package.py', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/boards/de25nano/zx81/hps/**', 'overlay', 'core:de25-zx81'),
    ('sources/misteross/boards/de25nano/zx81/rtl/**', 'overlay', 'core:de25-zx81'),
    # The packaged ZX81 loads these.
    ('sources/misteross/boards/de25nano/zx81/audio_review.py', 'overlay', 'core:de25-zx81'),
    ('sources/misteross/boards/de25nano/zx81/build.py', 'overlay', 'core:de25-zx81'),
    ('sources/misteross/boards/de25nano/zx81/firmware.py', 'overlay', 'core:de25-zx81'),
    # These remaining diagnostics have no deployed package consumer.
    *[('sources/misteross/boards/de25nano/' + path, 'none', None) for path in (
        'blinky.v', 'blinky.sv', 'blinky_tb.cpp', 'pins.qsf', 'clocks.sdc',
        'Makefile', 'test_build.py', 'test_de25nano.py', 'sim/**',
        'ramtest/**', 'link-proof/**', 'reference-computer/**', 'zx81/**',
    )],
    ('sources/misteross/boards/de25nano/splash/sim_models.v', 'none', None),
    ('sources/misteross/boards/de25nano/splash/**', 'full', 'de25-nano-linux'),
    ('sources/misteross/boards/de25nano/cdi/**', 'overlay', 'core:de25-cdi'),
    ('sources/misteross/boards/de25nano/producers/build_cdi_package.py', 'overlay', 'core:de25-cdi'),
    ('sources/misteross/boards/de25nano/shared-rtl/fes_cdi_core.sv', 'overlay', 'core:de25-cdi'),
    ('sources/misteross/boards/de25nano/**', 'overlay', 'core:de25-ALL'),
    # These exact validation/generation tools have no deployed binary consumer.
    # A changed emitted artifact is classified through its actual consumer path.
    ('sources/mister-packages/cmd/mister-packages/main.go', 'none', None),
    ('sources/mister-packages/internal/pack/board.go', 'none', None),
    ('sources/mister-packages/internal/pack/load.go', 'none', None),
    ('sources/mister-packages/internal/emitc/emitc.go', 'none', None),
    ('sources/mister-packages/**', 'full', 'package-format'),
    ('sources/libmister-runtime/**', 'overlay', 'mister-runtime'),
    ('sources/FogCast/cmd/mister-agent/**', 'overlay', 'mister-agent'),
    ('sources/FogCast/cmd/fogcast-tenfoot/**', 'overlay', 'fogcast-tenfoot'),
    # The kit bundle's bin/fogcast-kit is cmd/fogcast-api built under the kit's
    # name (#863 slice 5), so a change ships in both the bundle and the host.
    ('sources/FogCast/cmd/fogcast-api/**', 'overlay', 'kit-go+host'),
    ('sources/FogCast/cmd/fogcast/**', 'overlay', 'host:fogcast'),
    # These operator clients run on the host and are not installed in an image.
    ('sources/FogCast/cmd/fes-update/**', 'overlay', 'host:fes-update'),
    ('sources/FogCast/cmd/fes-software/**', 'overlay', 'host:fes-software'),
    ('sources/FogCast/cmd/fes-kit-bundle/**', 'overlay', 'host:fes-kit-bundle'),
    ('sources/FogCast/cmd/target-image-lock/**', 'overlay', 'host:target-image-lock'),
    # Built on request but not installed by the kit image or software bundle.
    ('sources/FogCast/cmd/fes-parts/**', 'none', None),
    ('sources/FogCast/cmd/fes-catalog-publish/**', 'none', None),
    # Regenerates the committed licenses/kit-software-notices.txt; the bundle
    # ships that file, which the FogCast rule below classifies.
    ('sources/FogCast/cmd/kit-software-notices/**', 'none', None),
    ('sources/FogCast/internal/catalogpublish/**', 'none', None),
    # The Spectrum simulations' restore-stream and disk-image writers; no
    # image, bundle or package ships them, and the host converts snapshots and
    # disks in fogcast-api.
    ('sources/FogCast/cmd/fes-spectrum-restore/**', 'none', None),
    ('sources/FogCast/cmd/fes-spectrum-disk/**', 'none', None),
    # RetainArchive and Archive ship on the FesOS kit path. The callsite
    # boundary is guarded in test_hil_plan.py. Import reachability must not
    # also classify this file as a Linux kit binary (see EMBEDDED_ONLY_GO_INPUTS).
    ('sources/FogCast/corepackage/archive.go', 'overlay', 'fesos'),
    ('sources/FogCast/cmd/*/**', 'full', 'fogcast-unmapped-command'),
    # ui/** is compiled into fogcast-kit, fogcast-tenfoot and fogcast-api, so it
    # falls through to kit-go+host below.
    # Imported only by cmd/target-image-lock, which no overlay artifact runs.
    ('sources/FogCast/internal/targetimage/**', 'overlay', 'host:target-image-lock'),
    # Imported only by cmd/fes-update, the host appliance update client, to read
    # a release image's software base record. No overlay artifact runs it.
    ('sources/FogCast/internal/ext4image/**', 'overlay', 'host:fes-update'),
    # The immutable bundle producer and stable base supervisor share this code;
    # replacing the Go kit services cannot validate or replace those consumers.
    ('sources/FogCast/appliance/software/**', 'full', 'kit-software'),
    # Release confirm and the boot-ticket rewrite. On a trial boot the image's
    # mister-agent runs these; fes-kit-software does not open the bundle store.
    ('sources/FogCast/appliance/store/**', 'full', 'appliance-trial'),
    # The agent's confirm reconcile and boot-ticket repair, linked into that
    # same image agent (and into /usr/sbin/fes-kit-data for the ticket read).
    ('sources/FogCast/internal/applianceupdate/**', 'full', 'appliance-trial'),
    # FAT splash publish. On an fes-update trial boot the image's mister-agent
    # refreshes idle.rbf when the trial is confirmed and writes the restored
    # image's splash when a rollback is confirmed. The store prunes that staged
    # splash with the image. fes-kit-software does not start the bundle agent
    # for that boot, so a bundle install cannot exercise this package.
    ('sources/FogCast/internal/appliancesplash/**', 'full', 'appliance-trial'),
    # The fes-kit-data storage gate. It runs as the image's /usr/sbin/fes-kit-data,
    # which refuses the bundle store while the boot is still a trial.
    ('sources/FogCast/internal/appliancedata/**', 'full', 'storage-gate'),
    # Appliance packages linked into an image-only binary. A bundle cannot
    # replace fes-boot (platform/cmd/fes-boot), fes-kit-data
    # (sources/FogCast/cmd/fes-kit-data), or the image's trial-startup
    # supervisor (platform/cmd/fes-kit-software). go list -deps on those three
    # reports the imports below. store and software are already full above.
    # Overlay code also imports these packages; missing the image binary is
    # worse than retesting an overlay edit on a full image. *_test.go is none.
    #   github.com/fes-system/fes/sources/software/appliance            fes-boot, fes-kit-data
    #     (sources/FogCast/appliance/*.go; release.go is the only non-test file)
    #   github.com/fes-system/fes/sources/software/appliance/blockprobe fes-boot, fes-kit-data,
    #                                                  fes-kit-software
    #   github.com/fes-system/fes/sources/software/appliance/softwarecontrol
    #                                                  fes-kit-software, and
    #                                                  fes-kit-data via
    #                                                  applianceupdate -> agent -> protocol
    ('sources/FogCast/appliance/*.go', 'full', 'appliance-trial'),
    ('sources/FogCast/appliance/blockprobe/**', 'full', 'appliance-trial'),
    ('sources/FogCast/appliance/softwarecontrol/**', 'full', 'kit-software'),
    ('sources/FogCast/**', 'overlay', 'kit-go+host'),
    # kit_software.py stages bundled objects for the host. Its catalog
    # objects can also be installed separately on an existing system.
    ('scripts/bundled_firmware.py', 'overlay', 'kit-go+host'),
    # The replaceable C64 firmware is linked or uploaded on launch.
    ('sources/misteross/firmware/c64/**', 'overlay', 'core:c64'),
    ('sources/misteross/scripts/build_c64_openrom.py', 'overlay', 'core:c64'),
    ('sources/misteross/toolchain.lock', 'overlay', 'core:ALL'),
    ('sources/misteross/toolchains/*.lock', 'overlay', 'core:{lock}'),
    # The shared SDRAM controller's packaged consumers (#2451): the DE10 RAM
    # tester since S2, the managed DE25 RAM tester since S3 (SHARED_CONSUMERS
    # below adds it to the controller). A core that adopts it adds itself
    # here. Its benches and part tables deploy nothing.
    ('sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v', 'overlay', 'core:ramtest'),
    ('sources/misteross/cores/fes-common/rtl/sdram/fes_sdram_de10.v', 'overlay', 'core:ramtest'),
    ('sources/misteross/cores/fes-common/rtl/sdram/fes_sdram_de25.v', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/cores/fes-common/rtl/sdram/fes_sdram_de25_avalon.v', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/cores/fes-common/rtl/sdram/fes_sdram_de25_sweep.v', 'overlay', 'core:de25-ramtest'),
    ('sources/misteross/cores/fes-common/rtl/sdram/**', 'none', None),
    ('sources/misteross/cores/fes-common/sim/sdram/**', 'none', None),
    ('sources/misteross/cores/fes-common/**', 'overlay', 'core:ALL'),
    # The splash produces the boot /idle.rbf, not a .fcore.
    ('sources/misteross/cores/fes-splash/**', 'full', 'image-splash'),
    ('sources/misteross/scripts/build_fes_splash*', 'full', 'image-splash'),
    # Video parts ship as separate part archives the overlay cannot attest.
    ('sources/misteross/scripts/*video_part*', 'full', 'video-part'),
    # Expansion archives are independent of the core packages an overlay loads.
    # The full-image plan escalates the change; the archive still needs its own
    # build and artifact-specific validation (the default image does not ship it).
    ('sources/misteross/scripts/*slot_card*', 'full', 'expansion-archive'),
    ('sources/misteross/scripts/build_coleco_bus_diagnostic.py', 'full', 'expansion-archive'),
    ('sources/misteross/scripts/build_coleco_sgm.py', 'full', 'expansion-archive'),
    ('sources/misteross/scripts/build_zx81_bus_validation_cart.py', 'full', 'expansion-archive'),
    # fes.pcp5 and fes.cdi are registered only for de25-nano in
    # config/core-recipes.toml, so their deployed RTL routes to a DE25 core.
    ('sources/misteross/cores/fes-pcp5/**', 'overlay', 'core:de25-pcp5'),
    ('sources/misteross/cores/fes-cdi/**', 'overlay', 'core:de25-cdi'),
    ('sources/misteross/cores/*/**', 'overlay', 'core:{core}'),
    ('sources/misteross/scripts/build_fes_*', 'overlay', 'core:{script}'),
    ('sources/misteross/scripts/**', 'overlay', 'core:ALL'),
    ('sources/misteross/boards/**', 'overlay', 'core:ALL'),
    # The sealed splash is the boot /idle.rbf, owned by the image, not a core package.
    ('sources/misteross/sealed/fes-de25-splash*', 'full', 'de25-nano-linux'),
    ('sources/misteross/sealed/**', 'full', 'image-splash'),
    ('sources/misteross/Makefile', 'overlay', 'core:ALL'),
]
RANK = {'none': 0, 'overlay': 1, 'full': 2}
SHA40 = re.compile(r'^[0-9a-fA-F]{40}$')


def glob_matches(path, pattern):
    """Match the small glob syntax used by the classifier rules."""
    pieces = []
    index = 0
    while index < len(pattern):
        if pattern.startswith('**/', index):
            pieces.append('(?:.*/)?')
            index += 3
        elif pattern.startswith('**', index):
            pieces.append('.*')
            index += 2
        elif pattern[index] == '*':
            pieces.append('[^/]*')
            index += 1
        elif pattern[index] == '?':
            pieces.append('[^/]')
            index += 1
        else:
            pieces.append(re.escape(pattern[index]))
            index += 1
    return re.fullmatch(''.join(pieces), path) is not None


def classify_path(path):
    path = path.replace('\\', '/')
    # DE25 package inputs live under the board namespace so edits cannot alter
    # DE10 source closures. Keep their deployed package consumers explicit.
    de25 = {
        'sources/misteross/boards/de25nano/producers/build_menu_package.py':
            ('core:de25-menu', ('core:de25-zx81',)),
        'sources/misteross/boards/de25nano/producers/build_zx81_package.py':
            ('core:de25-zx81', ()),
        'sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_package.py':
            ('core:de25-hdmi-pr-shell', ()),
        'sources/misteross/boards/de25nano/producers/build_hdmi_pr_shell_release.py':
            ('core:de25-hdmi-pr-shell', ()),
        'sources/misteross/boards/de25nano/producers/build_hdmi_pr_persona_package.py':
            ('core:de25-hdmi-pr-shell', ()),
        'sources/misteross/boards/de25nano/producers/review_audio_clocks.py':
            ('core:de25-zx81', ()),
        'sources/misteross/boards/de25nano/package/core_package.py':
            ('core:de25-menu', ('core:de25-zx81',)),
        'sources/misteross/boards/de25nano/package/export_core_package.py':
            ('core:de25-menu', ('core:de25-zx81',)),
        'sources/misteross/boards/de25nano/shared-rtl/fes_menu_reader.v':
            ('core:de25-menu', ('core:de25-zx81',)),
        'sources/misteross/boards/de25nano/shared-rtl/fes_menu_video.v':
            ('core:de25-menu', ('core:de25-zx81',)),
    }
    local = de25.get(path)
    if local is None and path.startswith('sources/misteross/boards/de25nano/shared-rtl/'):
        name = Path(path).name
        if name in ('fes_menu_control.v', 'fes_menu_ddr.v',
                    'fes_menu_endpoint.v', 'fes_menu_top.v'):
            local = ('core:de25-menu', ())
        elif name in ('fes_computer_mailbox.v', 'fes_display_plane.v'):
            local = ('core:de25-zx81', ())
    if (local is None
            and (path.startswith('sources/misteross/boards/de25nano/hdmi_pr_shell/')
                 or re.match(r'sources/misteross/boards/de25nano/[^/]+/hdmi_pr_persona/', path))
            and not path.endswith('.md')):
        local = ('core:de25-hdmi-pr-shell', ())
    if local is not None:
        component, consumers = local
        row = {'path': path, 'class': 'overlay', 'component': component,
               'rule': 'DE25 board-local package input'}
        if consumers:
            row['consumers'] = list(consumers)
        return row
    for pattern, category, component in RULES:
        if glob_matches(path, pattern):
            if component and '{' in component:
                if component == 'core:{lock}':
                    name = Path(path).stem
                elif component == 'core:{core}':
                    name = path.split('/')[3].removeprefix('fes-')
                else:
                    name = Path(path).stem.removeprefix('build_').removeprefix('fes_')
                    name = re.sub(r'_video_part.*$', '', name)
                    name = re.sub(r'_(?:socket_dev|socket_v\d+|quartus|package|oss)$', '', name)
                    name = name.replace('_', '-')
                component = 'core:' + name
            return {'path': path, 'class': category, 'component': component,
                    'rule': pattern}
    return {'path': path, 'class': 'full', 'component': 'UNRECOGNISED',
            'rule': '(no rule; fail-safe)'}


def full_sha(value, label):
    if not SHA40.fullmatch(value):
        raise ValueError(f'{label} must be a full 40-hex SHA')
    return value.lower()


def git_commit(repo, sha):
    sha = full_sha(sha, 'commit')
    result = subprocess.run(['git', '-C', str(repo), 'rev-parse', '--verify',
                             '--end-of-options', sha + '^{commit}'],
                            text=True, capture_output=True)
    if result.returncode:
        raise ValueError(f'commit does not resolve: {sha}')
    return result.stdout.strip()
