"""MiSTer port plumbing (ADR 0011): registry, recipes, ownership, licence gate, fork reading."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import textwrap
import types
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import core_ownership
import nightly_catalog
import cores
import recipes

mister_port = cores.mister_port
port_licenses = cores.port_licenses

GPL3_HEADER = """// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
// Copyright (C) 2019 Some Author
"""
GPL2_ONLY_HEADER = """-- This program is free software; you can redistribute it and/or modify it
-- under the terms of the GNU General Public License version 2 as published by
-- the Free Software Foundation.
"""
MIT_HEADER = "// Permission is hereby granted, free of charge, to any person obtaining a copy\n"
BSD_HEADER = ("-- Redistribution and use in source and binary forms, with or without modification,\n"
              "-- Neither the name of the author may be used to endorse or promote products\n")
NC_HEADER = "// Free for non-commercial use only.\n"

PORT_TOML = """version = 1
core_id = "mister.nes"
project = "NES"
system = "nes"
label = "Nintendo Entertainment System"
core_class = "console"
standing = "experimental"
upstream_repo = "https://github.com/MiSTer-devel/NES_MiSTer"
credits = ["Ludvig Strigeus", "Sorgelig"]
interfaces = [{ id = "fes.mister-shell", major = 1, minor = 0 }]

[media_profile]
extensions = [".nes"]
requires_media = true
supports_saves = true

[presentation]
family_label = "NES"

[licence]
default = "GPL-3.0-or-later"
"""

FORK = "https://github.com/fes-system/NES_MiSTer"


def write_tree(root, files):
    for name, text in files.items():
        path = Path(root) / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)


def port_files(**overrides):
    files = {
        "NES.sv": GPL3_HEADER + "module emu; endmodule\n",
        "files.qip": textwrap.dedent("""\
            set_global_assignment -name QIP_FILE rtl/t65/t65.qip
            set_global_assignment -name SYSTEMVERILOG_FILE rtl/ppu.sv
            set_global_assignment -name VERILOG_FILE "rtl/nes.v"
            set_global_assignment -name SDC_FILE NES.sdc
            set_global_assignment -name SYSTEMVERILOG_FILE NES.sv
            set_global_assignment -name SYSTEMVERILOG_FILE sys/hps_io.sv
            """),
        "rtl/t65/t65.qip": "set_global_assignment -name VHDL_FILE [file join $::quartus(qip_path) T65.vhd ]\n",
        "rtl/t65/T65.vhd": BSD_HEADER,
        "rtl/ppu.sv": MIT_HEADER,
        "rtl/nes.v": "module nes; endmodule\n",
        "sys/hps_io.sv": "// upstream shell, replaced by FES\n",
        "gpl.txt": "GNU GENERAL PUBLIC LICENSE\n",
        "fes/port.toml": PORT_TOML,
    }
    files.update(overrides)
    return {k: v for k, v in files.items() if v is not None}


def shared_files():
    files = {"upstream.v": "unrelated upstream project\n"}
    for core in ("mister.cps1", "mister.cps2"):
        project = port_files(**{"fes/port.toml": PORT_TOML.replace("mister.nes", core).replace("Nintendo", core),
                                "rtl/nes.v": f"// {core}\n", "fes/signoff.toml": f"# {core}\n"})
        files.update({f"fes/ports/{core}/{path}": text for path, text in project.items()})
    return files


def git(cwd, *args):
    return subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True, text=True).stdout.strip()


class LocalForks:
    """Bare repositories standing in for github.com/fes-system/*, by git URL rewriting."""

    def __init__(self, base):
        self.base = Path(base)
        self.env = mock.patch.dict(os.environ, {
            "GIT_CONFIG_COUNT": "1",
            "GIT_CONFIG_KEY_0": f"url.{self.base.as_uri()}/.insteadOf",
            "GIT_CONFIG_VALUE_0": "https://github.com/fes-system/",
            "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
            "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid",
        })

    def __enter__(self):
        self.env.start()
        return self

    def __exit__(self, *exc):
        self.env.stop()

    def make(self, name, files, *, port_branch=True):
        """A fork whose master is the upstream commit and whose fes branch adds the port files."""
        work = self.base / ("work-" + name)
        work.mkdir()
        git(work, "init", "-q", "-b", "master")
        upstream_files = {k: v for k, v in files.items() if not k.startswith("fes/")}
        write_tree(work, upstream_files)
        git(work, "add", "-A")
        git(work, "commit", "-qm", "upstream")
        upstream = git(work, "rev-parse", "HEAD")
        git(work, "checkout", "-qb", "fes")
        write_tree(work, {k: v for k, v in files.items() if k.startswith("fes/")})
        for project in [work, *(work / "fes/ports").glob("*")]:
            if (project / mister_port.PORT_FILE).is_file() and not (project / port_licenses.RECORD).exists():
                record = port_licenses.scan(project, "NES")
                (project / port_licenses.RECORD).write_text(port_licenses.encode(record))
        git(work, "add", "-A")
        git(work, "commit", "-qm", "port")
        commit = git(work, "rev-parse", "HEAD")
        if not port_branch:
            git(work, "checkout", "-q", "master")
            git(work, "branch", "-D", "fes")
        git(self.base, "clone", "-q", "--bare", str(work), name + ".git")
        return commit, upstream


class LicenceScanTest(unittest.TestCase):
    def test_detects_common_headers(self):
        self.assertEqual(port_licenses.detect(GPL3_HEADER), ("GPL-3.0-or-later", None))
        self.assertEqual(port_licenses.detect(GPL2_ONLY_HEADER), ("GPL-2.0-only", None))
        self.assertEqual(port_licenses.detect(MIT_HEADER), ("MIT", None))
        self.assertEqual(port_licenses.detect(BSD_HEADER), ("BSD-3-Clause", None))
        t80 = ("-- Redistribution and use in source and synthezised forms, with or without\n"
               "-- Neither the name of the author nor the names of other contributors may\n")
        self.assertEqual(port_licenses.detect(t80), ("BSD-3-Clause", None))
        vm2413 = "-- 3. Redistributions may not be sold, nor may they be used in a commercial\n-- product\n"
        self.assertIsNotNone(port_licenses.detect(vm2413)[1])
        self.assertEqual(port_licenses.detect("// SPDX-License-Identifier: GPL-2.0-or-later\n"),
                         ("GPL-2.0-or-later", None))
        self.assertEqual(port_licenses.detect("module x; endmodule"), (None, None))
        self.assertEqual(port_licenses.detect(NC_HEADER)[0], None)
        self.assertIn("non-commercial", port_licenses.detect(NC_HEADER)[1])

    def test_compiled_files_follow_qips_and_skip_sys(self):
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files())
            self.assertEqual(port_licenses.compiled_files(tmp, "NES"),
                             ["NES.sv", "rtl/nes.v", "rtl/ppu.sv", "rtl/t65/T65.vhd"])
            write_tree(tmp, {"files.qip": "set_global_assignment -name QIP_FILE rtl/jt/syn/jt.qip\n",
                             "rtl/jt/syn/jt.qip": "set_global_assignment -name VERILOG_FILE "
                                                  "[file join $::quartus(qip_path) ../hdl/jt.v ]\n",
                             "rtl/jt/hdl/jt.v": "module jt; endmodule\n"})
            self.assertEqual(port_licenses.compiled_files(tmp, "NES"), ["NES.sv", "rtl/jt/hdl/jt.v"])
            write_tree(tmp, {"files.qip": "set_global_assignment -name VERILOG_FILE ../outside.v\n"})
            with self.assertRaises(port_licenses.LicenceError):
                port_licenses.compiled_files(tmp, "NES")

    def test_compiled_files_refuse_a_kind_the_scan_does_not_read(self):
        # Quartus compiles a SOURCE_FILE by its extension; the scan once skipped it.
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files())
            write_tree(tmp, {"files.qip": "set_global_assignment -name SOURCE_FILE rtl/nes.v\n"})
            with self.assertRaisesRegex(port_licenses.LicenceError, "rtl/nes.v as SOURCE_FILE"):
                port_licenses.compiled_files(tmp, "NES")
            write_tree(tmp, {"files.qip": "set_global_assignment -name SDC_FILE NES.sdc\n"
                                          "set_global_assignment -name MISC_FILE rtl/pll.cmp\n"
                                          "set_global_assignment -name TOP_LEVEL_ENTITY sys_top\n"})
            self.assertEqual(port_licenses.compiled_files(tmp, "NES"), ["NES.sv"])

    def test_scan_uses_repository_default_only_with_a_root_licence(self):
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files())
            record = port_licenses.scan(tmp, "NES")
            self.assertEqual(record["problems"], [])
            nes = next(f for f in record["files"] if f["path"] == "rtl/nes.v")
            self.assertEqual((nes["license"], nes["basis"]), ("GPL-3.0-or-later", "repository: gpl.txt"))
            self.assertEqual(record["expression"], "BSD-3-Clause AND GPL-3.0-or-later AND MIT")
            self.assertEqual(port_licenses.catalog_license(record["expression"]),
                             "(BSD-3-Clause AND GPL-3.0-or-later AND MIT) AND GPL-3.0-or-later")
            (Path(tmp) / "gpl.txt").unlink()
            record = port_licenses.scan(tmp, "NES")
            self.assertEqual(record["problems"], ["rtl/nes.v: no licence"])
            self.assertIsNone(record["expression"])

    def test_gate_refuses_noncommercial_and_gpl2_only_mixed_with_gpl3(self):
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files(**{"rtl/ppu.sv": NC_HEADER}))
            self.assertIn("non-commercial", " ".join(port_licenses.scan(tmp, "NES")["problems"]))
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files(**{"rtl/ppu.sv": GPL2_ONLY_HEADER}))
            self.assertIn("GPL-2.0-only code is mixed with GPL-3.0 code", " ".join(port_licenses.scan(tmp, "NES")["problems"]))
        # No GPL-3.0 file of its own: the shell it links is GPL-3.0-or-later, so still refused.
        record = {"files": [{"path": "rtl/a.v", "license": "GPL-2.0-only"}]}
        self.assertTrue(port_licenses.gate(record))

    def test_notice_groups_copyrights_by_licence_and_refuses_gated_or_oversized(self):
        record = {"files": [
            {"path": "a.v", "license": "MIT", "copyright": ["Copyright (c) 2020 A"]},
            {"path": "b.v", "license": "MIT", "copyright": ["Copyright (c) 2020 A", "Copyright 2021 B"]},
            {"path": "c.v", "license": "GPL-3.0-or-later", "copyright": []}], "problems": []}
        text = port_licenses.notice(record, repo=FORK, commit="a" * 40, upstream_repo="https://github.com/x/y")
        self.assertIn("MIT (2 files)\n  Copyright (c) 2020 A\n  Copyright 2021 B\n", text)
        self.assertIn("GPL-3.0-or-later (1 file)\n", text)
        with self.assertRaises(port_licenses.LicenceError):
            port_licenses.notice(dict(record, problems=["x"]), repo=FORK, commit="a" * 40)
        big = {"files": [{"path": f"f{i}.v", "license": "MIT", "copyright": [f"Copyright {i} " + "x" * 150]}
                         for i in range(400)], "problems": []}
        with self.assertRaisesRegex(port_licenses.LicenceError, "package limit"):
            port_licenses.notice(big, repo=FORK, commit="a" * 40)

    def test_memory_files_loaded_from_hdl_must_be_listed_and_licensed(self):
        mif = "-- Your use of Intel Corporation's design tools is subject to the licence\nWIDTH=8;\n"
        nes = ('// $readmemh("rtl/comment.hex", rom);\n`include "rom.inc"\nmodule nes;\n'
               'spram #(12, 8, "rtl/player.mif") a();\nrom #(.INIT("font.hex")) b();\n'
               'initial $readmemb("missing.mem", c);\nlocalparam CONF = "NES;;FS,NES;";\nendmodule\n')
        t65 = BSD_HEADER + 'generic map (init_file => "rtl/t65/table.dat"); -- "rtl/comment.hex"\nc <= \'"\';\n'
        files = port_files(**{
            "rtl/nes.v": nes, "rtl/rom.inc": 'initial $readmemh("rtl/inner.hex", d);\n', "rtl/t65/T65.vhd": t65,
            "rtl/player.mif": mif, "data/font.hex": "// SPDX-License-Identifier: MIT\n00\n",
            "rtl/inner.hex": "00\n", "rtl/t65/table.dat": "00\n", "rtl/comment.hex": "00\n", "rtl/unused.mif": mif,
            "sys/shell.mif": mif})
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, files)
            record = port_licenses.scan(tmp, "NES")
            self.assertEqual([p.split(",")[0] for p in record["problems"]], [
                "data/font.hex: rtl/nes.v loads it", "rtl/inner.hex: rtl/rom.inc loads it",
                "rtl/player.mif: rtl/nes.v loads it", "rtl/t65/table.dat: rtl/t65/T65.vhd loads it"])
            self.assertIsNone(record["expression"])
            names = ["data/font.hex", "rtl/inner.hex", "rtl/player.mif", "rtl/t65/table.dat"]
            with open(Path(tmp) / "files.qip", "a") as qip:
                qip.writelines(f"set_global_assignment -name MIF_FILE {name}\n" for name in names)
            self.assertEqual([p.split(";")[0] for p in port_licenses.scan(tmp, "NES")["problems"]],
                             [f"{name}: no licence of its own" for name in names[1:]])
            overrides = "".join(f'\n[[licence.overrides]]\npath = "{name}"\nlicense = "GPL-3.0-or-later"\n'
                                f'reason = "drawn for this core"\n' for name in names[1:])
            write_tree(tmp, {"fes/port.toml": PORT_TOML + overrides})
            record = port_licenses.scan(tmp, "NES")
            self.assertEqual(record["problems"], [])
            self.assertEqual({f["path"]: f["license"] for f in record["files"]}["data/font.hex"], "MIT")

    def test_a_listed_memory_file_does_not_take_the_repository_licence(self):
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files(**{"rtl/font.hex": "00\n"}))
            with open(Path(tmp) / "files.qip", "a") as qip:
                qip.write("set_global_assignment -name HEX_FILE rtl/font.hex\n")
            self.assertRegex(" ".join(port_licenses.scan(tmp, "NES")["problems"]), "rtl/font.hex: no licence of its own")

    def test_overrides_need_a_reason_and_a_compiled_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            override = PORT_TOML + '\n[[licence.overrides]]\npath = "rtl/nes.v"\nlicense = "MIT"\nreason = "author email"\n'
            write_tree(tmp, port_files(**{"fes/port.toml": override, "gpl.txt": None}))
            nes = next(f for f in port_licenses.scan(tmp, "NES")["files"] if f["path"] == "rtl/nes.v")
            self.assertEqual((nes["license"], nes["basis"]), ("MIT", "override: author email"))
            write_tree(tmp, {"fes/port.toml": override.replace("rtl/nes.v", "rtl/gone.v")})
            with self.assertRaises(port_licenses.LicenceError):
                port_licenses.scan(tmp, "NES")

    def test_check_refuses_a_stale_record(self):
        with tempfile.TemporaryDirectory() as tmp:
            write_tree(tmp, port_files())
            (Path(tmp) / port_licenses.RECORD).write_text(port_licenses.encode(port_licenses.scan(tmp, "NES")))
            self.assertEqual(port_licenses.check(tmp, "NES")["expression"], "BSD-3-Clause AND GPL-3.0-or-later AND MIT")
            write_tree(tmp, {"rtl/nes.v": MIT_HEADER})
            with self.assertRaisesRegex(port_licenses.LicenceError, "stale"):
                port_licenses.check(tmp, "NES")


class PortMetadataTest(unittest.TestCase):
    def test_shared_ci_validates_all_metadata_and_rejects_mixed_layout(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write_tree(root, shared_files())
            projects = mister_port.shared_projects(root)
            self.assertEqual([p.name for p in projects], ["mister.cps1", "mister.cps2"])
            (projects[1] / mister_port.PORT_FILE).write_text(PORT_TOML)
            with self.assertRaisesRegex(mister_port.PortError, "mister.cps2"):
                mister_port.shared_projects(root)
            (root / mister_port.PORT_FILE).write_text(PORT_TOML)
            with self.assertRaisesRegex(mister_port.PortError, "both"):
                mister_port.shared_projects(root)

    def test_reads_and_checks_port_toml(self):
        data = mister_port.parse_metadata(PORT_TOML, core_id="mister.nes")
        self.assertEqual((data["project"], mister_port.shell_major(data)), ("NES", 1))
        for bad in (PORT_TOML.replace('core_id = "mister.nes"', 'core_id = "fes.nes"'),
                    PORT_TOML.replace('id = "fes.mister-shell"', 'id = "fes.other"'),
                    PORT_TOML.replace('standing = "experimental"', 'standing = "great"'),
                    PORT_TOML + 'homepage = "https://example.com"\n',
                    PORT_TOML.replace("MiSTer-devel/NES_MiSTer", "MiSTer-devel/../x")):
            with self.assertRaises(mister_port.PortError):
                mister_port.parse_metadata(bad)
        with self.assertRaises(mister_port.PortError):
            mister_port.parse_metadata(PORT_TOML, core_id="mister.snes")


class RegistryTest(unittest.TestCase):
    def registry(self, tmp, rows=""):
        path = Path(tmp) / "cores.toml"
        path.write_text('version = 3\n' + rows)
        return path

    ROW = f'[[cores]]\ncore_id = "mister.nes"\norigin = "mister-port"\nrepo = "{FORK}"\ncommit = "{"a" * 40}"\n' \
          'boards = ["de25-nano"]\nrelease_scope = "held-back"\n'

    def test_committed_registry_loads(self):
        rows = cores.load()
        self.assertEqual(cores.port_producer()["edition"], "pro")
        self.assertTrue(all(row.core_id.startswith("mister.") for row in rows))

    def test_rows_validate(self):
        with tempfile.TemporaryDirectory() as tmp:
            (port,) = cores.load(self.registry(tmp, self.ROW))
            self.assertEqual((port.name, port.release_scope), ("nes", "held-back"))
            for bad in (self.ROW.replace("mister.nes", "fes.nes"),
                        self.ROW.replace("fes-system/NES_MiSTer", "someone/NES_MiSTer"),
                        self.ROW.replace("a" * 40, "fes"),
                        self.ROW.replace('"de25-nano"', '"de10-nano"'),
                        self.ROW.replace('"held-back"', '"v3"'),
                        self.ROW + 'branch = "fes"\n',
                        self.ROW.replace('origin = "mister-port"\n', ''),
                        self.ROW.replace('"mister-port"', '"upstream"'),
                        self.ROW + self.ROW):
                with self.assertRaises(ValueError, msg=bad):
                    cores.load(self.registry(tmp, bad))

    def test_native_rows_need_the_native_shape(self):
        native = self.ROW.replace('"mister-port"', '"native"').replace("mister.nes", "fes.spectrum").replace(
            "NES_MiSTer", "fes-spectrum")
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaisesRegex(ValueError, "each native row has exactly"):
                cores.load(self.registry(tmp, native))

    def test_native_and_port_rows_cannot_share_a_fork_in_either_order(self):
        native = ('[[cores]]\nfamily = "demo"\norigin = "native"\n'
                  f'repo = "https://github.com/fes-system/fes-demo"\ncommit = "{"a" * 40}"\n')
        port = self.ROW.replace("NES_MiSTer", "fes-demo")
        with tempfile.TemporaryDirectory() as tmp:
            for rows in (native + port, port + native):
                with self.assertRaisesRegex(ValueError, "repository"):
                    cores.load(self.registry(tmp, rows))

    def test_fes_runs_without_a_pin_list(self):
        # The pins belong to the distribution (ADR 0015): no file, no pinned cores.
        with tempfile.TemporaryDirectory() as tmp:
            missing = Path(tmp) / "cores.toml"
            self.assertEqual(cores.load(missing), [])
            self.assertEqual(cores.by_core(missing), {})
            loaded = recipes.load_recipes(board="de25-nano", cores_path=missing)
            self.assertFalse(any(core_id.startswith("mister.") for core_id in loaded))
            self.assertEqual(nightly_catalog.port_rows({}, registry=missing), [])

    def test_distribution_checkout_supplies_pins_and_catalog_spec(self):
        # The distribution's farm runs a clean fes checkout with FES_DISTRIBUTION set (ADR 0015).
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / "config").mkdir()
            self.registry(tmp, self.ROW).rename(Path(tmp) / "config/cores.toml")
            code = ("import sys; sys.path.insert(0, 'scripts'); import cores, nightly_catalog; "
                    "print(cores.REGISTRY, [p.core_id for p in cores.load()], nightly_catalog.SPEC)")
            output = subprocess.check_output([sys.executable, "-c", code], cwd=cores.ROOT, text=True,
                                             env=dict(os.environ, FES_DISTRIBUTION=tmp))
            self.assertEqual(output.split(), [str(Path(tmp) / "config/cores.toml"), "['mister.nes']",
                                              str(Path(tmp) / "config/catalog-v2/official.toml")])

    def test_check_validates_format_6_slots_in_a_fresh_interpreter(self):
        # A previous producer import in this process can mask a missing package
        # when CI invokes scripts/cores.py directly.
        metadata = PORT_TOML + """
[[media.slots]]
id = "cart"
kind = "cartridge"
transport = "mister-ioctl"
target_index = 64
required = true
hot_swap = false
writable = false
min_bytes = 1
max_bytes = 4194304

[[firmware.slots]]
id = "boot"
required = false
delivery = "mister-ioctl"
files = [{role = "bios", target_index = 6, sizes = [2048]}]
"""
        for field, text in (("", metadata),
                            ("media", metadata.replace("target_index = 64", "target_index = 256")),
                            ("firmware", metadata.replace("target_index = 6,", "target_index = 256,"))):
            with self.subTest(field=field), tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
                commit, _ = forks.make("NES_MiSTer", port_files(**{"fes/port.toml": text}))
                target = Path(tmp) / "config"
                target.mkdir()
                self.registry(target, self.ROW.replace("a" * 40, commit))
                result = subprocess.run([sys.executable, str(ROOT / "scripts/cores.py"), "check"],
                                        env=dict(os.environ, FES_DISTRIBUTION=tmp, PYTHONPATH=""),
                                        cwd=tmp, capture_output=True, text=True)
                if field:
                    self.assertEqual(result.returncode, 1)
                    self.assertIn(f"{field}.slots[0]", result.stderr)
                    self.assertIn("target_index", result.stderr)
                    self.assertNotIn("Traceback", result.stderr)
                else:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn(f"mister.nes: {commit} ok", result.stdout)

    def test_registry_no_longer_carries_producer_settings(self):
        with tempfile.TemporaryDirectory() as tmp:
            old = self.registry(tmp).with_name("old.toml")
            old.write_text('version = 2\n[producer.mister-port]\nquartus = { version = "26.3.0" }\n')
            with self.assertRaisesRegex(ValueError, "version 3"):
                cores.load(old)

    def test_port_producer_settings_validate(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "producer.toml"
            good = ('version = 1\nquartus = { version = "26.3.0", edition = "pro", '
                    'device_family = "agilex5", seeds = [1], threads = 2 }\n')
            path.write_text(good)
            self.assertEqual(cores.port_producer(path)["threads"], 2)
            for bad in (good.replace('"pro"', '"lite"'), good.replace("version = 1", "version = 2"),
                        good.replace(", threads = 2", ""), good + "extra = 1\n"):
                path.write_text(bad)
                with self.assertRaises(ValueError, msg=bad):
                    cores.port_producer(path)

    def test_port_becomes_a_de25_recipe_and_its_pin_is_in_the_digest(self):
        with tempfile.TemporaryDirectory() as tmp:
            registry = self.registry(tmp, self.ROW)
            recipe = recipes.load_recipes(board="de25-nano", cores_path=registry)["mister.nes"]
            self.assertEqual((recipe.producer_module, recipe.board, recipe.front_end),
                             (cores.PRODUCER_MODULE, "de25-nano", "quartus-pro"))
            self.assertEqual(recipe.producer_arguments,
                             ("--port-core-id", "mister.nes", "--port-repo", FORK, "--port-commit", "a" * 40))
            self.assertEqual(dict(recipe.producer_options)["port_commit"], "a" * 40)
            self.assertNotIn("mister.nes", recipes.load_recipes(board="de10-nano", cores_path=registry))
            moved = self.registry(tmp, self.ROW.replace("a" * 40, "b" * 40))
            moved_recipe = recipes.load_recipes(board="de25-nano", cores_path=moved)["mister.nes"]
            self.assertNotEqual(core_ownership.recipe_digest(recipe), core_ownership.recipe_digest(moved_recipe))
            self.assertEqual(core_ownership.owned_paths(recipe), ["sources/misteross/" + cores.LOCK_PATH])

    def test_de25_seal_planner_leaves_ports_to_the_farm(self):
        from scripts import de25_seal_plan
        with tempfile.TemporaryDirectory() as tmp:
            registry = self.registry(tmp, self.ROW)
            loaded = recipes.load_recipes(board="de25-nano", cores_path=registry)
            self.assertIn("mister.nes", loaded)
            with mock.patch.object(de25_seal_plan, "load_recipes", return_value=loaded):
                planned = de25_seal_plan.registered()
            self.assertNotIn("mister.nes", planned)
            self.assertIn("fes.menu", planned)
            with self.assertRaisesRegex(de25_seal_plan.PlanError, "MiSTer port"):
                de25_seal_plan.parse_selection("mister.nes", planned)

    def test_hand_written_recipe_cannot_take_a_mister_id(self):
        with tempfile.TemporaryDirectory() as tmp:
            registry = Path(tmp) / "core-recipes.toml"
            text = recipes.REGISTRY_PATH.read_text().replace('core_id = "fes.ramtest"\nboard = "de25-nano"',
                                                             'core_id = "mister.ramtest"\nboard = "de25-nano"', 1)
            registry.write_text(text)
            with self.assertRaisesRegex(ValueError, "core_id"):
                recipes.load_recipes(registry, board="de25-nano", cores_path=self.registry(tmp))


class ForkTest(unittest.TestCase):
    def test_shared_project_must_be_self_contained(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            commit, _ = forks.make("NES_MiSTer", shared_files())
            root = Path(tmp) / "work-NES_MiSTer"
            project = root / "fes/ports/mister.cps1"
            git(root, "update-index", "--add", "--cacheinfo", "160000", commit, "fes/ports/mister.cps1/submodule")
            git(root, "commit", "-qm", "gitlink")
            with self.assertRaisesRegex(mister_port.PortError, "self-contained"):
                mister_port.project_tree(root, "HEAD", "mister.cps1")
            (project / "link").symlink_to("../../../upstream.v")
            with self.assertRaisesRegex(mister_port.PortError, "symlink"):
                mister_port.shared_projects(root)

    def test_fetch_reads_the_pin_and_builds_its_catalog_row(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            commit, upstream = forks.make("NES_MiSTer", port_files())
            port = cores.Port("mister.nes", FORK, commit, ("de25-nano",), "v2")
            row = cores.fetch_catalog_row(port, Path(tmp) / "cache")
            self.assertEqual(row["origin"], "mister-port")
            self.assertEqual(row["source"], {"repo": FORK, "commit": commit, "upstream_repo":
                                             "https://github.com/MiSTer-devel/NES_MiSTer", "upstream_commit": upstream})
            self.assertEqual(row["license"], "(BSD-3-Clause AND GPL-3.0-or-later AND MIT) AND GPL-3.0-or-later")
            self.assertEqual((row["release_scope"], row["homepage"], row["credits"][1]), ("v2", FORK, "Sorgelig"))
            self.assertEqual(row["compatibility"], {"platform": "de25_nano", "programming_profile": cores.PROGRAMMING_PROFILE})
            bare = mister_port.fetch(FORK, commit, Path(tmp) / "cache")
            tree = mister_port.export(bare, commit, Path(tmp) / "tree")
            self.assertFalse((tree / "sys").exists())
            self.assertTrue((tree / "rtl/t65/T65.vhd").is_file())

    def test_rewritten_mirror_names_the_real_upstream_commit(self):
        with tempfile.TemporaryDirectory() as tmp:
            git(tmp, "init", "-q", "-b", "master")
            git(tmp, "config", "user.name", "t")
            git(tmp, "config", "user.email", "t@example.invalid")
            real = "c" * 40
            for message, expected in ((f"Add a pad\n\nFES-Upstream-Commit: {real}", real),
                                      (f"FES-Upstream-Commit: {real}\n\nQuoted, not the last line", None)):
                git(tmp, "commit", "-q", "--allow-empty", "-m", message)
                base = git(tmp, "rev-parse", "HEAD")
                git(tmp, "update-ref", "refs/fork/master", base)
                git(tmp, "commit", "-q", "--allow-empty", "-m", "port work")
                self.assertEqual(mister_port.upstream_commit(tmp, "HEAD", "master"), expected or base)

    def test_pin_must_be_on_the_fes_branch(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            commit, _ = forks.make("NES_MiSTer", port_files(), port_branch=False)
            with self.assertRaisesRegex(mister_port.PortError, "fes branch|no commit"):
                mister_port.fetch(FORK, commit, Path(tmp) / "cache")

    def test_unpublishable_port_has_no_row(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            commit, _ = forks.make("NES_MiSTer", port_files(**{"gpl.txt": None}))
            port = cores.Port("mister.nes", FORK, commit, ("de25-nano",), "v2")
            with self.assertRaisesRegex(ValueError, "licence gate"):
                cores.fetch_catalog_row(port, Path(tmp) / "cache")


class ProducerTest(unittest.TestCase):
    def setUp(self):
        sys.path.insert(0, str(ROOT / "sources/misteross"))
        self.addCleanup(sys.path.remove, str(ROOT / "sources/misteross"))
        import importlib
        self.producer = importlib.import_module("boards.de25nano.producers.build_mister_port_package")

    def test_prepare_exports_and_checks_the_pin(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            commit, upstream = forks.make("NES_MiSTer", port_files())
            source = self.producer.prepare("mister.nes", FORK, commit, Path(tmp) / "work", cache_root=Path(tmp) / "c")
            self.assertEqual((source.project, source.upstream_commit), ("NES", upstream))
            self.assertEqual(source.provenance()["license"], "BSD-3-Clause AND GPL-3.0-or-later AND MIT")
            self.assertFalse((source.tree / "sys").exists())
            fields = source.manifest_fields()
            self.assertEqual(fields["version"], source.metadata.get("version_label") or "0.0.0-g" + commit[:12])
            self.assertTrue(fields["name"] and fields["description"])
            table = source.manifest_source()
            self.assertEqual((table["license"], table["revision"], table["upstream_revision"]),
                             ("(BSD-3-Clause AND GPL-3.0-or-later AND MIT) AND GPL-3.0-or-later", commit, upstream))
            self.assertIn(f"Source: {FORK} at {commit}", table["notice"])
            self.assertIn("shell (sys/, derived from Template_MiSTer): GPL-3.0-or-later", table["notice"])
            with self.assertRaises(self.producer.BuildError):
                self.producer.prepare("mister.snes", FORK, commit, Path(tmp) / "work2", cache_root=Path(tmp) / "c")

    def test_shared_fork_selects_one_project_for_catalog_and_build(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            root = Path(tmp)
            commit, upstream = forks.make("NES_MiSTer", shared_files())
            git(root / "NES_MiSTer.git", "config", "uploadpack.allowFilter", "true")
            rows = "".join(RegistryTest.ROW.replace("mister.nes", name).replace("a" * 40, commit)
                           for name in ("mister.cps1", "mister.cps2"))
            cache = root / "cache"
            ports, _ = cores.check(RegistryTest().registry(tmp, rows), cache_root=cache)
            for port in ports:
                row = cores.fetch_catalog_row(port, cache)
                self.assertTrue(row["label"].startswith(port.core_id))
                self.assertEqual(row["source"]["upstream_commit"], upstream)
                source = self.producer.prepare(port.core_id, FORK, commit, root / port.name, cache_root=cache)
                self.assertEqual((source.core_id, source.commit), (port.core_id, commit))
                self.assertIn(port.core_id, (source.tree / "rtl/nes.v").read_text())
                self.assertIn(port.core_id, (source.tree / "fes/signoff.toml").read_text())
                self.assertFalse((source.tree / "sys").exists())
                self.assertFalse((source.tree / "upstream.v").exists())
                self.assertFalse((source.tree / "fes/ports").exists())
            bare = cache / "mister-ports/NES_MiSTer.git"
            blob = git(bare, "rev-parse", commit + ":upstream.v")
            self.assertIn("?" + blob, git(bare, "rev-list", "--objects", "--missing=print", commit))
            for bad in ("mister.missing", "mister.cps1/.."):
                with self.assertRaises(self.producer.BuildError):
                    self.producer.prepare(bad, FORK, commit, root / "bad", cache_root=cache)

    def test_shared_fork_cannot_use_another_projects_licence_record(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            files = shared_files()
            files["fes/ports/mister.cps2/fes/licenses.json"] = "{}"
            commit, _ = forks.make("NES_MiSTer", files)
            with self.assertRaisesRegex(self.producer.BuildError, "stale"):
                self.producer.prepare("mister.cps2", FORK, commit, Path(tmp) / "work", cache_root=tmp)

    def test_stale_licence_record_stops_the_build(self):
        with tempfile.TemporaryDirectory() as tmp, LocalForks(tmp) as forks:
            stale = json.dumps({"format": 1}) + "\n"
            commit, _ = forks.make("NES_MiSTer", port_files(**{"fes/licenses.json": stale}))
            with self.assertRaisesRegex(self.producer.BuildError, "stale"):
                self.producer.prepare("mister.nes", FORK, commit, Path(tmp) / "w", cache_root=Path(tmp) / "c")

    def test_check_refuses_what_the_shell_or_the_signoff_table_refuses(self):
        from boards.de25nano.scanout import machine_findings
        source = types.SimpleNamespace(tree=Path("/port"), core_id="mister.nes", repo=FORK, commit="a" * 40)
        accepts = types.SimpleNamespace(check_port=lambda tree: [], check_reviewed=lambda tree, core_id: [])
        refuses = types.SimpleNamespace(check_port=lambda tree: ["NES.sdc:4: needs review", "no reconfig"],
                                        check_reviewed=lambda tree, core_id: ["not reached"])
        unreviewed = types.SimpleNamespace(
            check_port=lambda tree: [],
            check_reviewed=lambda tree, core_id: ["the core drives SDRAM_* and has no reviewed fes/sdram.toml"])
        with mock.patch.object(self.producer, "shell", return_value=accepts), \
                mock.patch.object(machine_findings, "port_table_bytes", return_value=None):
            self.producer.check(source)
        with mock.patch.object(self.producer, "shell", return_value=refuses), \
                mock.patch.object(machine_findings, "port_table_bytes", return_value=None):
            with self.assertRaisesRegex(self.producer.BuildError, "NES.sdc:4: needs review; no reconfig"):
                self.producer.check(source)
        with mock.patch.object(self.producer, "shell", return_value=unreviewed), \
                mock.patch.object(machine_findings, "port_table_bytes", return_value=None):
            with self.assertRaisesRegex(self.producer.BuildError, "has no reviewed fes/sdram.toml"):
                self.producer.check(source)
        broken = self.producer.BuildError("mister.nes table must be version 1")
        with mock.patch.object(self.producer, "shell", return_value=accepts), \
                mock.patch.object(machine_findings, "port_table_bytes", return_value=b"version = 1\n"), \
                mock.patch.object(machine_findings, "port_bases", side_effect=broken):
            with self.assertRaisesRegex(self.producer.BuildError, "table must be version 1"):
                self.producer.check(source)

    def test_producer_exposes_de25_execution_and_accepts_bundle_flags(self):
        from boards.de25nano.producers import build_menu_package
        from boards.de25nano.mister_shell import build as shell_build
        import bundle

        self.assertIs(self.producer.execution_environment, build_menu_package.execution_environment)
        self.assertIs(self.producer.execution_inputs, build_menu_package.execution_inputs)

        calls = []
        shell_build.producer_main(
            ["--identity-version", "2", "--package-output", "/tmp/pkg"],
            port_build=lambda **options: calls.append(options) or "/tmp/pkg/out",
        )
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["package_output"], Path("/tmp/pkg"))

        fake_source = types.SimpleNamespace(provenance=lambda: {
            "repo": FORK,
            "commit": "a" * 40,
            "upstream_repo": "https://github.com/MiSTer-devel/NES_MiSTer",
            "upstream_commit": "b" * 40,
            "license": "GPL-3.0-or-later",
            "licenses_sha256": "c" * 64,
        })
        fake_shell = types.SimpleNamespace(
            create_build_record=lambda root, repo, rev, ids, exec_in, cap, *, port, identity_version: json.dumps({
                "parameters": {"port_" + k: v for k, v in port.provenance().items()},
            }).encode(),
        )
        cache_dir = Path("/tmp/explicit-cache")
        with mock.patch.dict(os.environ, {}, clear=True), \
                mock.patch.object(self.producer, "_CACHE_ROOT", None), \
                mock.patch.object(self.producer, "prepare", return_value=fake_source) as mock_prepare, \
                mock.patch.object(self.producer, "shell", return_value=fake_shell):
            record = self.producer.create_build_record(
                ROOT / "sources/misteross", "https://github.com/fes-system/fes", "d" * 40,
                {"quartus": "26.3"}, {"toolchain": "quartus"},
                port_core_id="mister.nes", port_repo=FORK, port_commit="a" * 40,
                cache_root=cache_dir,
            )
            self.assertIn(b'"port_commit"', record)
            mock_prepare.assert_called_once()
            self.assertEqual(mock_prepare.call_args.kwargs["cache_root"], cache_dir)

        with tempfile.TemporaryDirectory() as tmp:
            registry = RegistryTest().registry(tmp, RegistryTest.ROW)
            recipe = recipes.load_recipes(board="de25-nano", cores_path=registry)["mister.nes"]
            source = Path(tmp) / "src"
            source.mkdir()
            (source / "build").mkdir()
            with mock.patch.object(bundle, "_de25_license_arguments", return_value=[]), \
                    mock.patch.object(bundle.subprocess, "run") as mock_run:
                bundle._build_package(source, recipe=recipe, env={})
            cmd = [str(part) for part in mock_run.call_args.args[0]]
            self.assertEqual(
                cmd[cmd.index("--identity-version"):],
                ["--identity-version", "2", "--port-core-id", "mister.nes", "--port-repo", FORK, "--port-commit", "a" * 40],
            )


NES_TOP = """module emu;
localparam CONF_STR = {
	"NES;SS3E000000:200000,UART31250,MIDI;",
	"FS,NESFDSNSF;",
	"H1F2,BIN,Load FDS BIOS;",
	"-;",
	"O[72:70],System Type,Auto,NTSC,PAL,Dendy,Vs.;"
};
endmodule
"""


class PortInitTest(unittest.TestCase):
    def setUp(self):
        sys.path.insert(0, str(ROOT / "sources/misteross"))
        self.addCleanup(sys.path.remove, str(ROOT / "sources/misteross"))
        import importlib
        self.init = importlib.import_module("scripts.port_init")

    def test_conf_str_seeds_name_and_media(self):
        entries = self.init.conf_str(NES_TOP)
        self.assertEqual(entries[0], "NES")
        self.assertEqual(self.init.media_extensions(entries), [".nes", ".fds", ".nsf"])
        self.assertEqual(self.init.media_extensions(["X", "H1F2,BIN,Load", "P1FC3,PAL,Palette"]), [])
        self.assertEqual(self.init.media_extensions(["GAMEBOY", "FS1,GBCGB BIN,Load ROM"]), [".gbc", ".gb", ".bin"])
        self.assertEqual(self.init.media_extensions(["COCO2", "-", "S0,DSKJVC,Drive 0", "S1,DSK,Drive 1", "H1S2,VHD,Disk",
                                                     "F1,CCCROM,Load", "F2,CAS,Tape"]), [".dsk", ".jvc", ".ccc", ".rom"])

    def test_init_scaffolds_a_fork_and_never_overwrites(self):
        with tempfile.TemporaryDirectory() as tmp:
            files = port_files(**{"NES.sv": GPL3_HEADER + NES_TOP, "fes/port.toml": None, "NES.qpf": ""})
            write_tree(tmp, files)
            written, record = self.init.init(tmp, "mister.nes", "https://github.com/MiSTer-devel/NES_MiSTer",
                                             default_licence="GPL-3.0-or-later")
            metadata = mister_port.parse_metadata((Path(tmp) / "fes/port.toml").read_text(), core_id="mister.nes")
            self.assertEqual((metadata["label"], metadata["media_profile"]["extensions"]), ("NES", [".nes", ".fds", ".nsf"]))
            self.assertEqual(record["problems"], [])
            for workflow in ("fes-port-ci.yml", "fes-port-sync.yml", "fes-port-pin.yml"):
                self.assertIn("fes-system/fes/.github/workflows/port-",
                              (Path(tmp) / ".github/workflows" / workflow).read_text())
            self.assertEqual(port_licenses.check(tmp, "NES")["expression"], record["expression"])
            self.assertIn("`master` is a pure mirror", (Path(tmp) / "AGENTS.md").read_text())
            self.assertEqual((Path(tmp) / "CLAUDE.md").read_text(), "@AGENTS.md\n")
            ci = self.init.ci_workflow("port-workflows-v9")
            self.assertIn("port-ci.yml@port-workflows-v9\n    with:\n      fes_ref: port-workflows-v9\n", ci)
            with self.assertRaisesRegex(mister_port.PortError, "family_id, system"):
                mister_port.validate_tree(tmp)
            (Path(tmp) / "fes/README.md").write_text("mine\n")
            again, _ = self.init.init(tmp, "mister.nes", "https://github.com/MiSTer-devel/NES_MiSTer")
            self.assertEqual((Path(tmp) / "fes/README.md").read_text(), "mine\n")
            self.assertEqual(again, [str(Path(tmp) / port_licenses.RECORD)])


class PortCiSparseTest(unittest.TestCase):
    def test_port_ci_sparse_checkout_loads_its_tools(self):
        """port-ci.yml runs fes tools from a sparse checkout; every file they load must be in it."""
        workflow = (ROOT / ".github/workflows/port-ci.yml").read_text()
        block = workflow.split("sparse-checkout: |\n", 1)[1]
        dirs = []
        for line in block.splitlines():
            if not line.startswith(" " * 12) or not line.strip():
                break
            dirs.append(line.strip())
        self.assertIn("sources/misteross/boards/de25nano", dirs)
        tools = ["sources/misteross/scripts/mister_port.py",
                 "sources/misteross/scripts/port_licenses.py",
                 "sources/misteross/boards/de25nano/mister_shell/build.py"]
        for tool in tools:
            self.assertIn(f".fes-tools/{tool}", workflow)
        with tempfile.TemporaryDirectory() as tmp:
            for rel in dirs:
                subprocess.run(["cp", "-r", "--parents", rel, tmp], cwd=ROOT, check=True)
            for tool in tools:
                result = subprocess.run([sys.executable, str(Path(tmp) / tool), "--help"],
                                        capture_output=True, text=True, cwd=tmp)
                self.assertEqual(result.returncode, 0, f"{tool}: {result.stderr[-2000:]}")


class PinTest(unittest.TestCase):
    def test_shared_fork_has_one_pin_and_moves_every_row_together(self):
        with tempfile.TemporaryDirectory() as tmp:
            sibling = RegistryTest.ROW.replace("mister.nes", "mister.snes")
            path = RegistryTest().registry(tmp, RegistryTest.ROW + "# keep me\n" + sibling)
            self.assertTrue(cores.move_pin(FORK, "b" * 40, path))
            self.assertEqual([p.commit for p in cores.load(path)], ["b" * 40] * 2)
            self.assertIn("# keep me", path.read_text())
            self.assertFalse(cores.move_pin(FORK, "b" * 40, path))
            path.write_text(path.read_text().replace("b" * 40, "c" * 40, 1))
            with self.assertRaisesRegex(ValueError, "same commit"):
                cores.load(path)

    def test_move_pin_edits_one_row_and_keeps_comments(self):
        with tempfile.TemporaryDirectory() as tmp:
            rows = RegistryTest.ROW + "# keep me\n\n" + RegistryTest.ROW.replace("mister.nes", "mister.gb").replace(
                "NES_MiSTer", "Gameboy_MiSTer")
            path = RegistryTest().registry(tmp, rows)
            self.assertTrue(cores.move_pin(FORK, "b" * 40, path))
            self.assertEqual([p.commit[0] for p in cores.load(path)], ["b", "a"])
            self.assertIn("# keep me", path.read_text())
            self.assertFalse(cores.move_pin(FORK, "b" * 40, path))
            with self.assertRaises(ValueError):
                cores.move_pin("https://github.com/fes-system/SNES_MiSTer", "c" * 40, path)


class NightlySpecTest(unittest.TestCase):
    def test_port_rows_cannot_also_be_in_the_official_spec(self):
        with tempfile.TemporaryDirectory() as tmp:
            spec = Path(tmp) / "official.toml"
            spec.write_text('publisher_id = "org.fes.official"\nchannel = "stable"\n\n[[cores]]\n'
                            'core_id = "mister.nes"\n[cores.compatibility]\nplatform = "de25_nano"\n')
            cells = {("de25_nano", "mister.nes"): {"archive": "/a.fcore"}}
            with self.assertRaisesRegex(ValueError, "ports take their catalog row"):
                nightly_catalog.nightly_spec(spec, cells, [{"core_id": "mister.nes",
                                                            "compatibility": {"platform": "de25_nano"}}])
            spec.write_text(spec.read_text().replace("mister.nes", "fes.zx81"))
            cells[("de25_nano", "fes.zx81")] = {"archive": "/z.fcore"}
            out, _ = nightly_catalog.nightly_spec(spec, cells, [{"core_id": "mister.nes",
                                                                 "compatibility": {"platform": "de25_nano"}}])
            self.assertEqual({(r["core_id"], r["archive"]) for r in out["cores"]},
                             {("fes.zx81", "/z.fcore"), ("mister.nes", "/a.fcore")})


if __name__ == "__main__":
    unittest.main()
