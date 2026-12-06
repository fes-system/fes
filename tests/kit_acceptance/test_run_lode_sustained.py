"""Exercise baseline selection in the weekly Lode Runner launcher."""
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
LAUNCHER = Path(__file__).resolve().with_name('run-lode-sustained.sh')


class SustainedLauncherTests(unittest.TestCase):
    def run_launcher(self, manifest):
        with tempfile.TemporaryDirectory() as output:
            temp = Path(output)
            baseline = temp / 'current.json'
            baseline.write_text(json.dumps(manifest))
            captured_args = temp / 'args.txt'
            python = temp / 'python'
            python.write_text(
                '#!/bin/sh\n'
                'if [ "$1" = "-" ]; then\n'
                f'    exec {shlex.quote(sys.executable)} "$@"\n'
                'fi\n'
                f'printf \'%s\\n\' "$@" > {shlex.quote(str(captured_args))}\n'
            )
            python.chmod(0o755)
            env = os.environ | {
                'FES_LODE_PYTHON': str(python),
                'FES_LODE_BASELINE': str(baseline),
                'FES_LODE_KIT': 'A',
                'FES_LODE_CHECKOUT': str(ROOT),
                'FES_LODE_CONFIG': str(temp / 'config.toml'),
                'FES_LODE_KIT_SSH': str(temp / 'kit-ssh'),
                'FES_LODE_SOFTWARE_STATUS': str(temp / 'software-status'),
                'FES_LODE_API': 'http://127.0.0.1:1',
                'FES_LODE_CLI': str(temp / 'fogcast'),
                'FES_LODE_PORT': '18727',
                'FES_LODE_PACKAGE': str(temp / 'c64.fcore'),
                'FES_LODE_ROM': str(temp / 'c64.rom'),
                'FES_LODE_DISK': str(temp / 'lode.d64'),
                'FES_LODE_OUTPUT': str(temp),
            }
            result = subprocess.run(
                ['/bin/bash', str(LAUNCHER)], cwd=ROOT, env=env,
                capture_output=True, text=True,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            return captured_args.read_text().splitlines()

    def test_uses_global_kit_software_when_per_kit_map_is_absent(self):
        bundle, image = 'a' * 64, 'b' * 64
        args = self.run_launcher({'kit_sw': bundle, 'image_good': image})
        self.assertEqual(args[args.index('--bundle') + 1], bundle)
        self.assertEqual(args[args.index('--image') + 1], image)

    def test_prefers_selected_kit_bundle_when_per_kit_map_is_present(self):
        bundle, fallback, image = 'c' * 64, 'a' * 64, 'b' * 64
        args = self.run_launcher({
            'kit_sw': fallback, 'kit_sw_by_kit': {'A': [bundle]}, 'image_good': image,
        })
        self.assertEqual(args[args.index('--bundle') + 1], bundle)
        self.assertEqual(args[args.index('--image') + 1], image)


if __name__ == '__main__':
    unittest.main()
