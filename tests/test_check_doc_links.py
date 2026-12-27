from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from scripts.check_doc_links import broken_links, main, overview_errors


AGENTS = Path(__file__).resolve().parents[1] / "AGENTS.md"
BASELINE_SECTION = AGENTS.read_text().split("### Kit HIL baseline tracking\n", 1)[1].split(
    "\n### ", 1
)[0]
I386_ARTICLE = " ".join(
    (Path(__file__).resolve().parents[1] / "docs/articles/i386-architecture.md")
    .read_text()
    .split()
)
I386_DESIGN = (
    Path(__file__).resolve().parents[1]
    / "sources/misteross/docs/i386-cpu-design.md"
).read_text()


class CheckDocLinksTests(unittest.TestCase):
    def repo(self, files):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        for name, text in files.items():
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
        subprocess.run(['git', 'init', '-q', str(root)], check=True)
        subprocess.run(['git', '-C', str(root), 'add', '.'], check=True)
        return root

    def test_reports_missing_relative_targets_with_line(self):
        root = self.repo({'docs/a.md': 'intro\n[gone](missing.md)\n[ok](b.md#part)\n',
                          'docs/b.md': '# Part\n'})
        self.assertEqual(broken_links(root), ['docs/a.md:2: missing.md'])

    RECIPES = '[[recipes]]\ncore_id = "fes.zx81"\n[[recipes]]\ncore_id = "fes.zx81"\n'
    PINS = ('[[cores]]\ncore_id = "mister.nes"\norigin = "mister-port"\nrelease_scope = "v2"\n'
            '[[cores]]\nfamily = "spectrum"\norigin = "native"\n')

    def overview(self, page):
        return overview_errors(self.repo({
            'docs/what-fes-is-today.md': page,
            'config/core-recipes.toml': self.RECIPES,
            'config/cores.toml': self.PINS}))

    def test_overview_matches_the_registries(self):
        self.assertEqual(self.overview(
            '| `fes.zx81` | ZX81 | both | Catalog |\n'
            '| `fes.spectrum` | Spectrum | both | Catalog; built from fes-spectrum |\n'
            '| `mister.nes` | NES | v2 |\n'), [])

    def test_overview_reads_in_tree_family_files(self):
        family = 'sources/misteross/cores/fes-toy/fes/core.toml'
        root = self.repo({
            'docs/what-fes-is-today.md': '| `fes.zx81` | ZX81 | both | Catalog |\n',
            'config/core-recipes.toml': f'families = ["{family}"]\n' + self.RECIPES,
            family: '[[recipes]]\ncore_id = "fes.toy"\n'})
        self.assertEqual(overview_errors(root), ['fes.toy is in config/core-recipes.toml but not listed'])

    def test_overview_reports_missing_extra_and_wrong_rows(self):
        self.assertEqual(self.overview('| `fes.old` | Old | DE10 | Catalog |\n'), [
            'fes.zx81 is in config/core-recipes.toml but not listed',
            'fes.old is listed but not in config/core-recipes.toml',
            'mister.nes is in config/cores.toml but not listed'])
        self.assertEqual(self.overview(
            '| `fes.zx81` | ZX81 | both | Catalog |\n'
            '| `mister.nes` | NES | held-back |\n| `mister.nes` | NES | held-back |\n'), [
            'mister.nes is listed twice',
            'mister.nes is v2 in config/cores.toml but listed as held-back'])

    def test_overview_check_skips_absent_files(self):
        self.assertEqual(overview_errors(self.repo({'a.md': 'x\n'})), [])
        self.assertEqual(overview_errors(self.repo(
            {'docs/what-fes-is-today.md': '| `mister.nes` | NES | v2 |\n'})), [])

    def test_outdated_overview_fails_the_check(self):
        root = self.repo({'docs/what-fes-is-today.md': 'nothing\n',
                          'config/core-recipes.toml': self.RECIPES})
        with patch.object(sys, 'argv', ['check', '--root', str(root)]):
            with patch('sys.stderr', new_callable=StringIO) as stderr:
                with self.assertRaises(SystemExit) as raised:
                    main()
        self.assertEqual(raised.exception.code, 1)
        self.assertIn('fes.zx81', stderr.getvalue())

    def test_ignores_urls_anchors_and_fenced_code(self):
        root = self.repo({'a.md': '[web](https://example.com/x.md) [here](#top)\n'
                                  '```\n[sample](not-there.md)\n```\n[root](/a.md)\n'})
        self.assertEqual(broken_links(root), [])

    def test_destinations_may_contain_balanced_parentheses(self):
        root = self.repo({'a.md': '[v2](manual(v2).md) [gone](old(v1).md)\n',
                          'manual(v2).md': 'ok\n'})
        self.assertEqual(broken_links(root), ['a.md:1: old(v1).md'])

    def test_indented_and_nested_fences_hide_examples(self):
        root = self.repo({'a.md': '- item\n\n  ```md\n  [example](missing.md)\n  ```\n'
                                  '````md\n```\n[inner](missing.md)\n```\n````\n'
                                  '[after](gone.md)\n'})
        self.assertEqual(broken_links(root), ['a.md:11: gone.md'])

    def test_reference_definitions_are_checked(self):
        root = self.repo({'a.md': '[guide][setup] [ok][b]\n\n[setup]: missing.md\n'
                                  '[b]: b.md\n[web]: https://example.com\n',
                          'b.md': 'ok\n'})
        self.assertEqual(broken_links(root), ['a.md:3: missing.md'])

    def test_untracked_markdown_is_not_checked(self):
        root = self.repo({'a.md': 'ok\n'})
        (root / 'scratch.md').write_text('[gone](missing.md)\n')
        self.assertEqual(broken_links(root), [])

    def test_main_runs_support_matrix_check_when_source_exists(self):
        root = self.repo({'README.md': 'No links here.\n',
                          'docs/support-matrix.json': '{}\n',
                          'docs/support-matrix.py': '# support matrix checker\n'})
        expected = [sys.executable, str(root / 'docs/support-matrix.py'), '--check',
                    '--root', str(root)]
        with patch('scripts.check_doc_links.broken_links', return_value=[]), \
                patch('scripts.check_doc_links.subprocess.run',
                      return_value=subprocess.CompletedProcess(expected, 0)) as run, \
                patch.object(sys, 'argv', ['check_doc_links.py', '--root', str(root)]), \
                redirect_stdout(StringIO()):
            main()
        run.assert_called_once_with(expected, check=False)

    def test_validation_archived_non_md_payload_links_are_allowed_but_md_and_external_still_fail(self):
        root = self.repo({
            'docs/validation/2026-12-01-sample/summary.md': (
                '[capture](2026-12-01-sample/boot.png)\n'
                '[sibling-doc](missing.md)\n'
                '[escape](../../missing.png)\n'
            ),
            'docs/guide.md': '[archived](validation/2026-12-01-sample/boot.png)\n',
        })
        self.assertEqual(broken_links(root), [
            'docs/guide.md:1: validation/2026-12-01-sample/boot.png',
            'docs/validation/2026-12-01-sample/summary.md:2: missing.md',
            'docs/validation/2026-12-01-sample/summary.md:3: ../../missing.png',
        ])


class HilBaselineDocsTests(unittest.TestCase):
    def test_promotion_uses_timer_and_cumulative_unchecked_range(self):
        section = BASELINE_SECTION
        self.assertIn("lander-baseline-promote.timer", section)
        self.assertIn("every 15 minutes", section)
        self.assertIn("lander-baseline-nightly.timer", section)
        self.assertIn("02:30 Europe/Sofia", section)
        self.assertIn("baseline-auto.py", section)
        self.assertIn("from the published baseline commit to `origin/main`", section)
        self.assertIn("verify adoption on Powerboat", section)
        self.assertIn("AUTO_WAIT", section)
        self.assertIn("do not run a manual promote after each qualifying merge", section)
        self.assertNotIn("run it by hand after such merges", section)

    def test_promotion_filter_and_hil_mode_are_separate(self):
        section = BASELINE_SECTION
        for path in (
            "sources/FogCast/", "sources/libmister-runtime/",
            "sources/mister-packages/", "platform/", "image/", "Makefile",
            "scripts/build.py", "scripts/kit_software.py", "scripts/environment.py",
        ):
            with self.subTest(path=path):
                self.assertIn(path, section)
        self.assertIn("non-documentation, non-test file", section)
        self.assertIn("abi_path", section)
        self.assertIn("core+sw", section)
        self.assertIn("does not decide whether to promote the baseline", section)

    def test_busy_kits_wait_and_baseline_publishes_after_smoke(self):
        section = BASELINE_SECTION
        self.assertIn("logs busy kits as `BUSY`", section)
        self.assertIn("waits for Kit B's lock until it is `FREE`", section)
        self.assertIn("publishes `current.json` only after smoke and activation succeed", section)

    def test_only_dispatchers_and_promote_smoke_write_baseline_stamps(self):
        section = BASELINE_SECTION
        for fact in (
            "`hilq.py` dispatcher writes `baseline.json`",
            "Promote smoke writes `baseline.json` and `stamp.json`",
            "`BASELINE_CHANGE` to `~/lander-poller/gate.log`",
            "Direct `hil-run.sh` and `hil-core.sh` runs do not write that stamp",
            "have no `baseline.json`",
        ):
            with self.subTest(fact=fact):
                self.assertIn(fact, section)


class I386ArchitectureRuntimeDocsTests(unittest.TestCase):
    def test_runtime_integration_is_planned_and_kit_evidence_is_scoped(self):
        self.assertIn("HPS: planned FES runtime integration", I386_ARTICLE)
        self.assertIn("planned mailbox: keyboard,", I386_ARTICLE)
        self.assertIn(
            "The HPS arrows show the planned runtime path, not completed kit integration.",
            I386_ARTICLE,
        )
        self.assertIn(
            "M5 Kit B boot used a development host link to stage the FreeDOS fixture through `/dev/mem`",
            I386_ARTICLE,
        )
        self.assertIn("runtime disk round trip remains open", I386_ARTICLE)
        self.assertIn(
            "game save/load behavior across relaunch, not the runtime disk round trip",
            I386_ARTICLE,
        )
        self.assertIn(
            "Keyboard/mouse runtime integration on the kit remains open",
            I386_ARTICLE,
        )


class I386ArchitectureSemanticsDocsTests(unittest.TestCase):
    def test_fpu_nm_rules_distinguish_esc_from_wait(self):
        self.assertIn(
            "ESC raises #NM when CR0.EM or CR0.TS is set; WAIT raises #NM only "
            "when both CR0.MP and CR0.TS are set",
            I386_ARTICLE,
        )
        self.assertIn("MP alone does not raise #NM", I386_ARTICLE)
        self.assertNotIn("EM, MP and TS raise #NM as architected", I386_ARTICLE)

    def test_self_modifying_code_rules_distinguish_profiles_and_dma(self):
        section = I386_ARTICLE.split("**Self-modifying code.**", 1)[1].split(
            "## Phase 4:", 1
        )[0]
        self.assertIn(
            "Under `coherent`, a store hit restarts the next instruction", section
        )
        self.assertIn(
            "Under `queue16`, in-flight bytes within 16 bytes after the storing "
            "instruction keep their old values",
            section,
        )
        self.assertIn(
            "the store-triggered restart waits until execution passes that "
            "16-byte window",
            section,
        )
        self.assertIn(
            "DMA writes into bytes in flight restart the next instruction under "
            "either profile",
            section,
        )


class I386Phase5PlanDocsTests(unittest.TestCase):
    def test_phase2_milestone_matches_phase5_ownership(self):
        phase2 = next(
            line for line in I386_DESIGN.splitlines() if line.startswith("| Phase 2 |")
        )
        phase2_scope = phase2.split("|", 3)[2]
        self.assertIn(
            "interrupt and trap gates, exceptions, and MOV DRn privilege checks",
            phase2_scope,
        )
        self.assertNotIn("debug registers", phase2_scope)
        self.assertIn(
            "deliveries to an inner privilege through 286 and 386 gates on 286 "
            "and 386 TSSs with #TS",
            phase2,
        )
        self.assertIn("the I/O permission bitmap for IN and OUT", phase2)
        self.assertIn("MOV DRn gets only its CPL check", phase2)
        self.assertIn(
            "debug-register behavior, inner call gates, INS/OUTS bitmap checks, "
            "and task gates and task switches are Phase 5",
            phase2,
        )
        self.assertNotIn("call and task gates", phase2)
        self.assertNotIn("debug registers remain (a third slice)", phase2)


if __name__ == '__main__':
    unittest.main()
