"""Parent regression groups for reviewed component and parent inputs.

Shared implementation, configuration and unknown inputs remain full-suite. This
is an explicit integration boundary, not an inferred Python dependency graph.
Unassigned new test modules always run until their ownership is reviewed.
"""
import functools
import os
import re
from pathlib import Path, PurePosixPath
import subprocess

try:
    from scripts import host_affected
    from scripts.affected import documentation as affected_documentation, fesos_fogcast_input
except ImportError:
    import host_affected
    from affected import documentation as affected_documentation, fesos_fogcast_input


DOCS_PATH_LITERAL = re.compile(r'(?<![\w/.-])docs/[\w./-]*[\w/-]')


def names(text):
    return frozenset('test_' + name for name in text.split())


GROUPS = {
    'policy': names('''affected archive_validation check_deadcode check_diff check_doc_links check_govet ci_gate
        ci_workflow consistency generate hil_plan hil_go_inventory host_affected
        image_assembly parent_affected fesos_ci test_changed test_policy
        v1_firmware_licensing_doc'''),
    'build': names('''build_diagnostics dev_snapshot import_modules inputs
        image_artifacts kit_software module_sources native_dev receipt source_status staging status'''),
    'packages': names('''artifact_cache bundle design_cache core_build core_catalog core_dev
        core_dev_accept core_key_nightly nightly_qualification factory_video_parts factory_video_publication
        optional_cores recipes rom_package_pipeline'''),
    'media': names('''appliance appliance_expand_dry_run appliance_media de25_appliance_workflow de25_source_workflow block_probe
        image_passes image_toolchain kit_sdk launcher_provision media media_host media_image
        media_inputs platform'''),
    'acceptance': names('''atari_st_demo_input atari_st_demo_media atari_st_disk_diagnostic
        atari_st_io_diagnostic atari_st_memory_diagnostic atari_st_ram_write_trace
        atari_st_raster_trace atari_st_rendered_capture frame_trace_summary gpu_lease
        input_diagnostic kit_software_acceptance package_acceptance
        package_acceptance_isolated pcxt_capture_fanout pcxt_diagnostic_acceptance
        pcxt_digger_readiness pcxt_dos_application_acceptance
        pcxt_dos_hil_acceptance pcxt_dos_keyboard_acceptance pcxt_floppy_diagnostic_acceptance
        pcxt_floppy_persistence_acceptance pcxt_game_audio_capture pcxt_gameplay_capture
        pcxt_gameplay_probe pcxt_health_evidence pcxt_main_application_acceptance
        ramtest_notices target_acceptance'''),
}

# These assembly entrypoints and their subprocess helpers are consumed by the
# media suites. Build/policy coverage is always retained (including recipe hashes).
# Do not infer this table from matching filenames: imports are not the only inputs.
PARENT_INPUT_GROUPS = {
    'scripts/' + name + '.py': frozenset({'media'})
    for name in ('appliance', 'appliance_inside', 'appliance_media',
                 'appliance_media_inside', 'appliance_expand_dry_run', 'de25_appliance')
}

# Reviewed lane-planner, gate and diff-check inputs affect CI policy and its
# build/status consumers, not package/media implementation. Parent selection
# and shared mode policy deliberately remain unlisted and select every group.
PARENT_INPUT_GROUPS.update({
    path: frozenset({'policy'}) for path in (
        'scripts/affected.py', 'scripts/archive_validation.py', 'scripts/ci_gate.py', 'scripts/check_diff.py',
        'scripts/ci_tamago.sh', 'scripts/fesos_ci.py',
        'tests/test_affected.py', 'tests/test_archive_validation.py', 'tests/test_ci_gate.py',
        'tests/test_check_diff.py', 'tests/test_fesos_ci.py', 'tests/test_test_changed.py',
    )
})

# Host-side DE25 HIL capture, conformance, smoke, and audio tools.
# nightly_qualification.py hashes DE10_PC386_CHECK_INPUTS and acceptance/platform
# suites exercise them; media/appliance suites do not.
PARENT_INPUT_GROUPS.update({
    path: frozenset({'packages', 'acceptance'}) for path in (
        'scripts/de25_boot_screen.py',
        'scripts/de25_conformance.py',
        'scripts/de25_pc386_smoke.py',
        'scripts/de25_quake_benchmark.py',
        'scripts/pcxt_game_audio_capture.py',
    )
})

# This source-claim regression suite is a narrow policy input, not a selector test.
PARENT_INPUT_GROUPS['tests/test_v1_firmware_licensing_doc.py'] = frozenset({'policy'})

# Bare-metal, DE25 board and core-producer suites. They read no Tenfoot input
# (sources/FogCast) and run for every other change exactly as unassigned
# modules do, so a change that touches only sources/FogCast leaves them out.
PLATFORM_MODULES = names('''bundled_firmware core_ownership gcp_burst_pinned_cache hil_de25_core_restore
    de25_board de25_boot_screen de25_computer_cli de25_computer_model de25_conformance de25_hilq
    de25_pc386_smoke de25_physical_memory_evidence de25_seal_plan de25_zx81_hardware_evidence
    pc386_bundle_evidence pc386_native_capture pc386_native_capture_reader
    pc386_native_capture_receiver pc386_pitch_record pc386_si_reload_record
    pcxt_selected_source spectrum_game_acceptance nativefabric_phases
    fesos_build_agent fesos_build_network fesos_hdmi_build fesos_watchdog_build
    embedded_board_profile embedded_cpu_features embedded_entry embedded_firmware
    embedded_nano_handoff embedded_opt_in embedded_qmp
    entry_map entry_memory entry_payload entry_startup
    ''' + ' '.join('nano_' + name for name in '''
    autoboot_trace boot boot_entropy boot_flash_image bridge_service c64_scope cache_policy
    call_trace coherent_snapshot cold combined_program computer computer_package concurrent
    configuration configuration_budgets cpu_mapping decode_log derivation dualboot_image
    exit_cache fault_ras fault_status firmware_mmu firmware_ram firmware_selection flash_trial
    hps_boot hps_context hps_io identity initial_tape initial_tape_memory input_action_trace
    installer_boot_refresh installer_catalog installer_client installer_cycle
    installer_recovery installer_trace isolation_io jitter jitter_adapter jitter_capture
    jtag_clock jtag_probe jtag_programming jtag_scan launcher_ethernet launcher_image
    loader_progress mac mac_admission mac_bidirectional_replay mac_channel mac_dispatch
    mac_flp mac_handoff_profile mac_phy mac_positive mac_rx mac_spl mailbox menu_boot
    menu_service_trace menu_trace mixed_catalog mixed_cold mmu_boot mmu_logging
    mmu_mailbox_view mmu_runtime mmu_status mmu_transition native_admission
    native_program_dispatch native_trace owned_sip paired_captured_launch
    paired_retained_reader paired_source_rearm paired_tenfoot_trace percpu_placement
    pinned_files power_on_trace preferences_recovery program program_control recovery
    recovery_reset_elf recovery_reset_probe recovery_return recovery_return_package
    remap_trace reset_recovery reset_restoration rom_build rom_compile rom_context rom_owner
    runtime_startup sd sd_platform sdm_continuation sdm_input_observation sdm_input_profile
    sdm_queue_observation sdm_reader_profile sdm_reader_trace sdm_rearm_profile
    sdm_rearm_trace sdm_recovery_profile sdm_retire_observation sdm_timing secure_mailbox
    secure_mmio secure_reset selected_program shared_tenfoot_trace shared_usb_selection
    sof_hps source_retirement spectrum48 start_observation start_trace startup tape
    tape_service tenfoot_serial tenfoot_trace transport upload usb_board usb_composition
    usb_master usb_platform usb_probe usb_selection'''.split()))
# Platform suites that compile the TamaGo module (or the host Go compiler on
# its packages). That module links FogCast packages, so a FogCast change that
# reaches TamaGo keeps these.
FESOS_GO_MODULES = names('''nano_computer_package nano_input_action_trace nano_menu_service_trace
    nano_native_trace nano_rom_build nano_source_retirement''')


def platform_modules(paths):
    """PLATFORM_MODULES a change needs: all, unless every path is Tenfoot's.

    Top-level guides do not count; their readers are DOCUMENTATION_MODULES.
    Guides that platform suites read are not guides for this purpose: anything
    under docs/validation, and any docs path a PLATFORM_MODULES source names.
    """
    references = platform_doc_references() if paths and any(
        documentation(path) for path in paths) else frozenset()
    if not paths or any(not under(path, 'sources/FogCast') and
                        not (documentation(path) and not under(path, 'platform') and
                             not under(path, 'sources') and
                             not platform_reads_doc(path, references))
                        for path in paths):
        return PLATFORM_MODULES
    if any(not affected_documentation(path) and fesos_fogcast_input(path) for path in paths):
        return FESOS_GO_MODULES
    return frozenset()


@functools.lru_cache(maxsize=None)
def platform_doc_references(root=None):
    """docs/ paths named by PLATFORM_MODULES sources, plus docs/validation.

    Returns None when a suite source cannot be read, so callers fail closed.
    """
    root = Path(__file__).resolve().parents[1] if root is None else Path(root)
    references = {'docs/validation'}
    for module in PLATFORM_MODULES:
        try:
            text = (root / 'tests' / (module + '.py')).read_text(encoding='utf-8')
        except (OSError, UnicodeDecodeError):
            return None
        references.update(match.rstrip('/') for match in DOCS_PATH_LITERAL.findall(text))
    return frozenset(references)


def platform_reads_doc(path, references):
    """A documentation path that a platform suite reads (directly or as a directory)."""
    if references is None:
        return True
    # A changed directory that contains a referenced doc also counts.
    return any(under(path, ref) or under(ref, path) for ref in references)


# Test modules may supply fixtures to another group. Keep their consumers too.
# Other current cross-test imports stay within a group or in baseline policy.
TEST_CONSUMER_GROUPS = {
    'test_package_acceptance': frozenset({'packages'}),
}

# Modules that assert against repository guides, rather than temporary Markdown
# fixtures. Retain them for mixed code/docs edits without selecting all packages.
DOCUMENTATION_MODULES = names('''check_doc_links image_assembly consistency
    core_build bundle ci_workflow v1_firmware_licensing_doc''')


def documentation(path):
    # Same classification as the outer affected planner.
    return 'docs' in PurePosixPath(path).parts or path.endswith('.md')


def parent_groups(path):
    if path in PARENT_INPUT_GROUPS:
        return PARENT_INPUT_GROUPS[path]
    for group, modules in GROUPS.items():
        # Unreviewed policy tests keep full coverage of the selector itself.
        if group != 'policy':
            for module in modules:
                if path == 'tests/' + module + '.py':
                    return {group} | TEST_CONSUMER_GROUPS.get(module, set())
    return None


def under(path, prefix):
    return path == prefix or path.startswith(prefix + '/')


def verified_go_test_only(root, paths):
    """Prove existing Go test ownership before omitting parent consumers."""
    changed = host_affected.go_inputs(paths)
    if not changed or any(not path.endswith('_test.go') or
                          not under(path, 'sources/FogCast') for path in changed):
        return False
    root = Path(root).resolve()
    files = {root / path for path in changed}
    if any(not path.is_file() or path.resolve() != path for path in files):
        return False
    environment = dict(os.environ)
    for key in ('GOOS', 'GOARCH', 'GOARM'):
        environment.pop(key, None)
    try:
        records = host_affected.listing(root, environment)
        if host_affected.select(paths, records, root) is None:
            return False
        listed = set()
        for record in records:
            directory = Path(record['Dir']).resolve()
            # Directory embeds may cover files absent from the current listing.
            # Keep all existing consumers whenever any embed could include one.
            if (any(record.get(field) for field in host_affected.EMBED_FIELDS) and
                    any(path.is_relative_to(directory) for path in files)):
                return False
            listed.update(directory / name for key in ('TestGoFiles', 'XTestGoFiles')
                          for name in record.get(key, []))
        return files <= listed
    except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError):
        return False


def select_groups(paths, video=False, media=False, root=None):
    """Return groups, or None for complete coverage. Union mixed owners."""
    if paths is None or not paths:
        return None
    groups = {'policy', 'build'}
    for path in paths:
        parts = PurePosixPath(path).parts
        if '..' in parts or path.startswith('/'):
            return None
        # Documentation adds its readers at module selection, not every group.
        if documentation(path):
            continue
        parent = parent_groups(path)
        if parent is not None:
            groups.update(parent)
        elif under(path, 'sources/FogCast'):
            known = ('ui', 'resources', 'host', 'hostclient', 'kitlease', 'librarymedia',
                     'libraryuser', 'protocol', 'remoteinput', 'romsource', 'targetclient',
                     'appliance', 'corepackage', 'corecatalog', 'catalog', 'fogcast',
                     'internal', 'cmd')
            if not any(under(path, 'sources/FogCast/' + area) for area in known):
                return None
            # Build definitions/dependencies can affect any integration group.
            if (PurePosixPath(path).name in ('Makefile', 'go.mod', 'go.sum') or
                    under(path, 'sources/FogCast/scripts')):
                return None
            # Parent media tools consume the appliance module and image selector.
            if (under(path, 'sources/FogCast/appliance') or
                    under(path, 'sources/FogCast/cmd/target-image-lock') or
                    under(path, 'sources/FogCast/internal/targetimage')):
                groups.update(('media', 'packages', 'acceptance'))
            # Package admission and launch consumers are exercised by the
            # publication and acceptance suites as well as the Go tests.
            if any(under(path, 'sources/FogCast/' + area) for area in
                   ('corepackage', 'corecatalog', 'catalog', 'fogcast', 'internal', 'cmd',
                    'host', 'hostclient', 'kitlease', 'librarymedia', 'libraryuser', 'protocol',
                    'remoteinput', 'romsource', 'targetclient')):
                groups.update(('packages', 'acceptance'))
        elif under(path, 'sources/libmister-runtime'):
            groups.update(('packages', 'acceptance'))
        elif under(path, 'sources/misteross'):
            groups.update(('packages', 'acceptance'))
        else:
            # Includes shared contracts, root build/config inputs, parent
            # unreviewed scripts/tests, image/platform and newly introduced modules.
            return None
    if (root is not None and not video and not media and 'media' not in groups
            and verified_go_test_only(root, paths)):
        return {'policy', 'build'}
    if video:
        groups.add('packages')
    if media:
        groups.add('media')
    return groups


def selected_modules(groups, available, paths=None):
    if groups is None:
        return set(available)
    assigned = set().union(*GROUPS.values()) | PLATFORM_MODULES
    # A new/unclassified test is never silently omitted.
    readers = DOCUMENTATION_MODULES if any(documentation(path) for path in paths or ()) else set()
    return (set().union(*(GROUPS[group] for group in groups)) | readers |
            (set(available) - assigned) | (set(available) & platform_modules(paths)))
