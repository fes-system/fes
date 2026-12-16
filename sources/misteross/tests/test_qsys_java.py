#!/usr/bin/env python3
"""Platform Designer heap cap: default, override, and the launch plumbing."""
import os
from pathlib import Path
import sys
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import qsys_java  # noqa: E402


class QsysJavaTests(unittest.TestCase):
    def test_default_cap_is_8g_and_empty_means_no_cap(self):
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(qsys_java.heap_limit(), "8g")
            env = qsys_java.capped_environment()
        self.assertEqual(env["_JAVA_OPTIONS"], "-Xmx8g")
        self.assertEqual(env["JAVA_TOOL_OPTIONS"], "-Xmx8g")
        with mock.patch.dict(os.environ, {"FES_QSYS_JAVA_XMX": "   "}, clear=True):
            self.assertIsNone(qsys_java.heap_limit())
            env = qsys_java.capped_environment()
        self.assertNotIn("_JAVA_OPTIONS", env)
        self.assertNotIn("JAVA_TOOL_OPTIONS", env)

    def test_override_replaces_an_existing_xmx_and_keeps_other_options(self):
        base = {"FES_QSYS_JAVA_XMX": "4096m", "JAVA_TOOL_OPTIONS": "-Dfes.keep=1 -Xmx16g -Dfes.tail=1",
                "_JAVA_OPTIONS": "-Xmx1g", "PATH": "/bin"}
        env = qsys_java.capped_environment(base)
        self.assertEqual(env["JAVA_TOOL_OPTIONS"], "-Dfes.keep=1 -Dfes.tail=1 -Xmx4096m")
        self.assertEqual(env["_JAVA_OPTIONS"], "-Xmx4096m")
        self.assertEqual(env["PATH"], "/bin")
        self.assertEqual(base["JAVA_TOOL_OPTIONS"], "-Dfes.keep=1 -Xmx16g -Dfes.tail=1")

    def test_a_bad_size_is_rejected(self):
        for value in ("8", "0g", "8gb", "eight"):
            with self.subTest(value=value):
                with self.assertRaises(ValueError):
                    qsys_java.heap_limit({"FES_QSYS_JAVA_XMX": value})

    def test_ipgenerate_and_qsys_script_get_the_env_and_qsys_generate_gets_the_flag(self):
        with mock.patch.dict(os.environ, {"FES_QSYS_JAVA_XMX": "8g", "OTHER": "kept"}, clear=True):
            ip_argv, ip_env = qsys_java.launch(
                ["/data/altera_pro/26.3/quartus/bin/quartus_ipgenerate", "--generate_project_ip_files", "golden_top"])
            script_argv, script_env = qsys_java.launch(["/opt/qsys/bin/qsys-script", "--script=integrate.tcl"])
            generate_argv, generate_env = qsys_java.launch(["qsys-generate", "top.qsys"])
            compile_argv, compile_env = qsys_java.launch(["quartus_sh", "--flow", "compile", "golden_top"])
            flagged, _ = qsys_java.launch(["qsys-generate", "--jvm-max-heap-size=2g", "top.qsys"])
        self.assertEqual(ip_argv, ["/data/altera_pro/26.3/quartus/bin/quartus_ipgenerate",
                                   "--generate_project_ip_files", "golden_top"])
        self.assertEqual(ip_env["_JAVA_OPTIONS"], "-Xmx8g")
        self.assertEqual(ip_env["JAVA_TOOL_OPTIONS"], "-Xmx8g")
        self.assertEqual(ip_env["OTHER"], "kept")
        self.assertEqual(script_argv, ["/opt/qsys/bin/qsys-script", "--script=integrate.tcl"])
        self.assertEqual(script_env["JAVA_TOOL_OPTIONS"], "-Xmx8g")
        self.assertEqual(generate_argv, ["qsys-generate", "top.qsys", "--jvm-max-heap-size=8g"])
        self.assertEqual(generate_env["_JAVA_OPTIONS"], "-Xmx8g")
        self.assertEqual(flagged, ["qsys-generate", "--jvm-max-heap-size=2g", "top.qsys"])
        self.assertEqual(compile_argv, ["quartus_sh", "--flow", "compile", "golden_top"])
        self.assertIsNone(compile_env)

    def test_empty_cap_does_not_rewrite_a_platform_designer_command(self):
        given = {"FES_QSYS_JAVA_XMX": "", "JAVA_TOOL_OPTIONS": "-Dfes.keep=1"}
        with mock.patch.dict(os.environ, given, clear=True):
            argv, env = qsys_java.launch(["quartus_ipgenerate", "golden_top"], dict(given))
            inherited_argv, inherited_env = qsys_java.launch(["quartus_ipgenerate", "golden_top"])
            generate, _ = qsys_java.launch(["qsys-generate", "top.qsys"], dict(given))
        self.assertEqual(argv, ["quartus_ipgenerate", "golden_top"])
        self.assertEqual(env["JAVA_TOOL_OPTIONS"], "-Dfes.keep=1")
        self.assertNotIn("-Xmx", env["JAVA_TOOL_OPTIONS"])
        self.assertNotIn("_JAVA_OPTIONS", env)
        self.assertEqual(inherited_argv, argv)
        self.assertIsNone(inherited_env)
        self.assertEqual(generate, ["qsys-generate", "top.qsys"])


if __name__ == "__main__":
    unittest.main()
