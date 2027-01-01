"""Sanitized retirement models use active controllers and injected hardware."""
import json
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import re
import unittest
import sys

ROOT = Path(__file__).resolve().parents[1]
FW = ROOT / "platform/embedded/firmware"
FIXTURE = FW / "tests/sdm_retire"


class SourceRetirementTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        cls.output = Path(cls.tmp.name)
        from test_nano_sdm_input_profile import profile as input_profile, mode as input_mode
        selected_header = input_mode.header(input_profile())
        (cls.output / "reader_bound_profile.h").write_text(''.join(
            row + '\n' for row in selected_header.splitlines()
            if row.startswith(("#define FES_NANO_RETAINED_READER_ROUTE ", "#define FES_NANO_READER_ROUTE_SHA "))))
        sys.path.insert(0, str(ROOT / "platform/embedded/nano"))
        import usb_readiness
        project = cls.output / "project"
        handoff = project / "board/hps/project/output_files/hps_bootloader_handoff.bin"
        handoff.parent.mkdir(parents=True)
        data = (ROOT / "tests/fixtures/nano-usb-board/hps_bootloader_handoff.bin").read_bytes()
        handoff.write_bytes(data)
        (project / "board/hps/build.json").write_text(json.dumps({"generated_handoff_and_sdc_sha256": {
            "output_files/hps_bootloader_handoff.bin": hashlib.sha256(data).hexdigest()}}))
        (cls.output / "usb_board_policy.h").write_text(usb_readiness.header(project, {"hps_io_hash": "d" * 64}))
        # The input-enabled vendor export installs this selected pair under
        # the vendor's generic setup names. Keep arm-only sources independent.
        for suffix in ("c", "h"):
            shutil.copyfile(FW / ("sdm_input_probe_setup." + suffix), cls.output / ("probe_setup." + suffix))
        shutil.copyfile(FW / "nano_sdm_source_platform.inc", cls.output / "nano_sdm_source_platform.inc")
        import importlib.util
        spec=importlib.util.spec_from_file_location('fes_recovery_extract',FW/'verify.py')
        extractor=importlib.util.module_from_spec(spec);spec.loader.exec_module(extractor)
        platform=(FW/'nano_bridge_platform.inc').read_text()
        (cls.output/'held_reset_body.inc').write_text(''.join(extractor.function(platform,name) for name in (
            'fes_nano_bridge_platform_lock','fes_nano_bridge_platform_unlock',
            'fes_nano_bridge_platform_invalidate_held','fes_nano_bridge_platform_invalidate',
            'fes_nano_reset_binding','fes_nano_bridge_platform_cold_reset_held')))
        # Compile the real readiness caller, not only configuration_after's
        # completion callback: that was the missing boundary in format 12.
        source = (FW / "nano_cold_platform.c").read_text()
        for signature, filename in (("static int spectrum48_held_return(const struct fes_nano_bridges *b,uint64_t *generation)", "spectrum48_return_test.inc"),
                                    ("int fes_nano_platform_window_rearm(uint64_t owner,uint64_t generation)", "window_rearm_test.inc"),
                                    ("static int configuration_return_generation(uint64_t owner,uint64_t generation)", "configuration_return_test.inc"),
                                    ("static int identity_configured(void *context)", "identity_configured_test.inc"),
                                    ("static int window_gate(void)", "window_gate_test.inc"),
                                    ("int fes_nano_platform_window_return(uint64_t *generation)", "window_return_test.inc"),
                                    ("static int window_sd_return(void *context,const struct fes_nano_bridges *b,uint64_t *generation)", "window_sd_return_test.inc")):
            start = source.index(signature)
            at = source.index("{", start)
            depth, end = 1, at + 1
            while depth:
                depth += (source[end] == "{") - (source[end] == "}")
                end += 1
            (cls.output / filename).write_text(source[start:end])

        source = (FW / "sdm_input_vendor_service.c").read_text()
        start = source.index("int fes_nano_sdm_vendor_source_idle(")
        at = source.index("{", start)
        depth, end = 1, at + 1
        while depth:
            depth += (source[end] == "{") - (source[end] == "}")
            end += 1
        (cls.output / "vendor_source_idle_test.inc").write_text(source[start:end])

        # The combined lifecycle uses the production activation, master-stop,
        # window and bridge-target callbacks, with only device I/O injected.
        source = (FW / "nano_cold_platform.c").read_text()
        functions = (
            ('static int fabric_reset_ok(', None),
            ('static int fabric_owns(', None), ('static int fabric_read(', None),
            ('static int fabric_write(', None), ('static int probe_read(', None),
            ('static int probe_write(', None), ('static int spectrum_scanout_owns(',None),
            ('static int spectrum_scanout_read(',None), ('static int spectrum_scanout_write(',None),
            ('static int pr_scanout_owns(',None), ('static int pr_scanout_read(',None),
            ('static int pr_scanout_write(',None),
            ('int fes_nano_platform_spectrum48_ready(',None), ('static void fabric_wait(', None),
            ('static int master_failure(', None),
            ('static int cold_master_quiesce(', 'production_master_quiesce'),
            ('static int cold_producer_sample(', 'production_producer_sample'),
            ('static struct fes_nano_fabric_stop new_fabric_stop(', None),
            ('int fes_nano_platform_window_prepare(', None),
            ('int fes_nano_platform_ddr_target(', None),
            ('int fes_nano_platform_coherent_target(', None),
            ('int fes_nano_platform_control_target(', None),
            ('int fes_nano_platform_configuration_diagnostic_ready(', None),
            ('static int configuration_complete(', 'production_configuration_complete'))
        parts = []
        for signature, rename in functions:
            name = signature.split()[-1].split('(')[0]
            match = re.search(re.escape(signature)+r'[^;{}]*\{', source)
            if match is None:
                raise ValueError('missing platform callback '+signature)
            start, at = match.start(), match.end()-1
            depth, end = 1, at+1
            while depth:
                depth += (source[end] == '{') - (source[end] == '}')
                end += 1
            text = source[start:end]
            if rename:
                text = text.replace(name+'(', rename+'(', 1)
            if "spectrum" in name:
                text = "#if defined(FES_NANO_SPECTRUM48) && FES_NANO_SPECTRUM48\n"+text+"\n#endif"
            if "pr_scanout" in name:
                text = "#if defined(FES_NANO_PR_SHELL) && FES_NANO_PR_SHELL\n"+text+"\n#endif"
            parts.append(text)
        (cls.output/'lifecycle_platform_test.inc').write_text('\n'.join(parts))


    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def build_model(self, name, joined=False, pr_shell=False, mister_shell=False):
        binary = self.output / (name + ('_pr_shell' if pr_shell else '') + ('_mister_shell' if mister_shell else ''))
        sources = [FIXTURE / (name + ".c"), FW / "source_retire.c", FW / "command_queue.c", FW / "input_tables.c"]
        if name in ("warm_probe_test", "setup_validation_test", "setup_batch_cost_test", "setup_preparation_budget_test", "setup_publication_test"):
            sources += [self.output / "probe_setup.c"]
        if name == "setup_word_cost_test":
            measured = self.output / "expected_words_probe.c"
            measured.write_text('#define nano_sdm_input_words fixture_nano_sdm_input_words\n'
                                '#include "probe_setup.c"\n')
            sources += [measured]
        if name == "retained_window_gate_test":
            sources += [FW / "nano_smmu.c", FW / "nano_sdm_reader.c"]
        if joined:
            setup = self.output / "probe_setup.c"
            if name == 'lifecycle_prepare_cost_test':
                setup = self.output / 'private_compare_probe.c'
                setup.write_text('#include <stddef.h>\n'
                                 'int fixture_private_memcmp(const void *,const void *,size_t);\n'
                                 'void *fixture_private_copy(void *,const void *,size_t);\n'
                                 '#define memcmp fixture_private_memcmp\n'
                                 '#define __builtin_memcpy fixture_private_copy\n'
                                 '#include "probe_setup.c"\n')
            sources += [setup, FW / "input_transfer.c", FW / "nano_smmu.c", FW / "nano_sdm_reader.c"]
            sources += [FW / (n + ".c") for n in ("nano_cold", "nano_hps_io", "nano_bridges", "nano_boot", "nano_sd", "nano_sd_platform", "nano_usb_platform", "nano_usb_board", "nano_mac", "nano_usb_service", "nano_usb_composition", "nano_configuration")]
        if name in ('mac_menu_test', 'mac_c64_test', 'mac_standard_test', 'mac_coexist_test', 'lifecycle_rpc', 'lifecycle_prepare_cost_test', 'final_proof_cost_test', 'final_usb_cost_test'):
            sources += [FW/(n+'.c') for n in ('nano_program','nano_identity','nano_bridge_sip','nano_fabric_stop','nano_probe_stop')]
        command = [shutil.which("cc") or "cc", "-std=c11", "-O1", "-g", "-Wall", "-Wextra", "-Werror",
                   "-Wno-misleading-indentation", "-Wno-unused-function", "-Wno-unused-variable", "-Wno-sign-compare",
                   "-fsanitize=address,undefined", "-fno-sanitize-recover=all", "-DFES_NANO_RETIRE_BATCHED_OBSERVE=1"]
        if joined:
            command += ["-DFES_NANO_RETIRE_TIMING=1", "-DFES_NANO_RETIRE_QUEUE_OBSERVE=1", "-DFES_NANO_SDM_RETIRE_SOURCE=1"]
        if name == 'mac_c64_test':
            command += ['-DFES_NANO_MAC_C64_SCOPE_SUPPLIER=1']
        if name == 'mac_standard_test':
            command += ['-DFES_NANO_SHARED_CORE_SHELL=1', '-DFES_NANO_MAC_STANDARD_SCOPE_TEST=1']
            if pr_shell:
                command += ['-DFES_NANO_PR_SHELL=1']
            if mister_shell:
                command += ['-DFES_NANO_MAC_MISTER_SHELL_TEST=1']
        if name in ('mac_menu_test', 'mac_c64_test', 'mac_standard_test'):
            command += ["-DFES_NANO_MAC_MENU_SUPPLIER=1", "-DFES_NANO_MAC_PHY_TEST",
                        "-DFES_NANO_MAC_CHANNEL_TEST", "-DFES_NANO_MAC_JOINED_TEST"]
            sources += [FW/n for n in ("nano_mac_phy.c", "nano_mac_channel.c")]
            sources += [FW/"tests"/n for n in ("nano_mac_phy_test.c", "nano_mac_channel_test.c")]
        command += ["-I" + str(p) for p in (self.output, FW, FW / "tests")]
        if not binary.exists():
            compiled = subprocess.run(command + [str(p) for p in sources] + (["-lcrypto"] if name in ("mac_menu_test", "mac_c64_test", "mac_standard_test") else []) + ["-o", str(binary)], timeout=90, capture_output=True, text=True)
            self.assertEqual(compiled.returncode, 0, compiled.stderr)
        return binary

    def run_model(self, name, joined=False, arguments=(), pr_shell=False, mister_shell=False):
        binary = self.build_model(name, joined, pr_shell=pr_shell, mister_shell=mister_shell)
        result = subprocess.run([str(binary), *map(str, arguments)], timeout=180, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        report = json.loads(result.stdout.splitlines()[-1])
        if name == "queue_wire_test":
            sys.path.insert(0, str(ROOT / "platform/embedded/nano/sdm_trace"))
            from queue_observation import parse_queue
            line = next(v for v in result.stdout.splitlines() if v.startswith("FES_NANO_RETIRE_QUEUE "))
            queue = parse_queue(line.encode())
            self.assertEqual((queue["stage"], queue["consumer"], queue["consumer_phase"], queue["consumer_stage"]), (10, 12, 6, 10))
            self.assertEqual((queue["slots"], queue["published"], queue["failed"], queue["error"]), (6, 1, 0, 0))
            self.assertEqual((queue["retained"], queue["reuse"], queue["activated"]), (1, 0, 0))
            self.assertGreater(queue["samples"], 0)
        expected = "passed-startup-then-owned-full-transfer" if name == "joined_test" else "passed"
        self.assertEqual(report["status"], expected)
        self.assertFalse(report["hardware_actions"])
        return report

    def test_menu_supplier_joins_real_channel_phy_and_source_return(self):
        report = self.run_model("mac_menu_test", joined=True)
        self.assertEqual(report["grants"], 3)
        self.assertGreaterEqual(report["faults"], 3)

    def test_scoped_c64_uses_distinct_fetch_and_physical_retirement(self):
        report = self.run_model("mac_c64_test", joined=True)
        self.assertEqual((report["grants"], report["faults"]), (4, 8))

    def test_scoped_standard_core_keeps_ethernet_without_c64_supplier_or_fetch_latches(self):
        report = self.run_model("mac_standard_test", joined=True)
        self.assertEqual((report["grants"], report["faults"]), (4, 6))

    def test_scoped_standard_core_with_pr_shell_releases_f2sdram_and_sid13(self):
        report = self.run_model("mac_standard_test", joined=True, pr_shell=True)
        self.assertEqual((report["grants"], report["faults"]), (4, 6))

    def test_scoped_mister_shell_with_pr_shell_releases_f2sdram_and_sid13(self):
        report = self.run_model("mac_standard_test", joined=True, pr_shell=True, mister_shell=True)
        self.assertEqual((report["grants"], report["faults"]), (4, 6))

    def test_actual_menu_release_and_close_wrap_private_mac_queue(self):
        report = self.run_model("mac_coexist_test", joined=True)
        self.assertEqual(report["commands"], 16)
        self.assertGreaterEqual(report["faults"], 8)

    def test_inactive_mac_table_switch_restores_original_sdm_domain(self):
        report = self.run_model("mac_table_trial_test", joined=True)
        self.assertEqual((report["round_trips"], report["faults"]), (13, 6))

    def test_mac_handoff_rechecks_the_retained_sdm_domain(self):
        report = self.run_model("mac_handoff_test", joined=True)
        self.assertEqual((report["generations"], report["negative_cases"]), (12, 22))

    def test_repeated_queue_generations_wrap_and_pin_callback_ownership(self):
        report = self.run_model("queue_generation_test")
        self.assertEqual(report["completed_generations"], 384)
        self.assertGreater(report["wraps"], 0)

    def test_retirement_uses_live_setup_cursor_across_generations(self):
        report = self.run_model("retire_generation_test")
        self.assertEqual(report["completed_generations"], 256)
        self.assertGreater(report["wraps"], 0)
        self.assertEqual(report["negative_cases"], 146)

    def test_entropy_reply_belongs_to_one_completed_menu_transaction(self):
        report = self.run_model("entropy_header_test", joined=True)
        self.assertEqual(report["cases"], 9)

    def test_real_source_release_supplier_requires_returned_owned_source(self):
        report = self.run_model("source_release_test", joined=True)
        self.assertEqual(report["cases"], 66)
        self.assertTrue(report["actual_source_release_supplier"])

    def test_native_retained_menu_and_computer_call_actual_source_supplier(self):
        binary = self.build_model("lifecycle_rpc", joined=True)
        env = dict(os.environ, GOWORK="off", FES_NANO_LIFECYCLE_RPC=str(binary))
        result = subprocess.run(["go", "test", "./nativefabric", "-run", "^TestSecureLifecycle", "-count=1", "-timeout=120s", "-v"],
                                cwd=ROOT / "platform/embedded/fesos", env=env,
                                capture_output=True, text=True, timeout=150)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        print(result.stdout, end="")

    def test_second_warm_preparation_private_snapshot_cost(self):
        binary = self.build_model('lifecycle_prepare_cost_test', joined=True)
        wire = '\n'.join((
            'configure 11 4 1 1708032 1048512 0 '+ 'ab'*48,
            'release 11 10 0',
            'configure 11 10 2 1654784 1048512 8192 '+ 'cd'*48,
            'release 11 15 0',
            'configure 11 15 1 1708032 1048512 0 '+ 'ab'*48))+'\n'
        rows = []
        # Model residual work plus comparison loads, not measured attribution.
        # The retained byte-wise control expires after read155/offset0x90,
        # matching the physical boundary with command completion already seen.
        for cost, prior in ((0, 0), (80, 3263700), (80, 4000000)):
            result = subprocess.run([str(binary), str(cost), '15', str(prior)],
                                    input=wire, capture_output=True, text=True, timeout=120)
            self.assertEqual(result.returncode, 0, result.stderr)
            row = json.loads(result.stdout.splitlines()[-1]); rows.append(row)
            self.assertFalse(row['hardware_actions'])
        self.assertEqual((rows[0]['result'], rows[1]['result']), (0, 0))
        self.assertEqual(rows[0]['reads'], rows[1]['reads'])
        self.assertGreater(rows[1]['wide_loads'], 0)
        self.assertLess(rows[1]['preparation_us'], 4000000)
        self.assertEqual((rows[2]['result'], rows[2]['error'], rows[2]['prepared']), (2, -110, 0))
        self.private_comparison_cost = rows

    def test_private_snapshot_equality_checks_alignment_tails_and_every_byte(self):
        report = self.run_model('snapshot_compare_test')
        self.assertGreater(report['cases'], 100000)

    def test_source_clock_identifies_each_rejection_without_extra_observation(self):
        self.assertEqual(self.run_model('source_clock_test', joined=True)['cases'], 13)

    def test_final_input_proof_cost_and_late_ownership_failures(self):
        binary = self.build_model('final_proof_cost_test', joined=True)
        wire = '\n'.join((
            'configure 11 4 1 1708032 1048512 0 '+ 'ab'*48,
            'release 11 10 0',
            'configure 11 10 2 1654784 1048512 8192 '+ 'cd'*48,
            'release 11 15 0',
            'configure 11 15 1 1708032 1048512 0 '+ 'ab'*48))+'\n'
        def run(cost, initial=19626142, fault=0):
            result = subprocess.run([str(binary), str(cost), str(initial), str(fault)],
                                    input=wire, capture_output=True, text=True, timeout=60)
            self.assertEqual(result.returncode, 0, result.stderr)
            return json.loads(result.stdout.splitlines()[-1])
        normal, calibrated = run(0), run(12)
        self.assertEqual((normal['result'], calibrated['result']), (0, 0))
        self.assertEqual((normal['loads'], normal['reads'], normal['counters']),
                         (calibrated['loads'], calibrated['reads'], calibrated['counters']))
        self.assertEqual(normal['loads'], 0)
        expired = run(0, 25000000)
        self.assertEqual((expired['result'], expired['scope_reason'], expired['clock_reason'], expired['retired']),
                         (2, 31, 7, 0))
        self.assertGreaterEqual(expired['clock_observed']-expired['clock_start'], 25000000)

    def test_final_validation_includes_actual_usb_containment_cost(self):
        binary = self.build_model('final_usb_cost_test', joined=True)
        wire = '\n'.join((
            'configure 11 4 1 1708032 1048512 0 '+ 'ab'*48,
            'release 11 10 0',
            'configure 11 10 2 1654784 1048512 8192 '+ 'cd'*48,
            'release 11 15 0',
            'configure 11 15 1 1708032 1048512 0 '+ 'ab'*48))+'\n'
        def run(ns=0, prior=0, fault=0):
            p = subprocess.run([str(binary), str(ns), str(prior), str(fault)],
                               input=wire, text=True, capture_output=True, timeout=60)
            self.assertEqual(p.returncode, 0, p.stderr)
            return json.loads(p.stdout.splitlines()[-1])
        normal, bounded = run(), run(2000, 16300000)
        self.assertEqual((normal['result'], bounded['result']), (0, 0))
        self.assertEqual((bounded['retired'], bounded['continued']), (1, 1))
        for key in ('physical_reads', 'cold_reads', 'final_loads', 'probe_reads', 'probe_barriers'):
            self.assertEqual(normal[key], bounded[key], key)
        self.assertEqual(normal['final_loads'], 0)
        self.assertLess(normal['final_barriers'], 130000)
        self.assertLess(bounded['source_elapsed_us'], 25000000)
        # The former 20-second rejection is now within the declared policy.
        former = run(2000, 18000000)
        self.assertEqual((former['result'], former['retired'], former['continued']), (0, 1, 1))
        self.assertGreater(former['source_elapsed_us'], 18000000)
        self.assertLess(former['source_elapsed_us'], 25000000)
        for ns, prior in ((0, 25000000), (2000, 25000000)):
            row = run(ns, prior)
            self.assertEqual((row['result'], row['clock_reason'], row['retired']), (2, 7, 0))

    def test_terminal_cold_recovery_uses_live_revoked_scope(self):
        report=self.run_model('terminal_recovery_test',joined=True)
        self.assertEqual(report['cases'],33)
        self.assertTrue(report['actual_terminal_supplier'])

    def test_terminal_warm_recovery_preserves_previous_source(self):
        report=self.run_model('terminal_warm_recovery_test',joined=True)
        self.assertEqual(report['cases'],2)
        self.assertTrue(report['actual_warm_terminal_supplier'])

    def test_real_service_and_supplier_rearm_between_menu_and_computer(self):
        report = self.run_model("warm_service_test", joined=True)
        self.assertEqual(report["completed_generations"], 12)
        self.assertEqual(report["negative_cases"], 40)
        self.assertEqual(report["shared_spectrum_transfers"], 1)

    def test_start_negotiation_rejects_foreign_and_late_data_headers(self):
        report = self.run_model("start_header_test", joined=True)
        self.assertEqual(report["cases"], 9)

    def test_setup_failure_reports_retained_cause_without_live_callbacks(self):
        report = self.run_model("setup_failure_test", joined=True)
        self.assertEqual(report["cases"], 8)
        self.assertEqual(report["eight_write_failures"], 3)
        self.assertTrue(report["callbacks_poisoned"])

    def test_warm_expected_table_generation_uses_bounded_chunks_and_keeps_parent_deadline(self):
        rows = {cost: self.run_model("setup_word_cost_test", arguments=(cost,))
                for cost in (0, 80, 140, 256, 1024, 4096, 32768)}
        for cost in (0, 80, 140, 256, 1024, 4096):
            row = rows[cost]
            self.assertEqual((row["prepared"], row["error"], row["calls"], row["words"], row["largest"]),
                             (1, 0, 160, 5120, 32))
            self.assertTrue(row["previous_unchanged"])
            self.assertLessEqual(row["elapsed_us"], 4000000)
        self.assertEqual((rows[32768]["prepared"], rows[32768]["error"], rows[32768]["register_writes"]),
                         (0, -110, 0))
        self.expected_word_cost_observations = rows

    def test_measured_scale_preparation_has_room_but_prior_work_and_io_expiry_still_stop(self):
        report = self.run_model("setup_preparation_budget_test")
        self.assertEqual(report["cases"], 8)
        self.assertGreater(report["slowest_prepared_us"], 1000000)
        self.assertLessEqual(report["slowest_prepared_us"], 4000000)

    def test_private_table_batches_cover_all_words_with_finite_cold_and_warm_cost(self):
        report = self.run_model("setup_batch_cost_test")
        self.assertEqual(report["cases"], 4)
        self.assertEqual(report["max_words"], 128)

    def test_preparation_completion_and_final_checks_keep_separate_finite_bounds(self):
        report = self.run_model("setup_validation_test")
        self.assertEqual(report["cases"], 43)

    def test_preparation_publication_timestamp_and_completion_boundaries(self):
        report = self.run_model("preparation_queue_publication_test")
        self.assertEqual(report["cases"], 36)

    def test_preparation_staging_and_consumption_keep_distinct_original_bounds(self):
        result = self.run_model("setup_publication_test")
        self.assertEqual(result["cases"], 16)

    def test_warm_probe_reuses_owned_queue_without_clearing_abort(self):
        report = self.run_model("warm_probe_test")
        self.assertEqual(report["completed_generations"], 64)

    def test_retained_continuation_requires_live_retired_state(self):
        self.run_model("continue_test")

    def test_sealed_secure_reader_handoff_and_live_failures(self):
        self.run_model("reader_route_test", joined=True)

    def test_reader_gate_stays_closed_after_retained_source_abort(self):
        self.run_model("retained_window_gate_test")

    def test_retained_configuration_control_reply_and_native_readiness(self):
        self.run_model("control_return_test", joined=True)

    def test_native_configuration_checks_still_gate_continuation(self):
        self.run_model("continue_return_test", joined=True)

    def test_portable_failures(self):
        self.run_model("retire_test")

    def test_fresh_prewrite_gates(self):
        self.run_model("write_gate_test")

    def test_joined_launch_retirement_failures(self):
        self.run_model("joined_test", joined=True)

    def test_counter_boundaries(self):
        self.run_model("joined_boundary_test", joined=True)

    def test_command_snapshot_callback_faults(self):
        self.run_model("command_snapshot_test")

    def test_command_progress_callback_and_pointer_failures(self):
        self.run_model("command_progress_test")

    def test_retirement_poll_supplier_faults(self):
        self.run_model("retire_progress_faults")

    def test_transition_batches_reject_faults_before_the_next_write(self):
        report = self.run_model("transition_batch_test")
        self.assertEqual(report["cases"], 884)
        self.assertEqual((report["phases"], report["read_positions"], report["fault_modes"]), (4, 22, 10))

    def test_raw_observations_survive_rejected_guards_without_authority(self):
        self.run_model("retire_observation_test")

    def test_actual_finish_queue_wire_record(self):
        self.run_model("queue_wire_test", joined=True)

    def test_command_completion_and_final_validation_policies(self):
        self.run_model("command_validation_test")

    def test_retirement_staging_publication_completion_and_final_budgets(self):
        result = self.run_model("command_publication_test")
        self.assertEqual(result["cases"], 42)

    def test_joined_retirement_publication_cost_and_expiry(self):
        rows = {}
        for cost in (0, 128, 224, 256, 288, 320, 384, 1000):
            rows[cost] = self.run_model("retire_publication_cost_test", joined=True, arguments=(cost, 0))
        for cost in (0, 128, 224, 256, 288):
            self.assertEqual((rows[cost]["retired"], rows[cost]["continued"],
                              rows[cost]["failed"], rows[cost]["first_error"]), (1, 1, 0, 0))
        clocks = {cost: self.run_model("retire_publication_cost_test", joined=True, arguments=(0, cost))
                  for cost in (1000, 100000)}
        self.assertTrue(clocks[1000]["continued"])
        self.assertFalse(clocks[100000]["continued"])
        self.publication_cost_observations = dict(read_cost_cases=rows, clock_cost_cases=clocks)

    def test_callback_substitution_stops_before_next_operation(self):
        self.run_model("command_callback_test")

    def test_retirement_keeps_its_original_enclosing_deadline(self):
        for delay in (0, 105704, 1000001, 4000001):
            result = self.run_model("retire_validation_delay_test", arguments=(delay,))
            self.assertEqual(bool(result["retired"]), delay < 4000000)
            self.assertEqual(result["writes"], 5 if delay < 4000000 else 4)
            self.assertEqual(result["first_error"], 0 if delay < 4000000 else -110)

    def test_command_snapshot_cost_and_unchanged_deadlines(self):
        baseline = json.loads((ROOT / "tests/fixtures/nano-sdm-input/retirement-cost-v6.json").read_text())
        snapshot_baseline = json.loads((ROOT / "tests/fixtures/nano-sdm-input/retirement-cost-v7.json").read_text())
        guard_baseline = json.loads((ROOT / "tests/fixtures/nano-sdm-input/retirement-cost-v8.json").read_text())
        rows = {}
        for cost in (0, 1, 2, 4, 8, 16, 32, 64, 72, 80, 96, 112, 128, 256, 1000):
            rows[cost] = self.run_model("retire_cost_test", joined=True, arguments=(cost, 0))
        zero = rows[0]
        self.assertTrue(zero["retired"])
        self.assertEqual(zero["writes"], 5)
        self.assertEqual(sum(r[2] for r in zero["phase_counts"]), 0)
        self.assertLess(zero["phase_counts"][4][0], baseline["phase_counts"][4][0])
        self.assertLess(zero["phase_counts"][4][0], snapshot_baseline["phase_counts"][4][0])
        self.assertLess(zero["phase_counts"][4][5], snapshot_baseline["phase_counts"][4][5])
        self.assertLess(zero["phase_counts"][4][0], guard_baseline["phase_counts"][4][0])
        self.assertLess(zero["phase_counts"][4][5], guard_baseline["phase_counts"][4][5])
        self.assertEqual(zero["phase_counts"][6][2], 0)
        for phase in (0, 1, 2, 3, 5):
            current, previous = zero["phase_counts"][phase], guard_baseline["phase_counts"][phase]
            self.assertEqual(current[3], previous[3])
            self.assertLessEqual(current[0], previous[0])
            self.assertLessEqual(current[5], previous[5])
        self.assertFalse(baseline["eight_us_read_cost_retired"])
        self.assertTrue(rows[8]["retired"])
        finite_clock = self.run_model("retire_cost_test", joined=True, arguments=(0, 1000))
        self.assertTrue(finite_clock["retired"])
        slow_clock = self.run_model("retire_cost_test", joined=True, arguments=(0, 100000))
        self.assertFalse(slow_clock["retired"])
        self.cost_observations = {"read_cost_cases": rows, "slow_clock": slow_clock}

    def test_pr_shell_unit_harness(self):
        binary = self.output / "pr_shell_test"
        sources = [FIXTURE / "pr_shell_test.c", FW / "nano_program.c", FW / "nano_fabric_stop.c", FW / "nano_probe_stop.c"]
        command = [
            shutil.which("cc") or "cc", "-std=c11", "-O1", "-g", "-Wall", "-Wextra", "-Werror",
            "-Wno-unused-function", "-Wno-unused-variable", "-Wno-sign-compare",
            "-fsanitize=address,undefined", "-fno-sanitize-recover=all",
            "-DFES_NANO_PR_SHELL=1",
            "-I" + str(FW), "-I" + str(FW / "tests"),
            *[str(p) for p in sources], "-o", str(binary),
        ]
        compiled = subprocess.run(command, timeout=90, capture_output=True, text=True)
        self.assertEqual(compiled.returncode, 0, compiled.stderr)
        result = subprocess.run([str(binary)], timeout=60, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("PASS pr_shell_test", result.stdout)
