import ast
import json
import subprocess
import sys
import os
import re
import stat
import tempfile
from pathlib import Path, PurePosixPath
import unittest
from unittest.mock import patch

from scripts.affected import (changed_paths, plan, fpga_cores, BENCH_INPUTS, LANES, CORES, MODULE_ROOTS,
                               FPGA_SOFTWARE_TESTS, PARENT_ROOTS, CI_BROAD_INPUTS,
                               fesos_fogcast_input, fesos_fogcast_packages)


from scripts.affected import native_compatibility_input, skew_plan
from scripts.test_policy import de25_combined_proof_paths


def graph(paths):
    """The full consumer graph of FPGA paths, as the nightly suite covers it."""
    return {'cores': sorted({core for path in paths for core in fpga_cores(path)[0]})}


SOURCE_VIEW_TOOL = 'sources/misteross/tools/source_view.py'
SOURCE_VIEW_MANIFEST = 'sources/misteross/scripts/source_closures.json'
SOURCE_VIEW_TOKEN = re.compile(r'(?<!\w)source_view(?!\w)')
SOURCE_VIEW_EXEMPTIONS = {SOURCE_VIEW_TOOL, 'scripts/affected.py', 'scripts/hil_plan_rules.py'}


def source_view_references(repo):
    """Best-effort literal check, not proof against dynamic or external consumers."""
    tool = repo / SOURCE_VIEW_TOOL
    if tool.is_symlink() or not tool.is_file():
        raise ValueError('diagnostic source-view tool must be a regular file')
    paths = subprocess.check_output(
        ['git', '-C', str(repo), 'ls-files', '--cached', '--others', '--exclude-standard', '-z']
    ).split(b'\0')
    references = []
    for raw in paths:
        if not raw:
            continue
        relative = os.fsdecode(raw)
        path = PurePosixPath(relative)
        if (relative in SOURCE_VIEW_EXEMPTIONS or
                any(part.lower() in {'test', 'tests', 'testdata', 'fixtures', 'doc', 'docs'}
                    for part in path.parts) or
                path.name.startswith('test_') or '_test.' in path.name):
            continue
        candidate = repo / relative
        try:
            info = candidate.lstat()
            if stat.S_ISLNK(info.st_mode):
                if SOURCE_VIEW_TOKEN.search(os.readlink(candidate)):
                    references.append(relative)
                continue
            if not stat.S_ISREG(info.st_mode) or info.st_size > 4 * 1024 * 1024:
                continue
            if path.suffix.lower() in {'.md', '.markdown', '.rst'} and not info.st_mode & 0o111:
                continue
            # O_NOFOLLOW avoids opening a replaced final symlink. O_NONBLOCK
            # prevents a replaced FIFO from stalling the always-run check.
            fd = os.open(candidate, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
            with os.fdopen(fd, 'rb') as handle:
                if not stat.S_ISREG(os.fstat(handle.fileno()).st_mode):
                    continue
                data = handle.read(4 * 1024 * 1024 + 1)
            if len(data) > 4 * 1024 * 1024 or b'\0' in data:
                continue
            try:
                content = data.decode('utf-8')
            except UnicodeDecodeError:
                continue
            if SOURCE_VIEW_TOKEN.search(content):
                references.append(relative)
        except FileNotFoundError:
            # Tracked deletions are an ordinary working-tree state.
            continue
    return sorted(references)


def source_view_covering_roots(manifest):
    tool = 'tools/source_view.py'
    return sorted((producer, root) for producer, roots in manifest.items() for root in roots
                  if tool == root or tool.startswith(root.rstrip('/') + '/'))


def _fixture_git(repo, *args):
    env = {key: value for key, value in os.environ.items() if not key.startswith('GIT_')}
    env.update(GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull, GIT_TERMINAL_PROMPT='0')
    subprocess.run(['git', '-C', str(repo), *args], check=True, capture_output=True, env=env)


def _fixture_source_view_tool(repo):
    tool = repo / SOURCE_VIEW_TOOL
    tool.parent.mkdir(parents=True, exist_ok=True)
    tool.write_text('# synthetic diagnostic\n')
    return tool


class AffectedTests(unittest.TestCase):
    def test_diagnostic_source_view_selects_software_without_core_simulations(self):
        tool = 'sources/misteross/tools/source_view.py'
        result = plan([tool, 'sources/misteross/tests/test_source_view.py'])
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['cores'], [])
        unknown = plan(['sources/misteross/tools/source_view_extra.py'])
        self.assertEqual(set(unknown['cores']), set(CORES))
        core = 'sources/misteross/cores/fes-coleco/rtl/coleco_machine.sv'
        self.assertEqual(plan([tool, core])['cores'], plan([core])['cores'])

    def test_diagnostic_source_view_has_no_literal_or_manifest_consumer(self):
        # Computed references, excluded artifacts and external symlink targets
        # are outside this best-effort check and require review.
        repo = Path(__file__).resolve().parents[1]
        self.assertEqual(source_view_references(repo), [])
        manifest = json.loads((repo / SOURCE_VIEW_MANIFEST).read_text())
        self.assertEqual(source_view_covering_roots(manifest), [])

    def test_source_view_literal_consumer_guard(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            _fixture_git(repo, 'init', '-q')
            tool = _fixture_source_view_tool(repo)
            producer = repo / 'cmd' / 'producer.py'
            producer.parent.mkdir()
            producer.write_text('retained_source_view = 1\n')
            _fixture_git(repo, 'add', str(tool.relative_to(repo)), 'cmd/producer.py')
            self.assertEqual(source_view_references(repo), [])
            producer.write_text('from tools import source_view\n')
            self.assertEqual(source_view_references(repo), ['cmd/producer.py'])
            producer.write_text('retained_source_view = 1\n')
            cli = repo / 'cmd' / 'launch.sh'
            cli.write_text('python tools/source_view.py\n')
            self.assertEqual(source_view_references(repo), ['cmd/launch.sh'])
            cli.unlink()
            producer.unlink()  # An unstaged deletion must not break the gate.
            self.assertEqual(source_view_references(repo), [])
            tool.unlink()
            tool.symlink_to(producer)
            with self.assertRaises(ValueError):
                source_view_references(repo)

    def test_source_view_guard_skips_unrelated_artifacts(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            _fixture_git(repo, 'init', '-q')
            _fixture_source_view_tool(repo)
            (repo / 'symlink').symlink_to('elsewhere')
            (repo / 'binary.py').write_bytes(b'import source_view\n\0binary')
            with (repo / 'large.py').open('wb') as handle:
                handle.truncate(4 * 1024 * 1024 + 1)
            os.mkfifo(repo / 'fifo')
            self.assertEqual(source_view_references(repo), [])
            (repo / 'direct-link').symlink_to('tools/source_view.py')
            self.assertEqual(source_view_references(repo), ['direct-link'])
            (repo / 'direct-link').unlink()
            note = repo / 'script.md'
            note.write_text('python tools/source_view.py\n')
            self.assertEqual(source_view_references(repo), [])
            note.chmod(0o755)
            self.assertEqual(source_view_references(repo), ['script.md'])

    def test_source_view_manifest_guard_detects_covering_roots(self):
        manifest = {'producer': ['scripts', 'tools/source_view_extra.py']}
        self.assertEqual(source_view_covering_roots(manifest), [])
        self.assertEqual(source_view_covering_roots({'producer': ['tools']}), [('producer', 'tools')])
        self.assertEqual(source_view_covering_roots({'producer': ['tools/source_view.py']}),
                         [('producer', 'tools/source_view.py')])

    def test_video_read_observer_selects_software_without_core_simulations(self):
        result = plan(['sources/misteross/tools/audit_video_part_reads.py'])
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['cores'], [])
        # Only this exact diagnostic is exempt; unknown tools stay broad.
        unknown = plan(['sources/misteross/tools/audit_video_part_reads_extra.py'])
        self.assertEqual(set(unknown['cores']), set(CORES))

    def test_identity_report_selects_software_without_core_simulations(self):
        result = plan(['sources/misteross/tools/identity.py'])
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['cores'], [])

    def test_identity_and_closure_recording_helpers_select_fpga_software(self):
        for name in ('input_identity.py', 'source_closure.py', 'source_closures.json', 'build_fes_menu_package.py'):
            with self.subTest(name=name):
                result = plan(['sources/misteross/scripts/' + name])
                self.assertTrue(result['lanes']['fpga'])
                self.assertEqual(result['cores'], [])

    def test_nightly_rebuild_rules_run_only_parent_checks(self):
        for path in ('config/core-interfaces.toml', 'config/core-ownership.toml'):
            result = plan([path])
            self.assertEqual([lane for lane, on in result['lanes'].items() if on], ['parent'], path)
            self.assertEqual(result['cores'], [], path)

    def test_kit_test_steps_and_games_run_only_parent_checks(self):
        for path in ('config/de25-conformance.json', 'config/de25-hil-games.toml'):
            result = plan([path])
            self.assertEqual([lane for lane, on in result['lanes'].items() if on], ['parent'], path)
            self.assertEqual(result['cores'], [], path)

    def test_hil_inventory_selects_only_parent(self):
        result = plan(['config/hil-go-consumers.json'])
        self.assertEqual({name for name, enabled in result['lanes'].items() if enabled}, {'parent'})
        self.assertEqual(result['cores'], [])

    def test_go_source_under_docs_selects_host_and_inventory(self):
        for name in ('execute.go', 'execute.s', 'execute.sx', 'execute.c', 'execute.hpp', 'execute.swigcxx', 'execute.syso'):
            with self.subTest(name=name):
                result = plan(['sources/FogCast/internal/session/docs/' + name])
                self.assertTrue(result['lanes']['parent'])
                self.assertTrue(result['lanes']['host'])

    def test_embedded_readme_runs_inventory_and_host_checks(self):
        embedded = 'sources/FogCast/ui/rooms/examples/hardware/assets/README.md'
        result = plan([embedded])
        self.assertTrue(result['lanes']['parent'])
        self.assertTrue(result['lanes']['host'])
        ordinary = plan(['sources/FogCast/README.md'])
        self.assertFalse(any(ordinary['lanes'].values()))

    def test_de25_pr_control_tracks_generated_rtl_and_native_controller(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_pr_control.yaml'
        result = plan([definition])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'contracts', 'fpga', 'runtime'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        self.assertEqual(set(plan([definition, definition.replace('pr_control.yaml', 'pr_control_other.yaml')])['cores']), set(CORES))

    def test_de25_ramtest_definition_has_only_standalone_generated_consumers(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_ramtest.yaml'
        source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
        registry = next(node.value for node in ast.parse(source.read_text()).body
                        if isinstance(node, ast.Assign) and
                        any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
        consumers = {(module, path) for _, item, module, path in ast.literal_eval(registry)
                     if 'sources/mister-packages/' + item == definition}
        self.assertEqual(consumers, {
            ('misteross', 'boards/de25nano/ramtest/generated/fes_de25_ramtest.vh'),
            ('misteross', 'boards/de25nano/ramtest/generated/fes_de25_ramtest.hpp'),
        })
        result = plan([definition, 'sources/misteross/boards/de25nano/ramtest/endpoint.v'])
        self.assertEqual({name for name, enabled in result['lanes'].items() if enabled},
                         {'parent', 'contracts', 'fpga'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        for other in (definition.replace('ramtest.yaml', 'ramtest_other.yaml'),
                      'sources/mister-packages/packages/abi/fes_application.yaml'):
            with self.subTest(other=other):
                self.assertEqual(set(plan([definition, other])['cores']), set(CORES))
        mixed = plan([definition, 'sources/misteross/cores/fes-ramtest/rtl/ramtest.v'])
        self.assertIn('ramtest', mixed['cores'])

    def test_de25_computer_contract_has_only_diagnostic_consumers(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_computer.yaml'
        result = plan([definition])
        self.assertEqual({name for name, selected in result['lanes'].items() if selected},
                         {'parent', 'contracts', 'fpga'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        self.assertEqual(set(plan([definition, definition.replace('computer.yaml', 'computer_other.yaml')])['cores']), set(CORES))
        result = plan([definition, 'sources/misteross/cores/fes-common/rtl/fes_computer_mailbox.v'])
        self.assertTrue(result['cores'])

    def test_de25_linux_selects_parent_without_existing_core_consumers(self):
        paths = ['image/de25-nano/' + name for name in
                 ('build.py', 'boot.py', 'vendor.lock.toml', 'rootfs/config',
                  'rootfs/overlay/etc/inittab')]
        result = plan(paths)
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        mixed = plan([*paths, 'sources/misteross/cores/fes-atari-st/rtl/st_machine.sv'])
        self.assertEqual({lane for lane, enabled in mixed['lanes'].items() if enabled},
                         {'parent', 'fpga'})
        self.assertEqual(mixed['cores'], ['atari-st'])

    def test_fpga_software_test_patterns_match_current_files(self):
        root = Path(__file__).resolve().parents[1] / 'sources/misteross/tests'
        for pattern in FPGA_SOFTWARE_TESTS:
            with self.subTest(pattern=pattern):
                self.assertTrue(list(root.glob(pattern)), pattern)

    def test_package_contract_software_keeps_every_software_lane_without_rtl(self):
        root = 'sources/mister-packages/'
        for relative in ('Makefile', 'schema/core-bundle-v5.json',
                         'scripts/core_bundle_v5_fixtures.py',
                         'tests/test_core_bundle_v5_fixtures.py',
                         'testdata/core-bundle-v5',
                         'testdata/core-bundle-v5/manifests/valid-basic.toml',
                         'testdata/core-bundle-v5/payloads/persona.rbf',
                         'schema/core-bundle-v2.json',
                         'scripts/core_bundle_fixtures.py'):
            with self.subTest(path=relative):
                result = plan([root + relative])
                self.assertTrue(all(result['lanes'].values()))
                self.assertEqual(result['cores'], [])
        for relative in ('schema/core-bundle-v5.json-other',
                         'schema/core-bundle-v50.json',
                         'testdata/core-bundle-v5-other/fixture.rbf',
                         'packages/abi/fes_computer.yaml',
                         'packages/fabric/new.yaml'):
            with self.subTest(unknown=relative):
                self.assertEqual(set(plan([root + relative])['cores']), set(CORES))
        mixed = plan([root + 'schema/core-bundle-v5.json',
                      'sources/misteross/cores/fes-zx81/new.v'])
        self.assertEqual(mixed['cores'], ['zx81'])
        broad = plan([root + 'schema/core-bundle-v5.json',
                      root + 'packages/abi/fes_computer.yaml'])
        self.assertEqual(set(broad['cores']), set(CORES))

    def test_contracts_and_unknown_changes_close_over_every_lane(self):
        for path in ('sources/mister-packages', 'sources/mister-packages/packages/abi/new.yaml',
                     'unknown/new.bin'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertTrue(all(result['lanes'].values()))
                self.assertEqual(set(result['cores']), set(CORES))

    def test_ramtest_simulator_selects_only_ramtest_and_unknown_scripts_stay_broad(self):
        runner = 'sources/misteross/scripts/sim_fes_ramtest.py'
        result = plan([runner])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'fpga'})
        self.assertEqual(result['cores'], ['ramtest'])
        for paths in (['sources/misteross/scripts/sim_fes_ramtest_extra.py'],
                      [runner, 'sources/misteross/scripts/unknown_sim.py']):
            with self.subTest(paths=paths):
                self.assertEqual(set(plan(paths)['cores']), set(CORES))

    def test_shared_hps_ddr_guard_regression_selects_ramtest_simulation(self):
        for relative in ('cores/fes-common/sim/hps_ddr_guard_tb.sv',
                         'tests/test_fes_hps_ddr_guard.py',
                         'tests/test_sim_fes_ramtest_hook.py'):
            with self.subTest(relative=relative):
                result = plan(['sources/misteross/' + relative])
                self.assertEqual(result['cores'], ['ramtest'])
        # Unknown shared RTL keeps the existing broad selection.
        result = plan(['sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v'])
        self.assertEqual(set(result['cores']), set(CORES))
        self.assertIn('ramtest', result['cores'])

    def test_persona_of_a_family_outside_fes_selects_only_the_shell_consumers(self):
        # A family repository's persona, or one fes just deleted, names no core here.
        persona = 'sources/misteross/boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py'
        self.assertEqual(plan([persona])['cores'], ['pc386', 'zx81'])

    def test_de25_board_metadata_and_diagnostic_have_no_existing_core_consumer(self):
        definition = 'sources/mister-packages/packages/board/de25_nano.yaml'
        board = 'sources/misteross/boards/de25nano/'
        cases = [([definition], {'parent', 'contracts'})]
        for member in ('blinky.sv', 'pins.qsf', 'clocks.sdc', 'Makefile',
                       'test_de25nano.py', 'sim/blinky_tb.cpp'):
            cases.append(([board + member], {'parent', 'fpga'}))
        cases.append(([definition, board + 'blinky.sv'], {'parent', 'contracts', 'fpga'}))
        for paths, lanes in cases:
            with self.subTest(paths=paths):
                result = plan(paths)
                self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled}, lanes)
                self.assertEqual(result['cores'], [])
                self.assertFalse(any(result['test_modes'].values()))

    def test_de25_machine_paths_select_their_machines(self):
        board = 'sources/misteross/boards/de25nano/'
        for path, cores in (('machine/transport.py', ['atari-st', 'cdi', 'de25-clktest', 'de25-ramtest', 'pc386', 'pcp5', 'pcxt']),
                            ('machine/sdram.py', ['atari-st', 'pcxt']),
                            ('atari-st/derive.py', ['atari-st']), ('atari-st/sim.py', ['atari-st']),
                            ('atari-st/build.py', ['atari-st']),
                            ('c64/derive.py', ['c64']), ('c64/c64-clocks.sdc', ['c64']),
                            ('producers/build_c64_package.py', ['c64']),
                            ('pcxt/derive.py', ['pcxt']), ('pcxt/pcxt-clocks.sdc', ['pcxt']),
                            ('producers/build_pcxt_package.py', ['pcxt']),
                            ('pc386/derive.py', ['cdi', 'pc386', 'pcp5']), ('pc386/pc386-clocks.sdc', ['pc386']),
                            ('producers/build_pc386_package.py', ['pc386']),
                            ('producers/build_cdi_package.py', ['cdi']),
                            ('producers/build_machine_package.py', ['atari-st', 'c64', 'de25-ramtest', 'pc386', 'pcp5', 'pcxt']),
                            ('machine/board.py', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt']),
                            ('machine/machine_pll.ip', ['atari-st', 'c64', 'pc386', 'pcp5', 'pcxt', 'sh4']),
                            ('ramtest/build.py', ['de25-ramtest', 'sh4']), ('ramtest/emif-b.tcl', ['de25-ramtest', 'sh4']),
                            ('atari-st/fes_atari_st_core.v', ['atari-st']),
                            ('shared-rtl/fes_c64_core.v', ['c64']),
                            ('shared-rtl/fes_c64_firmware_rom.v', ['c64']),
                            ('shared-rtl/fes_pcxt_core.v', ['pcxt']),
                            ('shared-rtl/fes_media_sdram.v', ['atari-st']),
                            ('shared-rtl/generated/fes_firmware_upload.vh', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt']),
                            ('shared-rtl/fes_firmware_upload.v', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt']),
                            ('shared-rtl/fes_gp_crossing.v', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt']),
                            ('shared-rtl/fes_de25_machine_audio.v', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt']),
                            ('shared-rtl/fes_menu_reader.v', ['atari-st', 'c64', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('shared-rtl/fes_menu_video.v', ['atari-st', 'c64', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('shared-rtl/fes_menu_control.v', ['atari-st', 'c64', 'cdi', 'menu', 'pc386', 'pcp5', 'pcxt', 'zx81']),
                            ('shared-rtl/fes_computer_mailbox.v', ['atari-st', 'c64', 'cdi', 'pc386', 'pcp5', 'pcxt', 'zx81']),
                            ('shared-rtl/fes_display_plane.v', ['atari-st', 'c64', 'pc386', 'pcp5', 'pcxt', 'zx81']),
                            ('shared-rtl/fes_zx81_core.v', ['zx81']),
                            ('scanout/build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('scanout/fes_de25_min_scanout.v', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('zx81/build.py', ['atari-st', 'c64', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'zx81']),
                            ('producers/__init__.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('zx81-hps/build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('zx81-hps/fes_de25_computer.v', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('display/build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('combined/build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('hps/build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('build.py', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81']),
                            ('quartus.lock', ['atari-st', 'c64', 'cdi', 'de25-ramtest', 'menu', 'pc386', 'pcp5', 'pcxt', 'sh4', 'zx81'])):
            with self.subTest(path=path):
                self.assertEqual(sorted(graph([board + path])['cores']), cores)

    def test_de25_exception_does_not_narrow_other_boards_or_shared_changes(self):
        de25 = ['sources/mister-packages/packages/board/de25_nano.yaml',
                'sources/misteross/boards/de25nano/blinky.sv']
        for path in ('sources/mister-packages/packages/board/de10_nano.yaml',
                     'sources/mister-packages/packages/board/de25_nano_other.yaml',
                     'sources/mister-packages/packages/platform/de25_nano.yaml',
                     'sources/mister-packages/packages/abi/fes_application.yaml'):
            with self.subTest(path=path):
                result = plan([*de25, path])
                self.assertTrue(all(result['lanes'].values()))
                self.assertEqual(set(result['cores']), set(CORES))
                self.assertTrue(all(result['test_modes'].values()))
        for path in ('boards/de10nano/pins.qsf', 'boards/newboard/top.sv',
                     'boards/de25nano-other/top.sv', 'boards/de25nano/../de10nano/pins.qsf',
                     'cores/fes-common/rtl/new_unit.sv'):
            with self.subTest(path=path):
                result = plan([*de25, 'sources/misteross/' + path])
                self.assertEqual(set(result['cores']), set(CORES))
        result = plan([*de25, 'sources/mister-packages/internal/pack/load.go'])
        self.assertTrue(all(result['lanes'].values()))
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))

    def test_dreamcast_sources_select_the_combined_simulation(self):
        for path in ('cores/fes-common/rtl/sh4/fes_sh4.sv',
                     'cores/fes-common/rtl/holly/fes_holly_ta.sv',
                     'boards/de25nano/dreamcast/build.py'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(result['cores'], ['sh4'])
                self.assertEqual({lane for lane, selected in result['lanes'].items() if selected},
                                 {'parent', 'fpga'})

        result = plan(['sources/libmister-runtime/src/native/dreamcast/gdrom_host.h'])
        self.assertTrue(result['lanes']['runtime'])
        self.assertEqual(result['cores'], ['sh4'])

    def test_shared_sdram_controller_selects_its_bench_and_consumers(self):
        # The DE10 and managed DE25 testers use their respective PHYs.
        # Dreamcast uses the DE25 PHY directly and tests it with the shared
        # chip model. Only the DE10 sources belong to the DE10 producer.
        import json
        closures = json.loads((Path(__file__).resolve().parents[1] /
                               'sources/misteross/scripts/source_closures.json').read_text())
        self.assertEqual(graph(['sources/misteross/cores/fes-common/rtl/sdram/fes_sdram.v'])['cores'],
                         ['cdi', 'de25-ramtest', 'ramtest', 'sdram', 'sh4'])
        for name, cores in (
                ('rtl/sdram/fes_sdram_de25.v', ['cdi', 'de25-ramtest', 'sdram', 'sh4']),
                ('rtl/sdram/fes_sdram_de25_avalon.v', ['de25-ramtest', 'sdram']),
                ('rtl/sdram/fes_sdram_de25_sweep.v', ['de25-ramtest', 'sdram']),
                ('sim/sdram/fes_sdram_chip.v', ['cdi', 'ramtest', 'sdram', 'sh4']),
                ('sim/sdram/fes_sdram_bench.v', ['cdi', 'ramtest', 'sdram', 'sh4'])):
            with self.subTest(name=name):
                self.assertEqual(graph(['sources/misteross/cores/fes-common/' + name])['cores'], cores)
        for path in ('cores/fes-common/rtl/sdram/fes_sdram_de10.v',
                     'cores/fes-common/rtl/sdram/parts.toml',
                     'cores/fes-common/sim/sdram/fes_sdram_tb.cpp'):
            with self.subTest(path=path):
                self.assertEqual(graph(['sources/misteross/' + path])['cores'], ['ramtest', 'sdram'])
        self.assertEqual(graph(['sources/misteross/scripts/sim_fes_sdram.py'])['cores'], ['sdram'])
        self.assertEqual(graph(['sources/misteross/boards/de25nano/ramtest_managed/model_clocks.py'])['cores'],
                         ['de25-ramtest', 'sdram'])
        compiled = {'cores/fes-common/rtl/sdram/fes_sdram.v', 'cores/fes-common/rtl/sdram/fes_sdram_de10.v'}
        for producer, roots in closures.items():
            covered = {path for path in compiled | {'cores/fes-common/rtl/sdram/parts.toml',
                                                     'cores/fes-common/rtl/sdram/README.md'}
                       if any(path == root or path.startswith(root + '/') for root in roots)}
            with self.subTest(producer=producer):
                self.assertEqual(covered, compiled if producer == 'build_fes_ramtest' else set())
        # The CPU HDMI wrapper generator specializes the existing Dreamcast
        # PHY instance with the measured part's timing parameters.
        wrapper = 'boards/de25nano/dreamcast/cpu_capture.py'
        self.assertEqual(graph(['sources/misteross/' + wrapper])['cores'], ['sh4'])
        # No other tracked build file instantiates the controller or names its
        # sources: a new consumer must add itself to the CI and HIL plans.
        misteross = Path(__file__).resolve().parents[1] / 'sources/misteross'
        consumers = {wrapper, 'cores/fes-ramtest/rtl/top.v', 'scripts/build_fes_ramtest.py',
                     'scripts/build_fes_ramtest_quartus.py', 'scripts/source_closures.json',
                     'scripts/sim_fes_ramtest.py', 'scripts/sim_fes_sdram.py',
                     'boards/de25nano/ramtest/managed/fes_de25_ramtest_standard.v',
                     'boards/de25nano/ramtest/managed/sweep_bench.v',
                     'boards/de25nano/ramtest/sim.py', 'boards/de25nano/ramtest_managed/build.py',
                     'boards/de25nano/ramtest_managed/test_build.py',
                     'boards/de25nano/dreamcast/managed.py', 'boards/de25nano/dreamcast/signoff.py',
                     'boards/de25nano/dreamcast/fes_dreamcast_wave_sdram.sv',
                     'boards/de25nano/dreamcast/fes_dreamcast_wave_sdram_tb.sv',
                     'boards/de25nano/shared-rtl/fes_cdi_core.sv', 'scripts/sim_fes_cdi.py'}
        for path in subprocess.check_output(['git', 'ls-files', '-z', '--', '.'], cwd=misteross).split(b'\0'):
            relative = path.decode()
            if (not relative or relative in consumers or relative.startswith(('cores/fes-common/rtl/sdram/',
                                                                             'cores/fes-common/sim/sdram/',
                                                                             'cores/fes-ramtest/sim/', 'tests/'))
                    or Path(relative).suffix not in ('.py', '.tcl', '.qsf', '.sdc', '.toml', '.v', '.sv', '.vh',
                                                     '.lock', '.json', '.f', '.qip')):
                continue
            text = (misteross / relative).read_text(errors='replace')
            with self.subTest(consumer=relative):
                self.assertNotIn('fes-common/rtl/sdram', text)
                self.assertNotRegex(text, r'\bfes_sdram(_de10|_de25|_de25_avalon)?\s*(#|\()')

    def test_de25_x87_sources_and_regressions_select_only_their_simulation(self):
        for path in ('boards/de25nano/x87/build.py',
                     'boards/de25nano/x87/timing.tcl',
                     'boards/de25nano/x87/sim/x87_pipe_tb.cpp',
                     'boards/de25nano/x87/run.py',
                     'tests/test_de25_x87.py', 'tests/test_de25_x87_build.py'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(result['cores'], ['de25-x87'])
                self.assertEqual({lane for lane, selected in result['lanes'].items() if selected},
                                 {'parent', 'fpga'})
        mixed = plan(['sources/misteross/boards/de25nano/x87/sim/x87_pipe_tb.cpp',
                      'sources/misteross/cores/fes-zx81/new_unit.sv'])
        self.assertEqual(set(mixed['cores']), {'de25-x87', 'zx81'})
        for path in ('boards/de25nano/x87-other/rtl/unit.sv',
                     'tests/test_other_x87.py', 'tests/test_de25_x87.py.backup'):
            with self.subTest(unrelated=path):
                self.assertEqual(plan(['sources/misteross/' + path])['cores'], [])

    def test_de25_ddr_definition_consumers_are_standalone_only(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_ddr_probe.yaml'
        source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
        registry = next(node.value for node in ast.parse(source.read_text()).body
                        if isinstance(node, ast.Assign) and
                        any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
        consumers = [(module, path) for _, source, module, path in ast.literal_eval(registry)
                     if 'sources/mister-packages/' + source == definition]
        self.assertEqual(set(consumers), {
            ('misteross', 'boards/de25nano/hps/generated/fes_de25_ddr_probe.vh'),
            ('misteross', 'boards/de25nano/hps/generated/fes_de25_ddr_probe.hpp'),
            ('FES', 'image/kernel/de25-dma/generated/fes_de25_ddr_probe.h'),
            ('FES', 'platform/embedded/firmware/generated/fes_de25_ddr_probe.h'),
        })
        result = plan([definition])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'contracts', 'fpga'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        for other in (definition.replace('ddr_probe', 'ddr_probe_other'),
                      'sources/mister-packages/packages/abi/fes_application.yaml'):
            with self.subTest(other=other):
                self.assertEqual(set(plan([definition, other])['cores']), set(CORES))

    def test_de25_scanout_contract_tracks_its_diagnostic_consumers(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_scanout.yaml'
        source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
        registry = next(node.value for node in ast.parse(source.read_text()).body
                        if isinstance(node, ast.Assign) and
                        any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
        consumers = {(module, path) for _, item, module, path in ast.literal_eval(registry)
                     if 'sources/mister-packages/' + item == definition}
        self.assertEqual(consumers, {
            ('misteross', 'boards/de25nano/scanout/generated/fes_de25_scanout.vh'),
            ('misteross', 'boards/de25nano/scanout/generated/fes_de25_scanout.h'),
            ('FES', 'image/kernel/de25-dma/generated/fes_de25_scanout.h'),
            ('FES', 'platform/embedded/fesos/computer/generated/fes_de25_scanout.go'),
            ('libmister-runtime', 'src/native/generated/fes_de25_scanout.hpp'),
        })
        result = plan([definition])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'contracts', 'fpga'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        mixed = plan([definition, 'sources/misteross/cores/fes-menu/rtl/fes_menu_video.v'])
        self.assertEqual(mixed['cores'], ['menu'])

    def test_parent_owned_roots_select_only_the_parent_lane(self):
        self.assertEqual(PARENT_ROOTS,
                         ('scripts', 'tests', 'image', 'platform', 'profiles', 'containers'))
        for path in ('scripts/media.py', 'scripts/recipes.py', 'scripts/nested/new.py',
                     'tests/test_media.py', 'image/Makefile', 'image/buildroot/path',
                     'platform/internal/applianceboot/boot.go',
                     'profiles/native-integration-dev.toml', 'containers/build/Dockerfile',
                     'scripts', 'tests', 'image', 'platform', 'profiles', 'containers'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                                 {'parent'})
                self.assertEqual(result['cores'], [])

    def test_parent_root_boundaries_do_not_swallow_sibling_names(self):
        for path in ('scripts-other/new.py', 'test-other/new.py', 'images/x',
                     'config/source-imports.toml', 'boot-media.lock.toml'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertTrue(all(result['lanes'].values()))
                self.assertEqual(set(result['cores']), set(CORES))

    def test_catalog_metadata_selects_parent_and_unions_other_changes(self):
        catalog = 'config/core-library.toml'
        result = plan([catalog])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent'})
        self.assertEqual(result['cores'], [])
        mixed = plan([catalog, 'sources/misteross/cores/fes-atari-st/rtl/st_machine.sv'])
        self.assertEqual({lane for lane, enabled in mixed['lanes'].items() if enabled},
                         {'parent', 'fpga'})
        self.assertEqual(mixed['cores'], ['atari-st'])
        unknown = plan(['config/core-library-other.toml'])
        self.assertTrue(all(unknown['lanes'].values()))
        self.assertEqual(set(unknown['cores']), set(CORES))

    def test_simulation_infrastructure_exercises_simulations_without_host(self):
        for path in CI_BROAD_INPUTS:
            with self.subTest(path=path):
                self.assertEqual(plan([path])['test_modes'],
                                 {'video': False, 'media': False, 'full_race': False})
        for path in CI_BROAD_INPUTS:
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({k for k, v in result['lanes'].items() if v},
                                 {'parent', 'fpga'})
                self.assertEqual(set(result['cores']), set(CORES))

    def test_ci_and_generator_regressions_do_not_run_unchanged_rtl(self):
        for path in ('scripts/affected.py', 'scripts/ci_gate.py',
                     'scripts/generate.py', 'scripts/consistency.py',
                     'tests/test_affected.py', 'tests/test_test_changed.py',
                     'tests/test_ci_gate.py', 'tests/test_generate.py',
                     'tests/test_consistency.py', 'tests/test_test_policy.py'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, {'parent'})
                self.assertEqual(result['cores'], [])
        for path in ('Makefile', '.github/workflows/check.yml', 'scripts/test_changed.py',
                     'scripts/test_policy.py',
                     'sources/mister-packages/internal/emitcpp/emitcpp.go'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertTrue(all(result['lanes'].values()))
                self.assertEqual(result['cores'], [])
        # Real generated outputs still select their hardware consumers, even
        # when mixed with a generator or planner edit.
        result = plan(['scripts/generate.py',
                       'sources/misteross/cores/fes-common/generated/fes_pcxt_isa.vh'])
        self.assertEqual(result['cores'], ['pcxt'])

    def test_recipe_and_compiler_provisioning_changes_do_not_simulate_rtl(self):
        for path in ('config/core-recipes.toml', 'sources/misteross/scripts/bootstrap.sh'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, {'parent', 'fpga'})
                self.assertEqual(result['cores'], [])

    def test_parent_owned_changes_union_with_component_lanes(self):
        result = plan(['image/Makefile', 'sources/FogCast/catalog/query.go'])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'host', 'fesos'})
        self.assertEqual(result['cores'], [])
        result = plan(['scripts/media.py',
                       'sources/misteross/cores/fes-atari-st/rtl/st_machine.sv'])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled},
                         {'parent', 'fpga'})
        self.assertEqual(result['cores'], ['atari-st'])

    def test_runtime_test_sources_do_not_select_host_consumers(self):
        root = MODULE_ROOTS['runtime']
        for path in ('tests/unit/native_hardware_test.cpp',
                     'tests/integration/daemon_server_test.cpp',
                     'tests/support/fake_input.cpp', 'tests/support/fake_input.hpp',
                     'tests/support/new_helper.h'):
            with self.subTest(path=path):
                result = plan([root + '/' + path, 'docs/development.md'])
                self.assertEqual({k for k, v in result['lanes'].items() if v},
                                 {'parent', 'runtime'})
                self.assertEqual(result['cores'], [])
                self.assertFalse(any(result['test_modes'].values()))

    def test_runtime_test_exception_preserves_other_consumer_inputs(self):
        test = MODULE_ROOTS['runtime'] + '/tests/unit/input_test.cpp'
        for path in ('src/native/input.cpp', 'src/daemon/protocol.hpp',
                     'include/libmister-runtime/runtime.h', 'Makefile',
                     'tests/incremental_build_test.sh', 'tests/fixtures/input.bin',
                     'tests/unit-other/helper.cpp', 'tests/unreviewed/helper.cpp',
                     'tests/unit/../../src/native/input.cpp', 'tests/unit/new.py'):
            with self.subTest(path=path):
                self.assertTrue(plan([test, MODULE_ROOTS['runtime'] + '/' + path])['lanes']['host'])
        for other in ('sources/FogCast/internal/misterruntime/client.go',
                      '.github/workflows/check.yml', 'unknown/new.bin', '<new-branch>'):
            with self.subTest(other=other):
                self.assertTrue(plan([test, other])['lanes']['host'])

    def test_module_roots_and_gitlinks(self):
        for module in ('host', 'runtime'):
            for path in (MODULE_ROOTS[module], MODULE_ROOTS[module] + '/src/main.cpp'):
                result = plan([path])
                self.assertEqual({k for k,v in result['lanes'].items() if v},
                                 {'parent', module} | ({'host'} if module == 'runtime' else {'fesos'}))

    def test_core_families_include_cross_core_consumers(self):
        cases = {
            'cores/fes-common/rtl/coleco_native_video.v': {'coleco'},
            'cores/fes-common/rtl/fes_native_cdc.v': {'coleco'},
            'cores/fes-common/rtl/fes_native_video.v': {'coleco'},
            'cores/fes-common/rtl/fes_native_video_cart.v': {'coleco'},
            'cores/fes-common/sim/native_socket_top.v': {'coleco'},
            'cores/fes-common/sim/native_socket_tb.cpp': {'coleco'},
            'cores/fes-common/sim/native_video_top.v': {'coleco'},
            'cores/fes-common/sim/native_video_tb.cpp': {'coleco'},
            'cores/fes-common/generated/fes_native_video.vh': {'coleco'},
            'scripts/sim_fes_native_video.py': {'coleco'},
            'scripts/sim_fes_coleco_native.py': {'coleco'},
            'scripts/sim_fes_coleco_session.py': {'coleco'},
            'scripts/sim_fes_native_socket.py': {'coleco'},
            'cores/fes-common/rtl/coleco_vdp.sv': {'coleco', 'sg1000', 'sms'},
            'cores/fes-coleco/rtl/coleco_machine.sv': {'coleco', 'sg1000', 'sms'},
            'cores/fes-coleco/generated/fes_simple_computer.vh': {'coleco', 'sg1000', 'sms'},
            'cores/fes-common/rtl/fes_application_gp.v': {'application', 'coleco', 'sg1000', 'menu', 'ramtest', 'riscv'},
            'cores/fes-common/rtl/fes_video_720p.v': {'pong', 'ramtest', 'riscv'},
            'cores/fes-common/rtl/fes_audio_i2s.v': {'application', 'menu', 'zx81', 'coleco', 'sg1000', 'sms', 'apple2', 'c64', 'atari-st',
                                                 'pc286', 'pc386', 'pcxt'},
            'cores/fes-common/rtl/fes_audio_pll.v': {'menu', 'pcxt', 'pc286'},
            'cores/fes-common/rtl/fes_audio_output.v': {'application', 'menu', 'zx81', 'coleco', 'sg1000', 'sms', 'apple2', 'c64', 'atari-st',
                                                    'pc286', 'pc386', 'pcxt'},
            'cores/fes-common/rtl/fes_sn76489.sv': {'coleco', 'sg1000'},
            'cores/fes-common/rtl/fes_z80_ce.sv': {'coleco', 'sg1000', 'sms'},
            'cores/fes-pong/sim/board_models.v': {'pong', 'riscv'},
            'cores/pong/rtl/pong_game.sv': {'pong'},
            'cores/fes-sms/rtl/sms_vdp.sv': {'sms'},
            'cores/fes-zx81/rtl/zx81_machine.sv': {'zx81'},
            'cores/fes-sg1000/diagnostic/generate.py': {'sg1000'},
            'cores/fes-sms/rtl/new_unit.sv': {'sms'},
            'scripts/sim_fes_application.py': {'application'},
            'cores/fes-common/sim/gp_tb.cpp': {'application'},
            'cores/fes-common/sim/audio_tb.cpp': {'application'},
            'cores/fes-common/generated/exchanges.json': {'application'},
            'cores/fes-common/generated/controller-exchanges.json': {'application'},
            'cores/fes-common/generated/fes_application.vh': set(CORES),
            'cores/fes-menu/rtl/fes_menu_reader.v': {'menu', 'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-menu/rtl/fes_menu_control.v': {'menu', 'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-menu/rtl/fes_menu_video.v': {'menu', 'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-menu/rtl/fes_menu_ddr.v': {'menu'},
            'cores/fes-menu/sim/ddr_model.v': {'menu', 'zx81', 'c64', 'coleco'},
            'scripts/sim_fes_menu.py': {'menu'},
            'scripts/sim_fes_zx81_session.py': {'zx81'},
            'scripts/sim_fes_display_plane.py': {'zx81'},
            'scripts/build_c64_openrom.py': {'c64'},
            'scripts/sim_c64_openrom.py': {'c64'},
            'scripts/c64_tape.py': {'c64'},
            'firmware/c64/keyboard.asm': {'c64'},
            'firmware/c64/characters.py': {'c64'},
            'scripts/build_zx81_openrom.py': {'zx81'},
            'scripts/z80asm.py': {'zx81'},
            'cores/fes-zx81/openrom/core.asm': {'zx81'},
            'cores/fes-common/rtl/fes_display_plane.v': {'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/rtl/fes_display_cdc.v': {'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5', 'cdi'},
            'cores/fes-common/sim/display_plane_tb.cpp': {'zx81'},
            'cores/fes-common/generated/fes_display_plane.vh': {'menu', 'zx81', 'c64', 'coleco', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-apple2/rtl/apple2_machine.sv': {'apple2'},
            'cores/fes-c64/rtl/c64_machine.sv': {'c64'},
            'cores/fes-common/rtl/cpu6502/cpu6502.v': {'apple2', 'c64'},
            'cores/fes-common/sim/cpu6502_arithmetic_tb.cpp': {'c64'},
            'cores/fes-common/sim/cpu6502_vectors.py': {'c64'},
            'cores/fes-common/sim/cpu6502_vectors_tb.cpp': {'c64'},
            'cores/fes-common/sim/cpu6502_functional_tb.cpp': {'c64'},
            'cores/fes-common/rtl/fes_computer_mailbox.v': {'apple2', 'c64', 'atari-st', 'zx81', 'pc286', 'pc386', 'pcp5', 'pcxt'},
            'scripts/apple2_slots.py': {'apple2'},
            'scripts/build_apple2_slot_card.py': {'apple2'},
            'scripts/c64_slots.py': {'c64'},
            'scripts/build_c64_slot_card.py': {'c64'},
            'cores/fes-common/rtl/z80/fes_z80_alu.sv': {'z80', 'coleco', 'sg1000', 'sms', 'zx81'},
            'cores/fes-common/rtl/z80/fes_z80_engine.sv': {'z80', 'coleco', 'sg1000', 'sms', 'zx81'},
            'cores/fes-common/rtl/z80/new_unit.sv': {'z80', 'coleco', 'sg1000', 'sms', 'zx81'},
            'cores/fes-common/sim/z80/cpu_tb.cpp': {'z80'},
            'cores/fes-common/sim/z80/new_fixture.bin': {'z80'},
            'scripts/sim_fes_z80.py': {'z80'},
            'scripts/benchmark_fes_z80.py': {'z80'},
            'scripts/test_fes_z80_vectors.py': {'z80'},
            'cores/fes-atari-st/rtl/st_machine.sv': {'atari-st'},
            'cores/fes-atari-st/sim/machine_tb.cpp': {'atari-st'},
            'cores/fes-c64/rtl/c64_system_pll.v': {'c64'},
            'cores/fes-common/rtl/ay/zonx_ay.v': {'zx81', 'atari-st'},
            'cores/fes-ramtest/rtl/sdram_addon_port.v': {'ramtest', 'atari-st', 'pcxt'},
            'cores/fes-pong/rtl/pixel_pll.v': {'pong', 'ramtest', 'riscv'},
            'cores/fes-common/rtl/riscv/fes_rv32_cpu.sv': {'riscv'},
            'cores/fes-pcxt/rtl/pcxt_isa_bridge.sv': {'pcxt'},
            'cores/fes-common/rtl/fes_machine_model.sv': {'zx81', 'c64', 'pc386'},
            'cores/fes-common/sim/machine_model_tb.sv': {'zx81'},
            'cores/fes-pcxt/rtl/pcxt_machine_settings.sv': {'pcxt', 'pc386'},
            'cores/fes-common/generated/fes_pcxt_isa.vh': {'pcxt'},
            'scripts/sim_fes_pcxt.py': {'pcxt'},
            'scripts/pcxt_bios.py': {'pcxt'},
            'scripts/sim_fes_pcxt_fdc.py': {'pcxt'},
            'scripts/sim_fes_pcxt_media.py': {'pcxt'},
            'scripts/sim_fes_pcxt_media_diag.py': {'pcxt'},
            'scripts/sim_fes_pcxt_mailbox.py': {'pcxt'},
            'scripts/sim_fes_pcxt_dos.py': {'pcxt'},
            'scripts/build_fes_xt_bios.py': {'pcxt'},
            'scripts/build_pcxt_freedos_image.py': {'pcxt'},
            'scripts/pcxt_acceptance_media.py': {'pcxt'},
            'cores/fes-common/vendor/kf8259/KF8259.sv': {'pcxt', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/vendor/kf8253/read_back.patch': {'pcxt', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/vendor/kf8253/control_word_reset.patch': {'pcxt', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/vendor/kf8253/terminal_count_wrap.patch': {'pcxt', 'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/rtl/fes_dma8237.sv': {'pcxt', 'pc386', 'pcp5'},
            'cores/fes-pc386/rtl/pc386_at_core.sv': {'pc386', 'pcp5'},
            'cores/fes-pc386/sim/pc386.vlt': {'pc286', 'pc386', 'pcp5'},
            'cores/fes-common/rtl/i386/fes_x87_round.sv': {'pc386', 'pcp5', 'de25-x87'},
            'cores/fes-pcp5/rtl/pcp5_fp.sv': {'pcp5'},
            'boards/de25nano/pcp5/fit_shell.py': {'pcp5'},
            'cores/fes-pc386/firmware/rombios/rombios.c': {'pc386', 'pcp5'},
            'cores/fes-pc386/firmware/fes_at/vga.asm': {'pc286', 'pc386', 'pcp5'},
            'cores/fes-pc386/firmware/vgabios/vgabios.c': {'pc386', 'pcp5'},
            'scripts/sim_fes_pc386.py': {'pc386', 'pcp5'},
            'scripts/build_pc386_firmware.py': {'pc286', 'pc386', 'pcp5'},
            'scripts/build_pc386_freedos_image.py': {'pc286', 'pc386', 'pcp5'},
            'scripts/pc386_quartus.py': {'pc386'},
            'scripts/yosys_netlist.py': {'pc386'},
            # The pc386 sealer's lockstep gate pins it (#1581 S5).
            'cores/fes-common/rtl/i386/toolchain.lock': {'pc386'},
            'cores/fes-common/sim/riscv/rv32_model.h': {'riscv'},
            'cores/fes-riscv/firmware/firmware.S': {'riscv'},
            'scripts/sim_fes_riscv.py': {'riscv'},
            'scripts/atari_st_slot.py': {'atari-st'},
            'scripts/build_atari_st_slot_card.py': {'atari-st'},
            'scripts/fetch_atari_st_emutos.py': {'atari-st'},
            'cores/fes-common/rtl/m68000/m68000.sv': {'m68000', 'atari-st'},
            'cores/fes-common/sim/m68000/pins_main.cpp': {'m68000'},
            'cores/fes-common/rtl/arm/fes_arm.sv': {'arm'},
            'cores/fes-common/sim/arm/Makefile': {'arm'},
            'cores/fes-common/rtl/m68020/m68020.sv': {'m68020', 'm68882'},
            'cores/fes-common/sim/m68020/images.tar.xz': {'m68020', 'm68882'},
            'cores/fes-common/rtl/m68882/m68882.sv': {'m68882'},
            'cores/fes-common/sim/m68882/fpu.S': {'m68882'},
            'cores/fes-common/rtl/fes_video_part_direct.v': {'coleco', 'atari-st', 'pcxt'},
            'cores/fes-common/rtl/fes_video_part_scanlines.v': {'coleco', 'atari-st', 'pcxt'},
            'scripts/test_fes_z80_pin_trace.py': {'z80'},
        }
        for path, consumers in cases.items():
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(set(graph(['sources/misteross/' + path])['cores']), consumers)
                self.assertEqual({lane for lane, selected in result['lanes'].items() if selected},
                                 {'parent', 'fpga'})

    def test_producer_software_does_not_recompile_unchanged_rtl(self):
        for path in ('scripts/build_fes_coleco_oss.py',
                     'scripts/fes_build_common.py', 'scripts/core_package.py',
                     'scripts/compiler_read_audit.py', 'tests/test_build_fes_sms.py',
                     'tests/test_export_core_package.py', 'tests/test_coleco_sim_shards.py',
                     'scripts/rom_map.py', 'scripts/rom_map_oracle.py', 'tests/test_rom_map.py',
                     'tests/test_core_package_v3.py', 'scripts/build_fes_atari_st_oss.py',
                     'tests/test_atari_st_producer.py', 'tests/test_atari_st_slot_card.py',
                     'scripts/synth_fes_pc386.py', 'scripts/build_fes_pcxt_quartus.py',
                     'scripts/toolchain_cache_maintenance.py'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertTrue(result['lanes']['fpga'])
                self.assertTrue(result['lanes']['parent'])
                self.assertEqual(result['cores'], [])

    def test_de25_local_producers_select_only_their_package_consumers(self):
        standard = {'atari-st', 'c64', 'pcxt', 'pc386', 'pcp5', 'de25-ramtest'}
        cases = {
            'boards/de25nano/producers/build_menu_package.py': {'menu', 'zx81', 'sh4', *standard},
            'boards/de25nano/producers/build_zx81_package.py': {'zx81'},
            'boards/de25nano/producers/review_audio_clocks.py': {'zx81', *standard},
            'boards/de25nano/package/core_package.py': {'menu', 'zx81', 'sh4', *standard},
            'boards/de25nano/package/export_core_package.py': {'menu', 'zx81', 'sh4', *standard},
        }
        for path, consumers in cases.items():
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(set(graph(['sources/misteross/' + path])['cores']), consumers)
                self.assertTrue(result['lanes']['fpga'])
                self.assertTrue(result['lanes']['parent'])

    def test_i386_software_inputs_do_not_select_core_simulations(self):
        for path in ('cores/fes-common/sim/i386/bochs_oracle.cpp', 'cores/fes-common/sim/i386/divergences.toml',
                     'cores/fes-common/sim/i386/bochs/instrument.h', 'cores/fes-common/sim/i386/frontend_tb.cpp',
                     'cores/fes-common/sim/i386/spike/spike_ag.sv', 'cores/fes-common/sim/i386/lockstep_tb.cpp',
                     'scripts/audit_fes_i386_case.py', 'scripts/fes_i386_oracle.py', 'scripts/test_fes_i386_vectors.py',
                     'scripts/test_fes_i386_test386.py', 'scripts/test_fes_i386_frontend.py',
                     'scripts/test_fes_i386_lockstep.py', 'scripts/test_fes_i386_latency.py',
                     'scripts/quartus_fes_i386.py', 'scripts/quartus_x87_spike.py',
                     'cores/fes-common/sim/i386/spike/spike_x87.sv',
                     'scripts/benchmark_fes_i386.py', 'scripts/fes_i386_ucode.py', 'scripts/i386_verilator.py',
                     'scripts/fes_i486_oracle.py', 'scripts/fes_i486_cases.py', 'scripts/test_fes_i486_lockstep.py',
                     'cores/fes-common/sim/i386/i486_tb.cpp', 'cores/fes-common/sim/i386/i486-expected-stops.txt'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(result['cores'], [])
                self.assertEqual({lane for lane, selected in result['lanes'].items() if selected},
                                 {'parent', 'fpga'})
        # The rule is the i386 directory only: a new shared RTL unit still fails broad.
        self.assertEqual(set(plan(['sources/misteross/cores/fes-common/rtl/fes_i386.sv'])['cores']), set(CORES))

    def test_pcxt_diagnostic_helpers_run_software_without_core_simulations(self):
        for name in ('audit_fes_pcxt_cdc.py', 'quartus_fes_pcxt.py', 'pcxt_quartus_mailbox.py',
                     'audit_fes_pcxt_hps_i2c.py', 'characterize_fes_pcxt_hps_i2c.py',
                     'screen_fes_pcxt_uncertainty.py'):
            with self.subTest(script=name):
                selected = plan(['sources/misteross/scripts/' + name])
                self.assertTrue(selected['lanes']['fpga'])
                self.assertEqual(selected['cores'], [])

    def test_pcp5_selects_every_de25_motherboard_simulation_input(self):
        # Read the actual source lists in a child interpreter: the imported
        # motherboard helpers use their own misteross scripts namespace.
        repo = Path(__file__).resolve().parents[1]
        module = repo / 'sources/misteross'
        program = """from boards.de25nano.pc386 import sim as board
from pathlib import Path
paths = set(board.sim.SYSTEM_RTL) - set(board.sim.CPU_RTL)
paths.update(board.DE25_RTL)
paths.update((board.COMMON_GUARD, board.ROOT / 'cores/fes-common/rtl/i386/fes_i386_pkg.sv'))
print('\\n'.join(sorted(str(path.relative_to(Path.cwd())) for path in paths)))
"""
        inputs = subprocess.check_output([sys.executable, '-c', program], cwd=module, text=True).splitlines()
        self.assertIn('cores/fes-pc386/rtl/pc386_kbc.sv', inputs)
        self.assertIn('cores/fes-pc386/rtl/pc386_vga.sv', inputs)
        for source in inputs:
            with self.subTest(source=source):
                self.assertIn('pcp5', graph(['sources/misteross/' + source])['cores'])

    def test_pcp5_and_sh4_select_their_de25_board_inputs(self):
        # Literal board paths that pc386's machine board (which pcp5 builds
        # through) and the Dreamcast producer read. Directory roots stand for
        # a file inside them; Dreamcast's own directory is already sh4.
        board = Path(__file__).resolve().parents[1] / 'sources/misteross/boards/de25nano'
        literal = re.compile(r'BOARD \+ "([A-Za-z0-9_./-]+)"')
        text = (board / 'machine/board.py').read_text()
        machine = set(literal.findall(text))
        shell = re.search(r'SHELL_FILES = \(([^)]*)\)', text).group(1)
        machine.update('shared-rtl/' + name for name in re.findall(r'"([\w.]+)"', shell))
        self.assertIn('shared-rtl/fes_computer_mailbox.v', machine)
        machine.update(('scanout/build.py', 'combined/build.py', 'display/build.py', 'hps/build.py',
                        'producers/build_machine_package.py', 'producers/build_menu_package.py',
                        'producers/review_audio_clocks.py', 'package/core_package.py'))
        dreamcast = set(literal.findall((board / 'dreamcast/managed.py').read_text()))
        dreamcast.update(re.findall(r"'boards/de25nano/([A-Za-z0-9_./-]+)'",
                                    (board / 'producers/build_menu_package.py').read_text()))
        dreamcast.update(('scanout/build.py', 'combined/build.py', 'display/build.py', 'hps/build.py',
                          'zx81-hps/managed_bram.py', 'producers/__init__.py',
                          'package/core_package.py', 'package/export_core_package.py'))
        self.assertIn('machine/machine_pll.ip', machine & dreamcast)
        self.assertIn('ramtest/build.py', dreamcast)
        for core, paths in (('pcp5', machine), ('sh4', dreamcast)):
            for path in sorted(paths):
                if path.endswith('/') or (board / path).is_dir():
                    continue
                with self.subTest(core=core, path=path):
                    self.assertTrue((board / path).exists(), path)
                    self.assertIn(core, graph(['sources/misteross/boards/de25nano/' + path])['cores'])
        # What CI runs: shared inputs keep both families and every producer
        # suite; the EMIF helpers run the ramtest and Dreamcast producer suites.
        for path in ('scanout/build.py', 'machine/machine_pll.ip', 'shared-rtl/fes_menu_reader.v'):
            with self.subTest(plan=path):
                result = plan(['sources/misteross/boards/de25nano/' + path])
                self.assertTrue({'pcp5', 'sh4'} <= set(result['cores']))
                self.assertEqual(result['producer_tests'], 'all')
        result = plan(['sources/misteross/boards/de25nano/ramtest/build.py'])
        self.assertEqual(result['producer_tests'], {'families': ['de25-ramtest', 'sh4'], 'modules': []})
        # Dreamcast reads neither the ZX81 board nor the standard machine shell.
        for path in ('zx81/build.py', 'machine/board.py', 'shared-rtl/fes_menu_control.v',
                     'shared-rtl/fes_firmware_upload.v', 'shared-rtl/fes_computer_mailbox.v'):
            with self.subTest(path=path):
                self.assertNotIn('sh4', graph(['sources/misteross/boards/de25nano/' + path])['cores'])

    def test_pcp5_selects_shared_paging_and_x87_simulation_inputs(self):
        # A dependency-only edit must select PCP5 without any PCP5 path in the diff.
        i386 = 'sources/misteross/cores/fes-common/rtl/i386/'
        x87_core = {'pc386', 'pcp5', 'de25-x87'}
        inputs = {
            'fes_i386_pkg.sv': {'pc386', 'pcp5'},
            'fes_i386_tlb.sv': {'pc386', 'pcp5'},
            **{f'fes_x87_{name}.sv': x87_core for name in (
                'pkg', 'fast', 'slow', 'core', 'round', 'trans_pkg', 'trans_rom', 'trans',
            )},
            'fes_x87_pipe.sv': {'pc386', 'de25-x87'},
        }
        for path, cores in inputs.items():
            with self.subTest(path=path):
                self.assertEqual(set(graph([i386 + path])['cores']), cores)

    def test_i386_rtl_selects_pc386_consumer(self):
        for path in ('fes_i386_qalign.sv', 'fes_i386_cpu.sv', 'new_cpu_unit.sv'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/cores/fes-common/rtl/i386/' + path])
                self.assertEqual(result['cores'], ['pc386'])
                self.assertEqual({lane for lane, selected in result['lanes'].items() if selected},
                                 {'parent', 'fpga'})
        mixed = plan(['sources/misteross/cores/fes-common/rtl/i386/fes_i386_cpu.sv',
                      'sources/misteross/cores/fes-zx81/rtl/zx81.v'])
        self.assertEqual(set(mixed['cores']), {'pc386', 'zx81'})

    def test_pc286_package_and_shared_at_dependencies(self):
        for path in ('rtl/pc286_cpu.sv', 'rtl/pc286_at.sv', 'vendor/spk286/rtl/timed/spk286_profiled.sv', 'sim/speaker.S'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/cores/fes-pc286/' + path])
                self.assertEqual(result['cores'], ['pc286'])
                self.assertEqual(result['producer_tests'], {'families': ['pc286'], 'modules': []})
        for script in ('build_fes_pc286_quartus.py', 'pc286_diagnostic.py', 'pc286_pipeline.py', 'pc286_guests.py', 'build_pc286_vgabios.py'):
            self.assertEqual(graph(['sources/misteross/scripts/' + script])['cores'], ['pc286'])
        for source in ('pc386_vga.sv', 'pc386_disk.sv', 'pc386_rate.sv', 'pc386_io.sv', 'pc386_sysctl.sv',
                       'pc386_ata.sv', 'pc386_kbc.sv', 'pc386_pic.sv', 'pc386_ram.sv', 'pc386_rtc.sv'):
            with self.subTest(source=source):
                result = graph(['sources/misteross/cores/fes-pc386/rtl/' + source])
                self.assertEqual(set(result['cores']), {'pc286', 'pc386', 'pcp5'})
        boot_disk = 'sources/misteross/cores/fes-pcxt/firmware/freedos-1.4-xt-360.img'
        self.assertEqual(set(graph([boot_disk])['cores']), {'pcxt', 'pc286'})

    def test_pc386_cpu_profile_only_selects_its_simulation_family(self):
        result = plan(['sources/misteross/scripts/pc386_cpu_profile.py'])
        self.assertEqual({lane for lane, selected in result['lanes'].items() if selected}, {'parent', 'fpga'})
        self.assertEqual(result['cores'], ['pc386'])
        mixed = plan(['sources/misteross/scripts/pc386_cpu_profile.py',
                      'sources/misteross/scripts/new_helper.py'])
        self.assertEqual(set(mixed['cores']), set(CORES))

    def test_pc386_core_owned_product_selects_the_pc386_family(self):
        result = plan(['sources/misteross/cores/fes-pc386/tools/build_pc386_product.py'])
        self.assertEqual(result['cores'], ['pc386'])
        self.assertTrue(result['lanes']['fpga'])

    def test_pc386_windows_checks_select_only_what_reads_them(self):
        result = plan(['sources/misteross/scripts/pc386_wfw.py'])
        self.assertEqual(result['cores'], ['pc386'])
        result = plan(['sources/misteross/scripts/pc386_wfw_kit_acceptance.py'])
        self.assertEqual(result['cores'], [])
        result = plan(['sources/misteross/scripts/pc386_cpu_status.py'])
        self.assertEqual(result['cores'], [])

    def test_quartus_host_dispatch_selects_no_cores(self):
        result = plan(['sources/misteross/scripts/quartus_jobs.py'])
        self.assertEqual(result['cores'], [])
        self.assertTrue(result['lanes']['fpga'])

    def test_verilator_host_dispatch_selects_no_cores(self):
        for path in ('scripts/verilator_jobs.py', 'scripts/verilator_tools.py',
                     'scripts/verilator_make_shell', 'scripts/verilator_make_shell.py'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(result['cores'], [])
                self.assertTrue(result['lanes']['fpga'])

    def test_unclassified_fpga_inputs_fail_broad(self):
        for path in ('', 'Makefile', 'toolchain.lock',
                     'toolchains/zx81-expansion.lock', 'scripts/new_helper.py',
                     'scripts/build_fes_new_core.py', 'scripts/build_fes_z80.py',
                     'cores/fes-new/rtl/top.v', 'cores/fes-common/rtl/new_unit.sv',
                     'cores/fes-common/generated/fes_application.vh'):
            with self.subTest(path=path):
                result = plan(['sources/misteross' + ('/' + path if path else '')])
                self.assertEqual(set(result['cores']), set(CORES))
                self.assertTrue(result['lanes']['fpga'])

    def test_misteross_tests_run_software_without_simulations(self):
        for path in ('tests/test_new_behavior.py', 'tests/producer_fixture.py',
                     'tests/fixtures/new/case.json'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/' + path])
                self.assertEqual(result['cores'], [])
                self.assertTrue(result['lanes']['fpga'])
                self.assertFalse(result['test_modes']['video'])

    def test_mixed_changes_union_consumers_and_keep_software_lane(self):
        result = plan(['sources/misteross/scripts/build_fes_sms.py',
                       'sources/misteross/cores/fes-sms/rtl/sms_vdp.sv',
                       'sources/misteross/cores/fes-zx81/sim/machine_tb.cpp'])
        self.assertEqual(set(result['cores']), {'sms', 'zx81'})
        self.assertTrue(result['lanes']['fpga'])

    def test_consumer_rules_cover_current_simulation_and_producer_sources(self):
        # Read Make's expanded recipes without running a simulator or building.
        # Checking source/include paths, not a hand-copied dependency inventory,
        # makes uncovered literal cross-family references fail even on a
        # software-only PR. This is not recursive compiler/import tracing.
        root = Path(__file__).resolve().parents[1] / 'sources/misteross'
        environment = dict(os.environ)
        for name in ('MAKEFLAGS', 'MFLAGS', 'FES_TOOLCHAIN_CACHE_ROOT', 'CACHE_ROOT'):
            environment.pop(name, None)
        for core in CORES:
            if core == 'de25-combined':
                # Its runtime inputs are the declared capture set (routed by
                # de25_combined_proof_source, tested below), and
                # test_de25nano_reference_computer.py checks its RTL inputs.
                continue
            targets = ['sim-fes-' + core]
            if core in ('sg1000', 'sms'):
                targets.append('sim-fes-' + core + '-oss')
            recipe = subprocess.check_output(
                ['make', '--no-print-directory', '--dry-run', 'VERILATOR=true', *targets],
                cwd=root, env=environment, text=True)
            # Some simulation recipes delegate to Python. Inspect that script as well as
            # each producer's literal source/include references; never import
            # producer modules (which could have execution side effects).
            producer_name = core.replace('-', '_')
            sources = [root / 'scripts' / ('build_fes_' + producer_name + '.py'),
                       root / 'scripts' / ('build_fes_' + producer_name + '_oss.py')]
            if core in ('application', 'menu', 'z80', 'riscv', 'pcxt', 'pc386', 'sdram', 'clock', 'm68070', 'cdi'):
                sources.append(root / ('scripts/sim_fes_' + core + '.py'))
            if core == 'cdi':
                sources.append(root / 'boards/de25nano/cdi/sim.py')
            if core == 'zx81':
                sources.append(root / 'scripts/sim_fes_zx81_session.py')
                sources.append(root / 'scripts/sim_fes_display_plane.py')
            recipe += ''.join(path.read_text() for path in sources if path.exists())
            references = set(re.findall(r'(?:cores/|boards/de25nano/(?:x87|ramtest_managed|clktest|cdi)/)[A-Za-z0-9_./-]+', recipe))
            # Every Verilator recipe loads each family's waivers, which name only that family's files.
            references = {path for path in references
                          if not re.fullmatch(r'cores/fes-[a-z0-9-]+/sim/verilator-5054\.vlt', path)}
            self.assertTrue(references, core)
            for path in references:
                with self.subTest(core=core, path=path):
                    self.assertIn(core, graph(['sources/misteross/' + path])['cores'],
                                  'new consumer requires a planner dependency rule')

    def test_docs_only_reports_explicit_skips_and_metadata(self):
        result = plan(['README.md', 'docs/development.md', 'sources/FogCast/docs/ARCHITECTURE.md'])
        self.assertEqual(result['skipped'], list(LANES))
        self.assertEqual(result['test_modes'],
                         {'video': False, 'media': False, 'full_race': False})
        self.assertTrue(result['always'])
        self.assertIn('hardware acceptance', result['not_run'])
        self.assertFalse(any(plan(['AGENTS.md'])['lanes'].values()))
        self.assertEqual(plan(['AGENTS.md'])['test_modes'],
                         {'video': False, 'media': False, 'full_race': False})

    def test_go_expansion_module_selects_software_consumers_only(self):
        for path in ('rbf.go', 'asset_test.go', 'go.mod', 'go.sum', 'testdata/linked.rbf'):
            with self.subTest(path=path):
                result = plan(['sources/misteross/expansion/' + path])
                self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled}, {'parent', 'host', 'fesos'})
                self.assertEqual(result['cores'], [])
        # The software module exception must not swallow adjacent FPGA trees.
        self.assertEqual(set(plan(['sources/misteross/expansion-other/new.v'])['cores']), set(CORES))

    def test_real_git_merge_base_deletes_and_renames(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            def git(*args):
                return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()
            git('init', '-q'); git('config', 'user.name', 'Test'); git('config', 'user.email', 'test@example.invalid')
            path = root/'sources/FogCast/main.go'
            path.parent.mkdir(parents=True); path.write_text('old')
            git('add', '.'); git('commit', '-qm', 'base')
            base = git('rev-parse', 'HEAD')
            git('checkout', '-qb', 'feature')
            path.unlink()
            moved = root/'sources/libmister-runtime/new.cpp'
            moved.parent.mkdir(parents=True); moved.write_text('old')
            git('add', '-A'); git('commit', '-qm', 'move between modules')
            head = git('rev-parse', 'HEAD')
            git('checkout', '-qb', 'base-advanced', base)
            (root/'unrelated.txt').write_text('base only')
            git('add', '.'); git('commit', '-qm', 'base advances')
            paths = changed_paths(root, 'HEAD', head)
            self.assertEqual(paths, ['sources/FogCast/main.go', 'sources/libmister-runtime/new.cpp'])
            result = plan(paths)
            self.assertTrue(result['lanes']['host'] and result['lanes']['runtime'])
            self.assertFalse(result['lanes']['fpga'])


    def test_embedded_tape_contract_has_only_private_c_and_go_consumers(self):
        from scripts.affected import EMBEDDED_TAPE_INPUTS, embedded_control_input, native_fabric_input
        definition = 'packages/fabric/fes_fabric_embedded_tape.yaml'
        source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
        registry = next(node.value for node in ast.parse(source.read_text()).body
                        if isinstance(node, ast.Assign) and
                        any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
        self.assertEqual({(module, path) for _, item, module, path in ast.literal_eval(registry)
                          if item == definition}, {
            ('FES', 'platform/embedded/firmware/generated/fes_embedded_tape.h'),
            ('FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_tape.go'),
        })
        for path in EMBEDDED_TAPE_INPUTS:
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual(result['cores'], [])
                self.assertEqual({k for k, v in result['lanes'].items() if v},
                                 {'parent', 'fpga', 'contracts'} if path.startswith('sources/')
                                 else ({'parent', 'fpga', 'fesos'} if path.startswith('platform/embedded/fesos/')
                                       else {'parent', 'fpga'}))
                self.assertTrue(embedded_control_input(path))
                self.assertTrue(native_fabric_input(path))
        self.assertEqual(set(plan([*EMBEDDED_TAPE_INPUTS,
            'sources/mister-packages/packages/fabric/unknown.yaml'])['cores']), set(CORES))


    def test_embedded_rom_definition_has_only_private_firmware_and_prototype_consumers(self):
        from scripts.affected import EMBEDDED_ROM_INPUTS, embedded_board_control_check_input
        definition = 'packages/fabric/fes_fabric_embedded_rom.yaml'
        source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
        registry = next(node.value for node in ast.parse(source.read_text()).body
                        if isinstance(node, ast.Assign) and
                        any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
        self.assertEqual({(module, path) for _, item, module, path in ast.literal_eval(registry)
                          if item == definition}, {
            ('FES', 'platform/embedded/firmware/generated/fes_embedded_rom.h'),
            ('misteross', 'prototypes/de25_board_control/generated/fes_embedded_rom.vh'),
        })
        for path in EMBEDDED_ROM_INPUTS:
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual(result['cores'], [])
                self.assertEqual({k for k, v in result['lanes'].items() if v},
                                 {'parent', 'fpga', 'contracts'} if path.startswith('sources/')
                                 else ({'parent', 'fpga', 'fesos'} if path.startswith('platform/embedded/fesos/')
                                       else {'parent', 'fpga'}))
                self.assertTrue(embedded_board_control_check_input(path))
        self.assertEqual(set(plan([*EMBEDDED_ROM_INPUTS,
            'sources/mister-packages/packages/fabric/unknown.yaml'])['cores']), set(CORES))


    def test_native_computer_has_no_shipped_core_consumer(self):
        for path in ('platform/embedded/fesos/computer/computer.go',
                     'platform/embedded/fesos/computer/testdata/probe.cpp',
                     'sources/mister-packages/packages/fabric/fes_fabric_embedded_computer.yaml',
                     'sources/mister-packages/testdata/oracles/fes-embedded-computer.json'):
            with self.subTest(path=path):
                result = plan([path])
                lanes = ({'parent', 'contracts'} if path.startswith('sources/')
                         else {'parent', 'fesos'})
                self.assertEqual(result['cores'], [])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, lanes)
        self.assertEqual(set(plan(['sources/mister-packages/packages/fabric/unknown.yaml'])['cores']), set(CORES))
        self.assertEqual(set(plan(['sources/mister-packages/packages/abi/fes_computer.yaml'])['cores']), set(CORES))


    def test_embedded_producer_is_a_standalone_simulation(self):
        for path in ('sources/misteross/prototypes/embedded_control/producer.py',
                     'sources/misteross/prototypes/embedded_control/embedded_producer_top.sv',
                     'sources/misteross/prototypes/embedded_control/probe.cpp'):
            with self.subTest(path=path):
                r = plan([path])
                self.assertEqual(r['cores'], [])
                self.assertEqual({k for k, v in r['lanes'].items() if v}, {'parent', 'fpga'})


    def test_de25_embedded_board_diagnostic_has_no_shipped_core_consumer(self):
        for path in ('sources/misteross/prototypes/de25_board_control/build.py',
                     'sources/misteross/prototypes/de25_board_control/fes_de25_embedded.sv',
                     'sources/misteross/prototypes/de25_board_control/verify.py'):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual(result['cores'], [])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, {'parent', 'fpga'})


    def test_embedded_control_has_only_its_standalone_consumer(self):
        for path in ('sources/misteross/cores/fes-common/rtl/fes_embedded_control.sv',
                     'sources/misteross/cores/fes-common/generated/fes_embedded_control.vh',
                     'platform/embedded/firmware/control.cpp'):
            with self.subTest(path=path):
                r = plan([path])
                self.assertEqual(r['cores'], [])
                self.assertEqual({k for k,v in r['lanes'].items() if v}, {'parent','fpga'})
        r = plan(['sources/mister-packages/packages/fabric/fes_fabric_embedded_control.yaml'])
        self.assertEqual(r['cores'], [])
        self.assertEqual({k for k,v in r['lanes'].items() if v}, {'parent','fpga','contracts'})
        self.assertEqual(set(plan(['sources/misteross/cores/fes-common/rtl/unknown.sv'])['cores']), set(CORES))


    def test_owned_firmware_definitions_have_only_embedded_c_and_go_consumers(self):
        for stem in ('bridges', 'sd', 'mac'):
            definition = 'packages/fabric/fes_fabric_embedded_' + stem + '.yaml'
            source = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
            registry = next(node.value for node in ast.parse(source.read_text()).body
                            if isinstance(node, ast.Assign) and
                            any(isinstance(name, ast.Name) and name.id == 'GENERATED' for name in node.targets))
            consumers = {(module, path) for _, item, module, path in ast.literal_eval(registry)
                         if item == definition}
            self.assertEqual(consumers, {
                ('FES', 'platform/embedded/firmware/generated/fes_embedded_' + stem + '.h'),
                ('FES', 'platform/embedded/fesos/embeddedcontrol/generated/fes_embedded_' + stem + '.go'),
            })
            paths = ['sources/mister-packages/' + definition,
                     'sources/mister-packages/testdata/oracles/fes-embedded-' + stem + '.json']
            for path in paths:
                with self.subTest(path=path):
                    result = plan([path])
                    self.assertEqual(result['cores'], [])
                    self.assertEqual({k for k, v in result['lanes'].items() if v},
                                     {'parent', 'fpga', 'contracts'})
            # Unreviewed neighbors retain the conservative all-consumer rule.
            for path in ('sources/mister-packages/packages/fabric/unknown.yaml',
                         'sources/mister-packages/testdata/oracles/unknown.json'):
                self.assertEqual(set(plan([*paths, path])['cores']), set(CORES))


    def test_native_nano_profile_has_no_linux_or_shipped_core_consumer(self):
        path = 'sources/mister-packages/packages/programming/de25_embedded.yaml'
        result = plan([path])
        self.assertEqual({lane for lane, enabled in result['lanes'].items() if enabled}, {'parent', 'contracts'})
        self.assertEqual(result['cores'], [])
        self.assertFalse(any(result['test_modes'].values()))
        self.assertTrue(native_compatibility_input(path))

    def test_fesos_inputs_select_fesos_lane_without_broadening_unrelated_changes(self):
        for path, expected_lanes in (
            ('platform/embedded/fesos/gic/gic.go', {'parent', 'fesos'}),
            ('platform/embedded/fesos/toolchain.lock.toml', {'parent', 'fesos'}),
            ('platform/embedded/experiment.py', {'parent', 'fesos'}),
            ('platform/embedded/nano/probe-profile.json', {'parent', 'fesos'}),
            ('platform/embedded/nano/hps_context.py', {'parent', 'fesos'}),
            ('platform/embedded/runtime/admission_oracle.cpp', {'parent', 'fesos'}),
            ('scripts/ci_tamago.sh', {'parent', 'fesos'}),
            ('scripts/fesos_ci.py', {'parent', 'fesos'}),
            ('tests/test_fesos_ci.py', {'parent', 'fesos'}),
            ('sources/FogCast/corepackage/archive.go', {'parent', 'host', 'fesos'}),
            ('sources/misteross/expansion/rbf.go', {'parent', 'host', 'fesos'}),
            ('sources/misteross/scripts/core_package.py', {'parent', 'fpga', 'fesos'}),
            ('sources/libmister-runtime/src/native/core_package.cpp', {'parent', 'host', 'runtime', 'fesos'}),
            ('sources/libmister-runtime/src/daemon/json.hpp', {'parent', 'host', 'runtime', 'fesos'}),
        ):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, expected_lanes)
                self.assertEqual(result['cores'], [])
        # Markdown docs still select no lanes.
        self.assertFalse(any(plan(['platform/embedded/fesos/README.md'])['lanes'].values()))
        self.assertFalse(any(plan(['sources/FogCast/README.md'])['lanes'].values()))
        # Unrelated FPGA RTL, Linux runtime, or image edits do not select the fesos lane.
        self.assertFalse(plan(['sources/misteross/cores/fes-pong/rtl/pong.v'])['lanes']['fesos'])
        self.assertFalse(plan(['sources/libmister-runtime/tests/unit/basic.cpp'])['lanes']['fesos'])
        self.assertFalse(plan(['image/Makefile'])['lanes']['fesos'])

    def test_fesos_fogcast_closure_skips_unimported_packages_and_tests_but_fails_closed(self):
        for path, expected_lanes in (
            # Host-only binaries and packages not imported by tamago or fogcast-embedded-host.
            ('sources/FogCast/cmd/mister-agent/main.go', {'parent', 'host'}),
            ('sources/FogCast/cmd/fogcast-api/main.go', {'parent', 'host'}),
            ('sources/FogCast/internal/input/local.go', {'parent', 'host'}),
            ('sources/FogCast/internal/targetcache/manager.go', {'parent', 'host'}),
            ('sources/FogCast/launcherconfig/config.go', {'parent', 'host'}),
            # FogCast unit tests are never compiled by tamago or go build ./cmd/fogcast-embedded-host.
            ('sources/FogCast/ui/tenfoot/app_test.go', {'parent', 'host'}),
            ('sources/FogCast/corepackage/archive_test.go', {'parent', 'host'}),
            ('sources/FogCast/fogcast/service_test.go', {'parent', 'host'}),
            # Imported packages, fogcast-embedded-host, embedded assets, module files, and unknown paths select fesos.
            ('sources/FogCast/cmd/fogcast-embedded-host/main.go', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/fogcast/service.go', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/ui/tenfoot/tape.go', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/ui/rooms/examples/setup-folders/main.lua', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/appliance/blockprobe/probe.go', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/go.mod', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/go.sum', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/appliance/go.mod', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/appliance/go.sum', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/Makefile', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/unknown_pkg/foo.go', {'parent', 'host', 'fesos'}),
            ('sources/FogCast/cmd/mister-agent/../../corepackage/archive.go', {'parent', 'host', 'fesos'}),
        ):
            with self.subTest(path=path):
                result = plan([path])
                self.assertEqual({k for k, v in result['lanes'].items() if v}, expected_lanes)
                self.assertEqual(result['cores'], [])




    def test_fesos_fogcast_closure_parses_go_import_literals_and_specs(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            tamago = root / 'platform/embedded/fesos'
            embedded_host = root / 'sources/FogCast/cmd/fogcast-embedded-host'
            tamago.mkdir(parents=True)
            embedded_host.mkdir(parents=True)
            (embedded_host / 'main.go').write_text('package main\n')
            (tamago / 'imports.go').write_text(
                'package main\n'
                'import `github.com/fes-system/fes/sources/software/rawpkg`\n'
                'import "github.com/fes-system/fes/sources/software/escaped\\x50kg"\n'
                'import (\n'
                '    // The alias is part of this import spec.\n'
                '    alias "github.com/fes-system/fes/sources/software/grouped"\n'
                '    /* A comment between grouped specs. */\n'
                '    . "github.com/fes-system/fes/sources/software/dotpkg"\n'
                '    _ `github.com/fes-system/fes/sources/software/blankpkg`\n'
                ')\n'
                '// import "github.com/fes-system/fes/sources/software/commented"\n'
                '/* import "github.com/fes-system/fes/sources/software/block-commented" */\n'
                'var _ = "import \\"github.com/fes-system/fes/sources/software/quoted-text\\""\n')
            packages = ('rawpkg', 'escapedPkg', 'grouped', 'dotpkg', 'blankpkg',
                        'commented', 'block-commented', 'quoted-text')
            for package in packages:
                package_dir = root / 'sources/FogCast' / package
                package_dir.mkdir(parents=True)
                (package_dir / 'fixture.go').write_text('package fixture\n')

            closure = fesos_fogcast_packages(root)
            self.assertIsNotNone(closure)
            imported, _ = closure
            self.assertTrue({'cmd/fogcast-embedded-host', 'rawpkg', 'escapedPkg',
                             'grouped', 'dotpkg', 'blankpkg'} <= imported)
            self.assertNotIn('commented', imported)
            self.assertNotIn('block-commented', imported)
            self.assertNotIn('quoted-text', imported)

    def test_fesos_fogcast_import_parse_errors_widen_to_fesos(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            tamago = root / 'platform/embedded/fesos'
            embedded_host = root / 'sources/FogCast/cmd/fogcast-embedded-host'
            tamago.mkdir(parents=True)
            embedded_host.mkdir(parents=True)
            (embedded_host / 'main.go').write_text('package main\n')
            (tamago / 'bad_import.go').write_text(
                'package main\nimport (\n alias "github.com/fes-system/fes/sources/software/known"\n broken\n)\n')
            self.assertIsNone(fesos_fogcast_packages(root))

        with patch('scripts.affected.fesos_fogcast_packages', return_value=None):
            self.assertTrue(fesos_fogcast_input('sources/FogCast/internal/input/local.go'))

    def test_de25_combined_proof_captured_inputs_select_the_lane_that_checks_them(self):
        """Every input of the DE25 combined client proof must reach a run of it.

        #1804 changed five captured runtime headers without selecting the lane
        that checked them, and the failure surfaced on an unrelated pull request
        (DeanoC/fes#1842).
        """
        root = Path(__file__).resolve().parents[1]
        captured = de25_combined_proof_paths(root)
        self.assertTrue(captured, 'the capture set must not be empty')
        for path in captured:
            relative = path.relative_to(root).as_posix()
            with self.subTest(path=relative):
                self.assertTrue(path.is_file(), f'{relative} is captured but missing')
                result = plan([relative])
                self.assertIn('de25-combined', result['cores'],
                              f'{relative} is compiled by the DE25 combined proof but does not run it')
                # A runtime input needs no producer suite.
                self.assertEqual(result['lanes']['fpga'],
                                 not relative.startswith(MODULE_ROOTS['runtime'] + '/'))

    def test_runtime_sources_outside_the_de25_capture_do_not_select_fpga(self):
        """The capture predicate must not widen the runtime module wholesale."""
        for relative in ('sources/libmister-runtime/src/daemon/controller.cpp',
                         'sources/libmister-runtime/src/daemon/protocol.cpp',
                         'sources/libmister-runtime/src/native/de25_computer.cpp.orig',
                         # Headers the ZX81 client does not compile.
                         'sources/libmister-runtime/src/native/mister_megacd.hpp',
                         'sources/libmister-runtime/src/native/de25_mister_shell.hpp',
                         'sources/libmister-runtime/src/native/de25_core_contract.hpp'):
            with self.subTest(path=relative):
                self.assertFalse(plan([relative])['lanes']['fpga'])


class PullRequestNarrowingTests(unittest.TestCase):
    """A PR simulates its own core and verified benches; the nightly covers consumers."""

    def cores(self, path):
        return plan(['sources/misteross/' + path])['cores']

    def test_core_change_selects_only_that_core(self):
        self.assertEqual(self.cores('cores/fes-coleco/rtl/coleco_machine.sv'), ['coleco'])
        self.assertEqual(self.cores('cores/fes-pong/rtl/pixel_pll.v'), ['pong'])
        self.assertEqual(self.cores('boards/de25nano/atari-st/derive.py'), ['atari-st'])

    def test_shared_unit_a_bench_compiles_selects_the_bench(self):
        self.assertEqual(self.cores('cores/fes-common/rtl/z80/fes_z80_engine.sv'), ['z80'])
        self.assertEqual(self.cores('cores/fes-common/rtl/sdram/fes_sdram.v'), ['sdram'])
        self.assertEqual(self.cores('cores/fes-common/rtl/i386/fes_x87_core.sv'), ['de25-x87'])
        self.assertEqual(self.cores('cores/fes-common/rtl/clock/fes_clock_measure.v'), ['clock'])
        self.assertEqual(self.cores('cores/fes-common/rtl/m68070/fes_68070_cpu.sv'), ['cdi', 'm68070'])
        self.assertEqual(self.cores('cores/fes-common/sim/m68070/part_tb.cpp'), ['m68070'])
        self.assertEqual(self.cores('cores/fes-common/rtl/m68020/m680x0.sv'), ['m68020', 'm68882'])
        self.assertEqual(self.cores('cores/fes-common/rtl/m68020/m68030_ram.sv'), ['m68020', 'm68882'])
        self.assertEqual(self.cores('cores/fes-common/rtl/m68020/m68ec030.sv'), ['m68020'])
        self.assertEqual(self.cores('cores/fes-common/rtl/m68882/m68882_engine.sv'), ['m68882'])
        self.assertEqual(self.cores('cores/fes-cdi/rtl/cdi_mcd212.sv'), ['cdi'])
        self.assertEqual(self.cores('scripts/sim_fes_cdi.py'), ['cdi'])
        self.assertEqual(self.cores('boards/de25nano/cdi/fes_de25_cdi_standard.v'), ['cdi'])
        self.assertEqual(self.cores('boards/de25nano/shared-rtl/fes_cdi_core.sv'), ['cdi'])
        self.assertEqual(self.cores('boards/de25nano/pc386/fes_de25_window_arbiter.v'), ['cdi', 'pc386'])
        self.assertEqual(self.cores('cores/fes-pc386/rtl/pc386_atapi_media.sv'), ['cdi', 'pc386'])
        self.assertEqual(self.cores('cores/fes-pc386/rtl/pc386_native_pcm.sv'), ['cdi', 'pc386'])
        self.assertIn('cdi', self.cores('boards/de25nano/shared-rtl/fes_computer_mailbox.v'))
        self.assertEqual(self.cores('cores/fes-common/sim/m68070/m68070_bench.h'), ['m68070'])
        self.assertEqual(self.cores('scripts/fes_68070_oracle.py'), ['m68070'])
        self.assertEqual(self.cores('cores/fes-common/rtl/fes_audio_i2s.v'), ['application'])
        self.assertEqual(self.cores('cores/fes-common/rtl/fes_audio_output.v'), ['application'])
        self.assertEqual(self.cores('cores/fes-common/rtl/fes_audio_capture_fifo.v'), ['application'])
        self.assertEqual(self.cores('cores/fes-common/rtl/fes_menu_audio_fifo.v'), ['application'])

    def test_shared_clock_library_selects_its_bench_and_clktest(self):
        for path in ('cores/fes-common/rtl/clock/fes_clock_cascade_ctrl.v',
                     'cores/fes-common/rtl/clock/fes_hvio_cdiv_mod.v',
                     'cores/fes-common/rtl/clock/fes_dps_hvio_avl.v',
                     'cores/fes-common/rtl/clock/fes_clock_measure.v'):
            with self.subTest(path=path):
                self.assertEqual(graph(['sources/misteross/' + path])['cores'], ['clock', 'de25-clktest'])
        for path in ('cores/fes-common/rtl/clock/fes_dps_frac_stepper.v',
                     'cores/fes-common/rtl/clock/fes_dps_native_phy.v',
                     'cores/fes-common/rtl/clock/fes_pll_reconfig_hvio.v'):
            with self.subTest(path=path):
                self.assertEqual(graph(['sources/misteross/' + path])['cores'], ['clock'])
        self.assertEqual(graph(['sources/misteross/boards/de25nano/clktest/build.py'])['cores'],
                         ['de25-clktest'])

    def test_shared_unit_no_bench_compiles_keeps_every_consumer(self):
        for path in ('cores/fes-common/rtl/coleco_vdp.sv', 'cores/fes-common/rtl/fes_display_plane.v',
                     'cores/fes-common/rtl/i386/fes_i386_tlb.sv',
                     'cores/fes-common/rtl/sdram/fes_sdram_de25_avalon.v',
                     'cores/fes-common/rtl/i386/fes_x87_trans.sv'):
            with self.subTest(path=path):
                self.assertEqual(self.cores(path), graph(['sources/misteross/' + path])['cores'])

    def test_bench_inputs_are_compiled_by_their_bench(self):
        root = Path(__file__).resolve().parents[1] / 'sources/misteross'
        recipes = {'application': ['scripts/sim_fes_application.py'], 'z80': ['scripts/sim_fes_z80.py'],
                   'sdram': ['scripts/sim_fes_sdram.py'], 'de25-x87': ['boards/de25nano/x87/build.py'],
                   'clock': ['scripts/sim_fes_clock.py'], 'm68070': ['scripts/sim_fes_m68070.py'],
                   'm68000': ['cores/fes-common/sim/m68000/Makefile'],
                   'm68020': ['cores/fes-common/sim/m68020/Makefile'],
                   'm68882': ['cores/fes-common/sim/m68882/Makefile'],
                   'arm': ['cores/fes-common/sim/arm/Makefile'],
                   'cdi': ['scripts/sim_fes_cdi.py', 'boards/de25nano/cdi/sim.py']}
        self.assertEqual(set(recipes), set(BENCH_INPUTS))
        for bench, paths in BENCH_INPUTS.items():
            text = ''.join((root / name).read_text() for name in recipes[bench])
            for path in paths:
                with self.subTest(bench=bench, path=path):
                    self.assertTrue((root / path).is_file())
                    self.assertIn(PurePosixPath(path).name, text)
                    self.assertIn(bench, fpga_cores('sources/misteross/' + path)[0])

    def test_reason_names_the_cores_the_nightly_covers(self):
        reasons = plan(['sources/misteross/cores/fes-coleco/rtl/coleco_machine.sv'])['reasons']
        self.assertTrue(reasons[0].endswith('nightly covers sg1000, sms'), reasons)

    def test_unclassified_inputs_still_select_every_core(self):
        self.assertEqual(set(self.cores('cores/fes-common/generated/fes_application.vh')), set(CORES))
        self.assertEqual(set(plan(['<new-branch>'])['cores']), set(CORES))


class PushSkewTests(unittest.TestCase):
    """A merged pull request reruns only lanes main's later changes also reach."""
    ZX81 = 'sources/misteross/cores/fes-zx81/rtl/fes_zx81_top.v'
    C64 = 'sources/misteross/cores/fes-c64/rtl/c64_top.v'
    TENFOOT = 'sources/FogCast/internal/httpapi/server.go'

    def test_no_skew_reruns_nothing(self):
        result = skew_plan(plan([self.ZX81, self.TENFOOT]), [], 'a' * 40)
        self.assertFalse(any(result['lanes'].values()))
        self.assertEqual(result['cores'], [])
        self.assertEqual(result['skew'], {'tested_head': 'a' * 40, 'paths': []})

    def test_disjoint_lanes_and_cores_are_not_rerun(self):
        merged = plan([self.TENFOOT])
        result = skew_plan(merged, [self.ZX81], 'a' * 40)
        self.assertTrue(result['lanes']['parent'])
        self.assertFalse(result['lanes']['host'])
        self.assertFalse(result['lanes']['fpga'])
        self.assertEqual(result['cores'], [])
        self.assertFalse(result['test_modes']['full_race'])
        # Two core changes share the fpga lane but not a simulation.
        result = skew_plan(plan([self.ZX81]), [self.C64], 'a' * 40)
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['cores'], [])

    def test_shared_lanes_and_cores_rerun_with_the_merged_selection(self):
        merged = plan([self.ZX81, self.TENFOOT])
        result = skew_plan(merged, [self.ZX81.replace('top', 'video'), 'sources/FogCast/ui/tenfoot/app.go'], 'a' * 40)
        self.assertEqual(result['lanes'], merged['lanes'] | {'fesos': False})
        self.assertIn('zx81', result['cores'])
        self.assertEqual(result['paths'], merged['paths'])

    def test_unknown_skew_input_keeps_the_whole_merged_plan(self):
        merged = plan([self.ZX81, self.TENFOOT])
        result = skew_plan(merged, ['some-new-root/file'], 'a' * 40)
        self.assertEqual(result['lanes'], merged['lanes'])
        self.assertEqual(result['cores'], merged['cores'])
        self.assertEqual(result['test_modes'], merged['test_modes'])


    def test_producer_tests_widen_for_cores_main_changed_later(self):
        shared = 'sources/misteross/cores/fes-common/rtl/fes_audio_i2s.v'
        merged = plan([self.ZX81])
        self.assertEqual(merged['producer_tests'], {'families': ['zx81'], 'modules': []})
        # Main later changed another core: the fpga lane reruns, so c64's suites join zx81's.
        result = skew_plan(merged, [self.C64], 'a' * 40)
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['producer_tests'], {'families': ['c64', 'zx81'], 'modules': []})
        # Main later changed shared RTL: every producer suite runs.
        result = skew_plan(merged, [shared], 'a' * 40)
        self.assertTrue(result['lanes']['fpga'])
        self.assertEqual(result['producer_tests'], 'all')
        # Main later changed nothing in the fpga lane: the merged selection stays.
        result = skew_plan(merged, [self.TENFOOT], 'a' * 40)
        self.assertEqual(result['producer_tests'], {'families': ['zx81'], 'modules': []})
        # The merged pull request already ran every suite: stays 'all'.
        result = skew_plan(plan([shared]), [self.C64], 'a' * 40)
        self.assertEqual(result['producer_tests'], 'all')

    def test_skew_exception_falls_back_to_the_full_push_plan(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            def git(*args):
                return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()
            git('init', '-q', '-b', 'main')
            git('config', 'user.email', 'ci@example.invalid')
            git('config', 'user.name', 'CI')
            revisions = []
            for name in ('a.txt', self.ZX81):
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(name + '\n')
                git('add', name)
                git('commit', '-q', '-m', name)
                revisions.append(git('rev-parse', 'HEAD'))
            base, head = revisions
            script = Path(__file__).resolve().parents[1] / 'scripts' / 'affected.py'
            def run(*extra):
                return subprocess.run([sys.executable, str(script), '--root', str(root),
                                       '--base', base, '--head', head, *extra],
                                      text=True, capture_output=True)
            full = run()
            self.assertEqual(full.returncode, 0, full.stderr)
            # An unknown tested head makes the skew diff raise.
            narrowed = run('--tested-head', 'f' * 40)
            self.assertEqual(narrowed.returncode, 0, narrowed.stderr)
            self.assertEqual(json.loads(narrowed.stdout), json.loads(full.stdout))
            self.assertTrue(any(json.loads(full.stdout)['lanes'].values()))
            self.assertIn('push runs its full plan: skew narrowing against tested head', narrowed.stderr)
            self.assertNotIn('push runs its full plan', full.stderr)


if __name__ == '__main__':
    unittest.main()
