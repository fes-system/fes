"""Routine/extended test-mode policy shared by CI and the affected runner."""
import contextlib
import inspect
import io
import json
import os
import re
import subprocess
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

from tests import test_factory_video_publication as publication

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import host_tests
import parent_tests
import test_policy

ROOT = Path(__file__).resolve().parents[1]
ALL_FALSE = {'video': False, 'media': False, 'full_race': False}
ALL_TRUE = {'video': True, 'media': True, 'full_race': True}
RACE = ['go', 'test', '-race', '-short', '-timeout', '30m']


class SelectTestModesTests(unittest.TestCase):
    def test_de25_managed_card_inputs_select_real_media(self):
        for path in ('image/de25-nano/managed_media.py',
                     'tests/test_de25_managed_media.py'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]),
                                 {'video': False, 'media': True, 'full_race': False})

    def test_de25_pr_control_selects_diagnostic_checks_without_expensive_core_modes(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_pr_control.yaml'
        paths = [definition, 'sources/misteross/boards/de25nano/link-proof/fpga/control.v',
                 'sources/libmister-runtime/src/native/de25_pr_control.cpp']
        self.assertEqual(test_policy.select_test_modes(paths), ALL_FALSE)
        self.assertEqual(test_policy.select_test_modes(
            [*paths, definition.replace('pr_control.yaml', 'pr_control_other.yaml')]), ALL_TRUE)

    def test_standalone_de25_ramtest_does_not_admit_de10_or_shared_contracts(self):
        definition = 'sources/mister-packages/packages/fabric/fes_fabric_de25_ramtest.yaml'
        diagnostic = [definition, 'sources/misteross/boards/de25nano/ramtest/endpoint.v',
                      'sources/misteross/boards/de25nano/ramtest/jtag.tcl']
        self.assertEqual(test_policy.select_test_modes(diagnostic), ALL_FALSE)
        for other in (definition.replace('ramtest.yaml', 'ramtest_other.yaml'),
                      'sources/mister-packages/packages/abi/fes_application.yaml'):
            with self.subTest(other=other):
                self.assertEqual(test_policy.select_test_modes([*diagnostic, other]), ALL_TRUE)
        self.assertEqual(test_policy.select_test_modes(
            [*diagnostic, 'sources/misteross/cores/fes-ramtest/rtl/ramtest.v']),
            {'video': True, 'media': False, 'full_race': False})

    def test_private_de25_dma_test_kernel_has_no_appliance_media_consumer(self):
        path = 'image/kernel/de25-dma/de25_dma.c'
        self.assertEqual(test_policy.select_test_modes([path]), ALL_FALSE)
        for other in ('image/kernel/fes-window/fes_window.c',
                      'image/kernel/de25-dma-other/driver.c',
                      'image/kernel/de25-dma/../fes-window/fes_window.c'):
            with self.subTest(other=other):
                self.assertTrue(test_policy.select_test_modes([path, other])['media'])

    def test_de25_linux_does_not_select_unrelated_de10_media_suites(self):
        de25 = ['image/de25-nano/build.py', 'image/de25-nano/vendor.lock.toml',
                'image/de25-nano/rootfs/overlay/etc/inittab']
        self.assertEqual(test_policy.select_test_modes(de25), ALL_FALSE)
        for path in ('image/scripts/build-target-image.sh', 'boot-media.lock.toml',
                     'image/de25-nano-other/build.py', 'image/de25-nano/../scripts/build.sh'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([*de25, path]),
                                 {'video': False, 'media': True, 'full_race': False})
        self.assertEqual(test_policy.select_test_modes([*de25, 'scripts/bundle.py']),
                         {'video': True, 'media': False, 'full_race': False})
        self.assertEqual(test_policy.select_test_modes([*de25, 'unknown/new.bin']), ALL_TRUE)

    def test_ordinary_and_policy_only_changes_select_no_extended_mode(self):
        for path in ('sources/FogCast/internal/hostapi/ui_app.js',
                     'sources/FogCast/catalog/query_test.go',
                     'sources/FogCast/cmd/fogcast/main.go',
                     'scripts/test_policy.py', 'scripts/ci_gate.py',
                     'sources/mister-packages/internal/emitcpp/emitcpp.go',
                     'sources/mister-packages/go.mod',
                     'sources/libmister-runtime/src/protocol.cpp',
                     '.github/workflows/check.yml', 'Makefile'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]), ALL_FALSE)

    def test_video_relevant_inputs_select_video_only(self):
        for path in ('scripts/factory_video_parts.py', 'scripts/core_catalog.py',
                     'scripts/core_dev_accept.py', 'scripts/core_dev.py',
                     'scripts/package_acceptance_isolated.py',
                     'scripts/recipes.py', 'scripts/bundle.py',
                     'scripts/artifact_cache.py', 'config/core-recipes.toml',
                     'tests/test_factory_video_parts.py',
                     'tests/test_factory_video_publication.py',
                     'sources/misteross/cores/fes-coleco/rtl/machine.sv',
                     'sources/misteross/expansion/rbf.go',
                     'sources/FogCast/corepackage/install.go',
                     'sources/FogCast/corecatalog/entries.go',
                     'sources/FogCast/catalog/query.go', 'sources/FogCast/fogcast/service.go'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]),
                                 {'video': True, 'media': False, 'full_race': False})

    def test_misteross_inputs_outside_video_recipes_stay_routine(self):
        for path in ('sources/misteross/tests/test_lockfile.py',
                     'sources/misteross/Makefile', 'sources/misteross/README.md',
                     'sources/misteross/experiments/570/tb.cpp',
                     'sources/misteross/cores/fes-sms/rtl/sms_vdp.sv',
                     'sources/misteross/cores/fes-apple2/rtl/top.sv'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]), ALL_FALSE)
        for path in ('sources/misteross/scripts/new_helper.py',
                     'sources/misteross/toolchain.lock',
                     'sources/misteross/cores/fes-common/rtl/fes_video_part_direct.v',
                     'sources/misteross/cores/fes-coleco/rtl/coleco_machine.sv'):
            with self.subTest(path=path):
                self.assertTrue(test_policy.select_test_modes([path])['video'])

    def test_shared_script_and_dependency_inputs_select_video_and_media(self):
        for path in ('scripts/build.py', 'scripts/inputs.py', 'scripts/native_dev.py',
                     'scripts/environment.py',
                     'sources/FogCast/go.mod', 'sources/FogCast/go.sum'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]),
                                 {'video': True, 'media': True, 'full_race': False})

    def test_media_relevant_inputs_select_media_only(self):
        for path in ('image/Makefile', 'image/scripts/build-target-image.sh',
                     'platform/internal/applianceboot/boot.go', 'containers/build/Dockerfile',
                     'profiles/native-integration-dev.toml', 'boot-media.lock.toml',
                     'scripts/media.py', 'scripts/media_container.py',
                     'scripts/appliance.py', 'scripts/appliance_media.py',
                     'scripts/platform.py', 'scripts/image_toolchain.py',
                     'tests/test_media_image.py', 'tests/test_appliance.py',
                     'tests/test_appliance_media.py',
                     'sources/FogCast/appliance/update.go',
                     'sources/FogCast/cmd/target-image-lock/main.go',
                     'sources/FogCast/internal/targetimage/lock.go'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]),
                                 {'video': False, 'media': True, 'full_race': False})

    def test_contracts_and_unknown_inputs_select_everything(self):
        for path in ('sources/mister-packages/packages/abi/new.yaml',
                     'unknown/new.bin', '<new-branch>'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]), ALL_TRUE)

    def test_descriptive_de25_board_stays_routine_without_narrowing_shared_changes(self):
        de25 = ['sources/mister-packages/packages/board/de25_nano.yaml',
                'sources/mister-packages/packages/fabric/fes_fabric_de25_computer.yaml',
                'sources/misteross/boards/de25nano/blinky.sv']
        self.assertEqual(test_policy.select_test_modes(de25), ALL_FALSE)
        for path in ('sources/mister-packages/packages/board/de10_nano.yaml',
                     'sources/mister-packages/packages/board/de25_nano_other.yaml',
                     'sources/mister-packages/packages/platform/de25_nano.yaml',
                     'sources/mister-packages/packages/abi/fes_application.yaml',
                     'unknown/new.bin'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([*de25, path]), ALL_TRUE)
        self.assertEqual(test_policy.select_test_modes(
            [*de25, 'sources/misteross/cores/fes-common/rtl/fes_video_part_direct.v']),
            {'video': True, 'media': False, 'full_race': False})

    def test_documentation_is_ignored_and_prefix_siblings_stay_conservative(self):
        self.assertEqual(test_policy.select_test_modes(['docs/guide.md']), ALL_FALSE)
        self.assertEqual(test_policy.select_test_modes(['AGENTS.md', 'sources/FogCast/AGENTS.md']), ALL_FALSE)
        for path in ('scripts-other/new.py', 'sources/FogCast-catalog/x.go'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]), ALL_TRUE)
        # Siblings inside a recognized root are recognized, not relevant.
        self.assertEqual(test_policy.select_test_modes(['sources/FogCast/catalog2/x.go']),
                         ALL_FALSE)

    def test_mixed_and_renamed_changes_union_modes(self):
        self.assertEqual(test_policy.select_test_modes(
            ['image/old.sh', 'image/new.sh', 'sources/FogCast/internal/hostapi/ui.js']),
            {'video': False, 'media': True, 'full_race': False})
        self.assertEqual(test_policy.select_test_modes(
            ['scripts/bundle.py', 'image/Makefile']),
            {'video': True, 'media': True, 'full_race': False})

    def test_validate_rejects_malformed_and_lane_inconsistent_modes(self):
        for bad in (None, [], {}, {'video': True}, 'true',
                    {'video': 1, 'media': False, 'full_race': False},
                    {'video': 'true', 'media': False, 'full_race': False},
                    {'video': True, 'media': False, 'full_race': False, 'x': False}):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                test_policy.validate_test_modes(bad)
        test_policy.validate_test_modes(ALL_TRUE)
        test_policy.validate_test_modes(ALL_TRUE, {'parent': True, 'host': True})
        for modes, lanes in [(dict(ALL_TRUE), {'parent': False, 'host': True}),
                             ({'video': False, 'media': True, 'full_race': False},
                              {'parent': False, 'host': True}),
                             ({'video': False, 'media': False, 'full_race': True},
                              {'parent': True, 'host': False})]:
            with self.subTest(modes=modes, lanes=lanes), self.assertRaises(ValueError):
                test_policy.validate_test_modes(modes, lanes)


    def test_private_tape_contract_keeps_routine_consumer_checks(self):
        path = 'sources/mister-packages/packages/fabric/fes_fabric_embedded_tape.yaml'
        self.assertEqual(test_policy.select_test_modes([path]), ALL_FALSE)
        for neighbor in ('sources/mister-packages/packages/fabric/fes_fabric_embedded_tape_other.yaml',
                         'sources/mister-packages/packages/abi/fes_computer.yaml', 'unknown/new.bin'):
            self.assertEqual(test_policy.select_test_modes([path, neighbor]), ALL_TRUE)
        self.assertEqual(test_policy.select_test_modes([path, 'scripts/factory_video_parts.py']),
                         {'video': True, 'media': False, 'full_race': False})
        self.assertEqual(test_policy.select_test_modes([path, 'image/Makefile']),
                         {'video': False, 'media': True, 'full_race': False})


    def test_native_computer_contract_selects_only_its_actual_consumers(self):
        paths = sorted(test_policy.NATIVE_COMPUTER_CONTRACT_INPUTS)
        self.assertEqual(test_policy.select_test_modes(paths), ALL_FALSE)
        for neighbor in ('sources/mister-packages/packages/fabric/fes_fabric_de25_computer_other.yaml',
                         'sources/mister-packages/packages/abi/fes_computer.yaml', 'unknown/new.bin'):
            self.assertEqual(test_policy.select_test_modes([*paths, neighbor]), ALL_TRUE)


    def test_embedded_producer_simulation_does_not_select_extended_builds(self):
        for path in ('sources/misteross/prototypes/embedded_control/producer.py',
                     'sources/misteross/prototypes/embedded_control/embedded_producer_top.sv',
                     'sources/misteross/prototypes/de25_board_control/fes_de25_embedded.sv',
                     'sources/misteross/prototypes/de25_board_control/verify.py',
                     'platform/embedded/fesos/nativefabric/producer_integration_test.go',
                     'platform/embedded/fesos/nativefabric/verify_producer.py'):
            with self.subTest(path=path):
                self.assertEqual(test_policy.select_test_modes([path]), ALL_FALSE)
        self.assertTrue(test_policy.select_test_modes(['sources/misteross/cores/fes-common/rtl/unknown.sv'])['video'])


    def test_embedded_sd_consumers_stay_routine_and_mixed_inputs_keep_extended_checks(self):
        paths = ['sources/mister-packages/packages/fabric/fes_fabric_embedded_mac.yaml',
                 'sources/mister-packages/testdata/oracles/fes-embedded-mac.json',
                 'sources/mister-packages/packages/fabric/fes_fabric_embedded_sd.yaml',
                 'sources/mister-packages/testdata/oracles/fes-embedded-sd.json',
                 'platform/embedded/firmware/nano_sd.c',
                 'platform/embedded/fesos/sdcontrol/session.go',
                 'platform/embedded/fesos/sdhci/sdhci.go',
                 'platform/embedded/nano/cold_profile.py',
                 'platform/embedded/entry/build.py']
        self.assertEqual(test_policy.select_test_modes(paths), ALL_FALSE)
        for path in ('sources/mister-packages/packages/fabric/fes_fabric_embedded_sd_other.yaml',
                     'sources/mister-packages/packages/abi/fes_application.yaml',
                     'unknown/new.bin'):
            self.assertEqual(test_policy.select_test_modes([*paths, path]), ALL_TRUE)
        for path in ('platform/internal/applianceboot/boot.go',
                     'platform/embedded-other/boot.go',
                     'platform/embedded/../internal/applianceboot/boot.go',
                     'image/Makefile'):
            self.assertEqual(test_policy.select_test_modes([*paths, path]),
                             {'video': False, 'media': True, 'full_race': False})
        self.assertEqual(test_policy.select_test_modes([*paths, 'scripts/factory_video_parts.py']),
                         {'video': True, 'media': False, 'full_race': False})


    def test_private_bridge_wire_keeps_its_native_and_firmware_checks(self):
        import affected
        paths = ['sources/mister-packages/packages/fabric/fes_fabric_embedded_bridges.yaml',
                 'sources/mister-packages/testdata/oracles/fes-embedded-bridges.json']
        self.assertEqual(test_policy.select_test_modes(paths), ALL_FALSE)
        plan = affected.plan(paths)
        self.assertTrue(plan['lanes']['parent'])
        self.assertTrue(plan['lanes']['contracts'])
        self.assertTrue(plan['lanes']['fpga'])
        for path in paths:
            self.assertTrue(affected.native_fabric_input(path))
            self.assertTrue(affected.embedded_control_input(path))
        for path in ('sources/mister-packages/packages/fabric/fes_fabric_embedded_bridges_other.yaml',
                     'sources/mister-packages/packages/fabric/fes_fabric_embedded_control.yaml'):
            self.assertEqual(test_policy.select_test_modes([*paths, path]), ALL_TRUE)
        self.assertTrue(test_policy.select_test_modes([*paths, 'scripts/factory_video_parts.py'])['video'])
        self.assertTrue(test_policy.select_test_modes([*paths, 'image/Makefile'])['media'])



class HostCommandTests(unittest.TestCase):
    PACKAGES = ('github.com/fes-system/fes/sources/software/catalog', 'github.com/fes-system/fes/sources/software/fogcast',
                'github.com/fes-system/fes/sources/software/corepackage', 'github.com/fes-system/fes/sources/software/internal/x')

    def test_routine_command_shape_and_race_exclusions(self):
        root, others = [], []
        for command in test_policy.host_test_commands(packages=self.PACKAGES):
            (root if command['cwd'] == 'sources/FogCast' else others).append(command)
        self.assertEqual(root[0]['argv'], ['go', 'test', '-short', '-timeout', '30m',
                                         './fogcast', './corepackage'])
        self.assertEqual(root[0]['label'], 'host artifact functional suites')
        self.assertEqual(root[1]['argv'],
                         [*RACE, 'github.com/fes-system/fes/sources/software/catalog',
                          'github.com/fes-system/fes/sources/software/internal/x'])
        self.assertEqual(root[2]['argv'],
                         [*RACE, '-run', test_policy.HOST_RACE_FOCUS, './fogcast', './corepackage'])
        by_dir = {c['cwd']: c['argv'] for c in others}
        self.assertEqual(by_dir['sources/FogCast/appliance'], [*RACE, './...'])
        expansion = [c['argv'] for c in others if c['cwd'] == 'sources/misteross/expansion']
        self.assertEqual(expansion,
                         [['go', 'test', '-short', '-timeout', '30m', './...'],
                          [*RACE, '-run', test_policy.HOST_RACE_FOCUS, './...']])
        # Functional coverage is partitioned exactly once: the two expensive
        # packages non-race, every other listed package under race.
        covered = ({'github.com/fes-system/fes/sources/software/' + arg.removeprefix('./')
                    for arg in root[0]['argv'][5:]} |
                   set(root[1]['argv'][len(RACE):]))
        self.assertEqual(covered, set(self.PACKAGES))

    def test_shards_partition_commands_and_ordinary_packages_exactly(self):
        packages = (*self.PACKAGES, *(f'github.com/fes-system/fes/sources/software/p{i}' for i in range(7)))
        commands = test_policy.host_test_commands(packages=packages)
        for count in (1, 2, 3, 5):
            shards = [test_policy.shard_host_commands(commands, i, count) for i in range(count)]
            with self.subTest(count=count):
                ordinary = [c for shard in shards for c in shard
                            if c['label'].startswith(test_policy.ORDINARY_RACE_LABEL)]
                raced = [arg for c in ordinary for arg in c['argv'] if arg.startswith('github.com/')]
                expected = next(c for c in commands
                                if c['label'] == test_policy.ORDINARY_RACE_LABEL)['argv'][len(RACE):]
                self.assertEqual(sorted(raced), sorted(expected))
                self.assertTrue(all(c['argv'][:len(RACE)] == RACE for c in ordinary))
                others = [(c['cwd'], c['argv']) for shard in shards for c in shard
                          if not c['label'].startswith(test_policy.ORDINARY_RACE_LABEL)]
                self.assertEqual(sorted(others),
                                 sorted((c['cwd'], c['argv']) for c in commands
                                        if c['label'] != test_policy.ORDINARY_RACE_LABEL))
        full = test_policy.host_test_commands(full=True)
        self.assertEqual([c for i in range(3) for c in test_policy.shard_host_commands(full, i, 3)],
                         full)
        for index, count in ((3, 3), (-1, 3), (0, 0), ('0', 3)):
            with self.subTest(index=index, count=count), self.assertRaises(ValueError):
                test_policy.shard_host_commands(commands, index, count)

    def test_host_runner_shard_flag(self):
        listing = '\n'.join(self.PACKAGES) + '\n'
        with patch.object(host_tests.subprocess, 'check_output', return_value=listing), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(host_tests.main(['--plan-only', '--shard', '2/3']), 0)
        report = json.loads(out.getvalue())
        self.assertEqual(report['shard'], '2/3')
        self.assertEqual(report['commands'], test_policy.shard_host_commands(
            test_policy.host_test_commands(packages=self.PACKAGES), 1, 3))
        for bad in ('0/3', '4/3', 'x', '1/0'):
            with self.subTest(bad=bad), self.assertRaises(SystemExit), \
                    contextlib.redirect_stderr(io.StringIO()):
                host_tests.main(['--plan-only', '--shard', bad])

    def test_full_mode_races_everything_and_mode_must_be_boolean(self):
        commands = test_policy.host_test_commands(full=True)
        self.assertEqual(len(commands), 3)
        for command in commands:
            self.assertEqual(command['argv'], ['go', 'test', '-race', '-timeout', '30m', './...'])
        with self.assertRaises(ValueError):
            test_policy.host_test_commands(full='yes')
        for empty in (None, []):
            with self.subTest(empty=empty), self.assertRaises(ValueError):
                test_policy.host_test_commands(packages=empty)
        # A listing of only the focused packages must not yield a bare `go test`.
        with self.assertRaises(ValueError):
            test_policy.host_test_commands(
                packages=list(test_policy.EXPENSIVE_HOST_PACKAGES))
        with self.assertRaises(ValueError):
            test_policy.host_test_commands(full=True, packages=[])

    def test_sharded_full_mode_partitions_packages_and_spreads_heavy_suites(self):
        heavy = list(test_policy.HEAVY_FULL_RACE_PACKAGES)
        extra = [f'github.com/fes-system/fes/sources/software/p{i}' for i in range(6)]
        # Shuffle heavy packages to the tail to verify they are placed first.
        packages = [*extra, *reversed(heavy)]
        commands = test_policy.host_test_commands(full=True, packages=packages)
        shards = [test_policy.shard_host_commands(commands, i, 3) for i in range(3)]
        seen = []
        heavy_per_shard = []
        for idx, shard in enumerate(shards):
            primary = next(c for c in shard if c['label'].startswith(test_policy.EXHAUSTIVE_RACE_LABEL))
            self.assertEqual(primary['label'], f'{test_policy.EXHAUSTIVE_RACE_LABEL} ({idx + 1}/3)')
            self.assertNotIn('-short', primary['argv'])
            self.assertEqual(primary['argv'][:4], ['go', 'test', '-race', '-timeout'])
            shard_pkgs = primary['argv'][5:]
            seen.extend(shard_pkgs)
            heavy_per_shard.append(sum(1 for pkg in shard_pkgs if pkg in heavy))
        self.assertCountEqual(seen, packages)
        self.assertEqual(sorted(heavy_per_shard), [1, 2, 2])
        others = [(c['cwd'], c['argv']) for shard in shards for c in shard
                  if not c['label'].startswith(test_policy.EXHAUSTIVE_RACE_LABEL)]
        self.assertCountEqual(others, [(c['cwd'], c['argv']) for c in commands
                                       if c['label'] != test_policy.EXHAUSTIVE_RACE_LABEL])

        listing = '\n'.join(packages) + '\n'
        with patch.object(host_tests.subprocess, 'check_output', return_value=listing), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(host_tests.main(['--full', '--plan-only', '--shard', '2/3']), 0)
        report = json.loads(out.getvalue())
        self.assertEqual(report['mode'], 'full')
        self.assertEqual(report['shard'], '2/3')
        self.assertEqual(report['commands'], shards[1])

    def test_race_focus_matches_concurrency_names_only(self):
        pattern = re.compile(test_policy.HOST_RACE_FOCUS)
        for name in ('TestConcurrentTransitionReturnsBusy',
                     'TestCoreMediaLifecycleQueuedLaunchCannotRebindTarget',
                     'TestStoreConcurrentIdenticalImportPublishesOnce'):
            self.assertTrue(pattern.search(name), name)
        for name in ('TestCoreCatalogVideoInstallFeedsOrdinaryPlay',
                     'TestLibraryVideoPreferenceLaunchesExactPartsWithCPUAndMedia'):
            self.assertFalse(pattern.search(name), name)

    def test_runner_go_lists_then_stops_on_failure_with_argv_arrays(self):
        calls = []
        def run(argv, cwd=None, env=None, stdout=None, stderr=None):
            calls.append((argv, cwd, env, stdout, stderr))
            return subprocess.CompletedProcess(argv, 9 if len(calls) == 2 else 0)
        packages = 'github.com/fes-system/fes/sources/software/catalog\ngithub.com/fes-system/fes/sources/software/fogcast\n'
        with patch.object(host_tests.subprocess, 'check_output', return_value=packages), \
                patch.object(host_tests.subprocess, 'run', side_effect=run), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            code = host_tests.main([])
        self.assertEqual(code, 1)
        self.assertEqual(len(calls), 2)
        self.assertTrue(all(isinstance(argv, list) for argv, *_ in calls))
        for _, _, _, stdout, stderr in calls:
            self.assertIs(stdout, sys.stderr)
            self.assertIs(stderr, sys.stderr)
        json.loads(out.getvalue())  # stdout stays a standalone JSON report
        with patch.object(host_tests.subprocess, 'check_output', return_value=packages), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(host_tests.main(['--plan-only']), 0)
        self.assertEqual(json.loads(out.getvalue())['mode'], 'routine')

    def test_runner_sanitizes_cross_vars_before_listing_and_running(self):
        seen = {}
        def listing(argv, cwd=None, env=None, text=None):
            seen['env'] = env
            return ('github.com/fes-system/fes/sources/software/catalog\n'
                    'github.com/fes-system/fes/sources/software/fogcast\n')
        runs = []
        def run(argv, cwd=None, env=None, stdout=None, stderr=None):
            runs.append(env)
            return subprocess.CompletedProcess(argv, 0)
        cross = ('GOOS', 'GOARCH', 'GOARM')
        with patch.dict(os.environ, dict.fromkeys(cross, 'x')), \
                patch.object(host_tests.subprocess, 'check_output', side_effect=listing), \
                patch.object(host_tests.subprocess, 'run', side_effect=run), \
                contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(host_tests.main([]), 0)
        for env in [seen['env'], *runs]:
            self.assertTrue(all(name not in env for name in cross))


def _synthetic(module, name, heavy=False):
    def boom(cls):
        raise AssertionError('heavy class setup ran')
    namespace = {'test_marker': lambda self: None}
    if heavy:
        namespace['setUpClass'] = classmethod(boom)
    cls = type(name, (unittest.TestCase,), namespace)
    cls.__module__ = module
    return cls


def _synthetic_suite():
    suite = unittest.TestSuite()
    loader = unittest.defaultTestLoader
    for cls in (_synthetic('test_factory_video_parts', 'RealProducerEvidenceTests', True),
                _synthetic('test_factory_video_parts', 'VideoIndexTests'),
                _synthetic('test_factory_video_publication', 'FactoryVideoPublicationTests', True),
                _synthetic('test_media_image', 'ContainerImageTests', True),
                _synthetic('test_appliance', 'RealBootstrapTests', True),
                _synthetic('test_appliance_media', 'RealCardTests', True),
                _synthetic('test_recipes', 'RecipeRegistryTest')):
        suite.addTests(loader.loadTestsFromTestCase(cls))
    return suite


class ParentFilterTests(unittest.TestCase):
    def test_de25_card_construction_runs_only_in_the_media_partition(self):
        from tests import test_de25_managed_media as de25

        def select(partition, media=True):
            suite = unittest.defaultTestLoader.loadTestsFromModule(de25)
            return set(parent_tests.filter_suite(suite, media=media,
                                                 partition=partition)[1])

        software, media = select('software'), select('media')
        container = 'tests.test_de25_managed_media.ContainerTests.test_real_fat_ext4_construction_and_refusals'
        self.assertIn(container, media)
        self.assertNotIn(container, software)
        self.assertTrue(any('.RealCardTests.' in name for name in media))
        self.assertTrue(any('.LayoutTests.' in name for name in software))
        self.assertTrue(all('.ContainerTests.' in name or '.RealCardTests.' in name
                            for name in media))
        self.assertEqual(software | media, select('all'))
        self.assertFalse(software & media)
        self.assertEqual(select('all', media=False), software)

    def test_partitions_are_disjoint_and_preserve_the_complete_selected_suite(self):
        for video in (False, True):
            for media in (False, True):
                for modules in (None, {'test_media_image', 'test_recipes'}):
                    with self.subTest(video=video, media=media, modules=modules):
                        def ids(partition):
                            return set(parent_tests.filter_suite(_synthetic_suite(), video=video,
                                media=media, modules=modules, partition=partition)[1])
                        all_ids, software, real_video, real_media = [
                            ids(p) for p in ('all', 'software', 'video', 'media')]
                        self.assertEqual(len(software) + len(real_video) + len(real_media), len(all_ids))
                        self.assertEqual(software | real_video | real_media, all_ids)
                        self.assertEqual(bool(real_media), media)
                        self.assertEqual(bool(real_video), video and modules is None)
                modes = {'video': video, 'media': media}
                self.assertEqual(parent_tests.parent_partitions(modes),
                                 ['software'] + ['video'] * video + ['media'] * media)
        with self.assertRaises(ValueError): parent_tests.parent_partitions({'video': 'false', 'media': False})
        with self.assertRaises(ValueError): parent_tests.filter_suite(_synthetic_suite(), partition='unknown')

    def test_software_partition_does_not_require_or_execute_media_setup(self):
        class SoftwareTests(unittest.TestCase):
            def test_marker(self): pass
        for partition, expected in (('software', 0), ('media', 2)):
            suite = unittest.TestSuite([SoftwareTests('test_marker')])
            with patch.object(parent_tests.unittest.defaultTestLoader, 'discover', return_value=suite), \
                    patch.object(parent_tests, 'docker_available', return_value=False) as docker, \
                    contextlib.redirect_stdout(io.StringIO()) as out:
                result = parent_tests.main(['--video', 'false', '--media', 'true', '--partition', partition])
            self.assertEqual(result, expected)
            self.assertEqual(json.loads(out.getvalue())['partition'], partition)
            self.assertEqual(docker.call_count, int(partition == 'media'))
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            parent_tests.main(['--media', 'false', '--partition', 'media', '--plan-only'])

    def test_real_discovery_has_identical_coverage_across_partitions(self):
        script = str(ROOT / 'scripts/parent_tests.py')
        for media in (False, True):
            reports = {}
            for partition in ('all', *parent_tests.parent_partitions({'video': True, 'media': media})):
                result = subprocess.run([sys.executable, script, '--plan-only', '--video', 'true',
                    '--media', str(media).lower(), '--partition', partition],
                    capture_output=True, text=True, check=True)
                reports[partition] = set(json.loads(result.stdout)['selected'])
            combined = reports.pop('all')
            self.assertEqual(set().union(*reports.values()), combined)
            self.assertEqual(sum(map(len, reports.values())), len(combined))
            self.assertTrue(all(reports.values()))

    def test_fast_modes_omit_heavy_classes_before_any_setup(self):
        suite, selected, omitted = parent_tests.filter_suite(
            _synthetic_suite(), video=False, media=False)
        result = unittest.TestResult()
        suite.run(result)
        self.assertTrue(result.wasSuccessful(), result.errors)
        self.assertEqual(len(omitted), 5)
        self.assertTrue(all('VideoIndexTests' in i or 'RecipeRegistryTest' in i
                            for i in selected))

    def test_video_and_media_modes_restore_their_classes_independently(self):
        _, selected, omitted = parent_tests.filter_suite(
            _synthetic_suite(), video=True, media=False)
        self.assertEqual(len(omitted), 3)
        self.assertTrue(all('test_media_image' in i or 'test_appliance' in i
                            for i in omitted))
        _, _, omitted = parent_tests.filter_suite(_synthetic_suite(), video=False, media=True)
        self.assertEqual(len(omitted), 2)
        self.assertTrue(all('test_factory_video' in i for i in omitted))
        _, selected, omitted = parent_tests.filter_suite(_synthetic_suite())
        self.assertEqual(omitted, [])
        self.assertEqual(len(selected), 7)

    def test_qualified_modules_filter_and_failed_imports_survive(self):
        suite = unittest.TestSuite()
        qualified = _synthetic('tests.test_media_image', 'ContainerImageTests', True)
        suite.addTests(unittest.defaultTestLoader.loadTestsFromTestCase(qualified))
        suite.addTest(unittest.loader._FailedTest('broken', ImportError('boom')))
        _, selected, omitted = parent_tests.filter_suite(suite, media=False)
        self.assertEqual(len(omitted), 1)
        self.assertIn('ContainerImageTests', omitted[0])
        self.assertTrue(any('_FailedTest' in i for i in selected))

    def test_main_report_stdout_stays_json_when_tests_print(self):
        class ChattyTests(unittest.TestCase):
            def test_marker(self):
                print('incidental stdout from a test case')
        suite = unittest.TestSuite([ChattyTests('test_marker')])
        with patch.object(parent_tests.unittest.defaultTestLoader,
                          'discover', return_value=suite), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            code = parent_tests.main(['--video', 'false', '--media', 'false'])
        self.assertEqual(code, 0)
        self.assertEqual(json.loads(out.getvalue())['status'], 'passed')

    def test_publication_dependencies_select_video_and_restore_suite(self):
        # The publication suite executes snapshot, candidate_arguments and the
        # isolated ID validators through real imports; each implementation file
        # must classify as video-relevant so its edits restore these classes.
        helpers = (publication.core_catalog.snapshot,
                   publication.core_dev_accept.snapshot,
                   publication.core_dev_accept.isolated._require_core_id,
                   publication.core_dev_accept.isolated._require_package_id)
        for helper in helpers:
            path = Path(inspect.getsourcefile(helper)).resolve()
            rel = path.relative_to(ROOT).as_posix()
            with self.subTest(helper=helper.__name__, path=rel):
                self.assertEqual(test_policy.select_test_modes([rel]),
                                 {'video': True, 'media': False, 'full_race': False})
        modes = test_policy.select_test_modes(
            [Path(inspect.getsourcefile(helper)).resolve()
             .relative_to(ROOT).as_posix() for helper in helpers])
        loader = unittest.defaultTestLoader
        suite = unittest.TestSuite()
        for cls in (publication.FactoryVideoPublicationTests,
                    publication.RasterFactoryVideoPublicationTests):
            suite.addTests(loader.loadTestsFromTestCase(cls))
        filtered, selected, omitted = parent_tests.filter_suite(
            suite, video=modes['video'], media=modes['media'])
        self.assertEqual(omitted, [])
        for name in ('FactoryVideoPublicationTests',
                     'RasterFactoryVideoPublicationTests'):
            self.assertTrue(any(name in i for i in selected), name)
        # With the modes off every publication test stays omitted; the real
        # classes are loaded but never reach setUpClass here.
        _, selected, omitted = parent_tests.filter_suite(
            suite, video=False, media=False)
        self.assertEqual(selected, [])
        self.assertTrue(omitted)

    def test_real_plan_only_reports_known_heavy_omissions(self):
        script = str(ROOT / 'scripts/parent_tests.py')
        routine = subprocess.run(
            [sys.executable, script, '--video', 'false', '--media', 'false', '--plan-only'],
            capture_output=True, text=True)
        self.assertEqual(routine.returncode, 0, routine.stderr)
        report = json.loads(routine.stdout)
        heavy = {module + '.' + name
                 for module, name in parent_tests.VIDEO_CLASSES | parent_tests.MEDIA_CLASSES}
        self.assertEqual({i.rsplit('.', 1)[0] for i in report['omitted']}, heavy)
        self.assertTrue(report['selected'])
        full = subprocess.run([sys.executable, script, '--plan-only'],
                              capture_output=True, text=True)
        self.assertEqual(full.returncode, 0, full.stderr)
        self.assertEqual(json.loads(full.stdout)['omitted'], [])


if __name__ == '__main__':
    unittest.main()
