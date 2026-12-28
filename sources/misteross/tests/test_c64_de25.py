"""The C64's DE25 machine and package against the shared DE25 rules (ADR 0013)."""
import json
from pathlib import Path
import shutil
import tempfile
import unittest

from boards.de25nano.producers import build_c64_package as c64
from scripts import quartus_jobs
from tests import (test_build_de25_machine_package as machine_package, test_de25_machine_constraints,
                   test_de25_machine_findings, test_de25_quartus_tools, test_de25_window_latency, test_de25nano_machines)

ROOT = Path(__file__).resolve().parents[1]
BOARD = ROOT / "boards/de25nano"
C64Derivations = test_de25nano_machines.suite("de25_c64_build_tests", "c64")
MEDIA = {"fes.media.c64-disk", "fes.persistence.words", "fes.machine.model"}


class C64QuartusToolLookupTests(test_de25_quartus_tools.QuartusToolLookupTests):
    producers = (c64,)


class C64MachineTest(unittest.TestCase):
    @unittest.skipUnless(shutil.which("tclsh"), "Tcl required")
    def test_sdc_gp_endpoint_patterns_are_literal(self):
        test_de25_machine_constraints.check_sdc(self, BOARD / "c64/c64-clocks.sdc")

    def test_uses_the_window(self):
        board = test_de25_window_latency.B
        self.assertIn("\nWINDOW = True\n", (BOARD / "c64/build.py").read_text())
        build = board.load(BOARD / "c64/build.py", "de25_window_latency_c64")
        self.assertTrue(board.has_window(build, "c64"))

    def test_signoff_table_reviews_the_min_scanout_frame_status_rows(self):
        test_de25_machine_findings.check_min_scanout_frame_status(self, "fes.c64", "c64/c64-clocks.sdc")

    def test_a_package_record_selects_the_signoff_review(self):
        findings = test_de25_machine_findings.mf
        with tempfile.TemporaryDirectory() as temporary:
            fit = Path(temporary) / "signoff"
            fit.mkdir()
            (fit.parent / "build-inputs.json").write_text(json.dumps({"parameters": {
                "core_id": "fes.c64", "signoff_findings_review_policy": findings.POLICY}}))
            self.assertTrue(findings.selected(fit))

    def test_build_and_producer_declare_the_vendor_archive(self):
        for relative in ("boards/de25nano/c64/build.py", c64.RECIPE):
            with self.subTest(path=relative):
                self.assertIsNotNone(quartus_jobs._VENDOR_DECL.search((ROOT / relative).read_text(encoding="utf-8")))
                self.assertEqual(quartus_jobs.resolve_vendor_need(None, ["python3", relative]), "de25")

    @unittest.skipUnless(test_de25nano_machines.TOOLS, "requires Verilator and C++")
    def test_diagnostic_on_the_standard_shell(self):
        test_de25nano_machines.MachineSimulationTests.simulate(self, "c64", 2400)

    def test_run_phase_reports_timing_and_reaps_child_on_sigterm(self):
        test_de25nano_machines.SimulationCleanupTests.check_run_phase(self, "c64")


class C64PackageTest(machine_package.MachineProducerFixture):
    PRODUCERS = (c64,)

    def test_record_binds_model_memory_clock_and_firmware(self):
        machine_package.check_record(self, c64, "c64", 36864, "fes.c64", "c64-firmware",
                                     guest_memory="hps-window", machine_clock_hz=52222222)
        changed = dict(self.captured[c64])
        rtl = next(name for name in sorted(changed) if name.startswith("sources/misteross/cores/fes-c64/rtl/"))
        changed[rtl] = b"changed"
        with self.assertRaisesRegex(machine_package.shared.BuildError, "differs from canonical closure"):
            c64.create_build_record(self.root, machine_package.REPOSITORY, self.revision,
                                    self.tools, self.execution, changed)

    def test_manifest_is_the_runtime_contract(self):
        machine_package.check_manifest(
            self, c64, "c64", 36864, "fes.c64", "c64-firmware", MEDIA | machine_package.WINDOW_INTERFACES,
            {"fes.capture.de25-native"}, 1)

    def test_package_carries_source_notices_and_provenance(self):
        record, payload = machine_package.check_source_notice(self, c64, 'c64', (
            'FES NMOS 6502 (GPL-2.0-or-later)',
            'reSID-derived SID RTL',
            'VICE 3.10-derived CIA RTL',
        ))
        self.assertTrue(set(c64.SOURCE_NOTICE.verified_paths()) <= set(json.loads(record)['source_inputs']))

    def test_an_assembled_native_core_names_its_two_published_sources(self):
        """The commit that native_core.py makes of a family repository and fes is on no server."""
        repository, commit, fes_ref = 'https://github.com/fes-system/fes-example', 'a' * 40, 'b' * 40
        outer = self.root.parents[1] / machine_package.shared.ASSEMBLY_RECORD
        self.assertFalse(outer.exists())
        self.addCleanup(outer.unlink, missing_ok=True)
        assembled = {'repository': repository, 'commit': commit, 'family': 'example',
                     'fes_ref': fes_ref, 'files': [c64.RECIPE]}
        outer.write_text(json.dumps(assembled))
        fields = json.loads(self.record(c64, 'c64'))
        with self.assertRaisesRegex(machine_package.shared.BuildError, 'different repositories'):
            c64.MACHINE._source_table(fields, self.root)
        source = c64.MACHINE._source_table({**fields, 'repository': repository}, self.root)
        self.assertEqual((source['repository'], source['revision']), (repository, commit))
        notice = source['notice']
        for link in (f'{repository}/tree/{commit}', f'{repository}/archive/{commit}.tar.gz',
                     f'{machine_package.REPOSITORY}/tree/{fes_ref}', f'{machine_package.REPOSITORY}/archive/{fes_ref}.tar.gz',
                     f'{machine_package.REPOSITORY}/blob/{fes_ref}/LICENSE', f'{repository}/blob/{commit}/{c64.RECIPE}',
                     f'commit {self.revision}.'):
            self.assertIn(link, notice)
        self.assertNotIn(f'/{self.revision}', notice)
        for _, path in (*c64.SOURCE_NOTICE.licences, *c64.SOURCE_NOTICE.provenance_links):
            self.assertIn(f'{machine_package.REPOSITORY}/blob/{fes_ref}/sources/misteross/{path}', notice)
        # The build record has the HTTPS form of an SSH origin. The assembled commit's message has
        # the origin as given, so the command that makes it again must too.
        ssh = 'git@github.com:fes-system/fes-example.git'
        outer.write_text(json.dumps({**assembled, 'repository': ssh}))
        source = c64.MACHINE._source_table({**fields, 'repository': f'{repository}.git'}, self.root)
        self.assertEqual(source['repository'], repository)
        self.assertEqual(source['notice'], notice.replace(f'--repo {repository} ', f'--repo {ssh} '))

    def test_source_notice_rejects_tampered_input_and_oversized_notice(self):
        import copy

        work = self.root / 'build/notices-errors'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build', ignore_errors=True)
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        record = self.record(c64, 'c64')

        with tempfile.TemporaryDirectory(prefix='de25-notice-tamper-') as temp:
            tampered = Path(temp) / 'sources/misteross'
            shutil.copytree(self.root, tampered, dirs_exist_ok=True)
            licence_path = tampered / c64.SOURCE_NOTICE.licences[0][1]
            licence_path.write_text(licence_path.read_text() + '\n# tampered\n')
            with self.assertRaisesRegex(machine_package.shared.BuildError, 'differs from the build record'):
                c64.manifest(record, payload, root=tampered)
            with self.assertRaisesRegex(machine_package.shared.BuildError, 'differs from the build record'):
                c64.MACHINE._build_manifest(record, payload, tampered)

        oversized = copy.copy(c64.MACHINE)
        oversized.source_notice = machine_package.shared.SourceNotice(
            license='GPL-3.0-or-later',
            summary=('Oversized test notice',),
            inline_notices=('\\' * (machine_package.shared.MAX_RUNTIME_NOTICE_BYTES // 2 + 1),),
        )
        with self.assertRaisesRegex(machine_package.shared.BuildError, 'exceeds the runtime limit'):
            oversized.manifest(record, payload, root=self.root)


if __name__ == "__main__":
    unittest.main()
