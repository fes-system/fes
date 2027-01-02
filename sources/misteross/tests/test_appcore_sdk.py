#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Tests for the turnkey fes.appcore.v1 SDK, repacker, and format-6 export."""

from __future__ import annotations

import hashlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

MISTEROSS = Path(__file__).resolve().parents[1]
REPO = MISTEROSS.parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.package import core_package as de25_pkg
from boards.de25nano.package import export_core_package as de25_export
from scripts import core_package as root_pkg
from scripts import export_core_package as root_export
from scripts.build_appcore_elf import build_appcore_elf, find_aarch64_cc
from scripts.repack_appcore import repack_package


SAMPLE_C = """
#include "fes_appcore.h"
#include <stdint.h>

static uint32_t g_counter = 7u;
static const char g_tag[] = "SDK_OK";

static int sample_init(fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->shared_mem) {
        return -1;
    }
    uint8_t *dst = (uint8_t *)ctx->shared_mem;
    for (uint32_t i = 0; i < 64u; ++i) {
        dst[i] = 0u;
    }
    uint32_t *words = (uint32_t *)ctx->shared_mem;
    words[0] = g_counter;
    if (ctx->host && ctx->host->log_utf8) {
        ctx->host->log_utf8(g_tag, 6u);
    }
    return 0;
}

static void sample_run(fes_routine_ctx_t *ctx) {
    if (!ctx) return;
    while (!ctx->stop_req || !__atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE)) {
        g_counter++;
    }
}

static uint32_t sample_step(fes_routine_ctx_t *ctx, uint64_t now_cntpct) {
    (void)ctx;
    (void)now_cntpct;
    return FES_STEP_DID_WORK;
}

static void sample_quiesce(fes_routine_ctx_t *ctx) {
    (void)ctx;
}

static const fes_routine_vtable_t g_run_vt = {
    FES_APPCORE_ABI_VERSION,
    0u,
    sample_init,
    sample_run,
    0,
    sample_quiesce,
    0,
};

static const fes_routine_vtable_t g_step_vt = {
    FES_APPCORE_ABI_VERSION,
    0u,
    sample_init,
    0,
    sample_step,
    sample_quiesce,
    0,
};

FES_APPCORE_EXPORT("sdk_run", g_run_vt);
FES_APPCORE_EXPORT("sdk_step", g_step_vt);
"""

BAD_UNDEF_C = """
#include "fes_appcore.h"
extern void external_forbidden_fn(void);
static void bad_run(fes_routine_ctx_t *ctx) {
    (void)ctx;
    external_forbidden_fn();
}
static const fes_routine_vtable_t g_bad_vt = {
    FES_APPCORE_ABI_VERSION, 0u, 0, bad_run, 0, 0, 0,
};
FES_APPCORE_EXPORT("bad_run", g_bad_vt);
"""


def _make_base_fcore(path: Path) -> tuple[bytes, dict]:
    rbf = b"\xde\xad\xbe\xef" * 1024
    fields = {
        "format": 2,
        "core": {
            "id": "fes.sdk-test",
            "name": "SDK Test",
            "description": "Synthetic base package for repack_appcore test",
            "version": "1.0.0",
        },
        "target": {
            "platform": "de25_nano",
            "device": "A5EB013BB23BE4SCS",
            "programming_profile": "de25-core-v2",
        },
        "payload": {
            "file": "core.rbf",
            "size": len(rbf),
            "sha256": hashlib.sha256(rbf).hexdigest(),
        },
        "abi": {"id": "fes.core", "major": 2, "minor": 0},
        "interfaces": [
            {"id": "fes.video.scanout", "major": 1, "minor": 0, "required": True},
        ],
        "build": {
            "id": "112233445566778899aabbccddeeff00",
            "repository": "https://github.com/fes-system/fes",
            "revision": "a" * 40,
            "recipe_sha256": "b" * 64,
            "toolchain": "quartus 26.3",
        },
    }
    manifest = de25_pkg.encode_manifest(fields)
    archive = (
        de25_pkg._ustar_header("manifest.toml", len(manifest))
        + manifest
        + b"\0" * ((-len(manifest)) % 512)
        + de25_pkg._ustar_header("core.rbf", len(rbf))
        + rbf
        + b"\0" * ((-len(rbf)) % 512)
        + b"\0" * 1024
    )
    path.write_bytes(archive)
    return rbf, fields


def _has_aarch64_cc() -> bool:
    try:
        find_aarch64_cc()
        return True
    except FileNotFoundError:
        return False


class AppCoreSDKTests(unittest.TestCase):
    @unittest.skipUnless(_has_aarch64_cc(), "aarch64-linux-gnu-gcc not installed")
    def test_build_validate_and_repack(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-sdk-test-") as td:
            tmp = Path(td)
            src = tmp / "sample.c"
            src.write_text(SAMPLE_C, encoding="utf-8")
            elf_path = tmp / "appcore.elf"
            info = build_appcore_elf([src], elf_path)
            self.assertIn("sdk_run", info["exports"])
            self.assertIn("sdk_step", info["exports"])
            self.assertNotEqual(info["exports"]["sdk_run"]["run"], 0)
            self.assertNotEqual(info["exports"]["sdk_step"]["step"], 0)
            self.assertEqual(info["sha256"], hashlib.sha256(elf_path.read_bytes()).hexdigest())

            # Cross-validate the compiled ELF using the pure-Go FogCast validator if go is present.
            if shutil.which("go"):
                go_prog = tmp / "check_elf.go"
                go_prog.write_text(
                    """package main
import (
    "fmt"
    "os"
    "github.com/fes-system/fes/sources/software/appcore"
)
func main() {
    b, err := os.ReadFile(os.Args[1])
    if err != nil { panic(err) }
    p, err := appcore.ValidateELF(b)
    if err != nil { fmt.Fprintf(os.Stderr, "ValidateELF: %v\\n", err); os.Exit(1) }
    dst := make([]byte, p.MemSpan)
    rel, err := appcore.RelocateELF(p, 0x20000000, dst)
    if err != nil { fmt.Fprintf(os.Stderr, "RelocateELF: %v\\n", err); os.Exit(1) }
    if len(rel.Routines) != 2 { fmt.Fprintf(os.Stderr, "expected 2 routines, got %d\\n", len(rel.Routines)); os.Exit(1) }
    fmt.Println("GO_VALIDATE_OK")
}
""",
                    encoding="utf-8",
                )
                proc = subprocess.run(
                    ["go", "run", str(go_prog), str(elf_path)],
                    cwd=REPO / "sources/FogCast",
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(proc.returncode, 0, proc.stderr + proc.stdout)
                self.assertIn("GO_VALIDATE_OK", proc.stdout)

            # Negative case: undefined symbol must fail link/validation.
            bad_src = tmp / "bad.c"
            bad_src.write_text(BAD_UNDEF_C, encoding="utf-8")
            with self.assertRaises(RuntimeError):
                build_appcore_elf([bad_src], tmp / "bad.elf")

            # Repack onto sealed base package without modifying build.id or core.rbf.
            base_path = tmp / "base.fcore"
            rbf, base_fields = _make_base_fcore(base_path)
            cpu_cfg = {
                "abi": "fes.appcore.v1",
                "slots": {
                    "perf1": {"mode": "exclusive", "routine": "custom:sdk_run", "scanout_role": "presenter"},
                    "perf0": {"mode": "off"},
                    "eff0": {"mode": "pipeline", "routines": ["custom:sdk_step"]},
                },
                "binary": {
                    "scratch_bytes": 65536,
                    "shared_bytes": 65536,
                },
            }
            meta = repack_package(base_path, cpu_cfg, tmp / "out", c_sources=[src])
            self.assertEqual(meta["build_id"], base_fields["build"]["id"])
            self.assertEqual(meta["rbf_sha256"], hashlib.sha256(rbf).hexdigest())
            repacked_path = Path(meta["archive"])
            pkg1 = de25_pkg.read_package(repacked_path)
            pkg2 = root_pkg.read_package(repacked_path)
            self.assertEqual(pkg1.package_id, meta["package_id"])
            self.assertEqual(pkg2.package_id, meta["package_id"])
            self.assertEqual(pkg1.fields["format"], 6)
            self.assertEqual(pkg1.fields["build"]["id"], base_fields["build"]["id"])
            self.assertEqual(pkg1.payload_bytes, rbf)
            self.assertIsNotNone(pkg1.appcore_bytes)

            # Both export_core_package modules must reject missing appcore on [cpu.binary].
            with self.assertRaises(de25_export.PackageExportError):
                de25_export.export_package(pkg1.manifest_bytes, tmp / "missing.rbf", tmp / "exp1")
            with self.assertRaises(root_export.PackageExportError):
                root_export.export_package(pkg1.manifest_bytes, tmp / "missing.rbf", tmp / "exp2")

    def test_export_signatures_accept_appcore(self) -> None:
        import inspect
        self.assertIn("appcore", inspect.signature(de25_export.export_package).parameters)
        self.assertIn("appcore", inspect.signature(root_export.export_package).parameters)

    def test_repack_rejects_format3_firmware_upload_base(self) -> None:
        import json
        with tempfile.TemporaryDirectory(prefix="fes-sdk-fmt3-") as td:
            tmp = Path(td)
            rbf = b"\xde\xad\xbe\xef" * 1024
            rbf_sha = hashlib.sha256(rbf).hexdigest()
            rom_map = json.dumps({
                "format": 1,
                "device": "A5EB013BB23BE4SCS",
                "encoding": de25_pkg.UPLOAD_ENCODING,
                "base_sha256": rbf_sha,
                "source_size": 16384,
            }).encode("utf-8")
            fields = {
                "format": 3,
                "core": {
                    "id": "fes.fmt3-test",
                    "name": "Format 3 Test",
                    "description": "Synthetic format-3 firmware-upload base package",
                    "version": "1.0.0",
                },
                "target": {
                    "platform": "de25_nano",
                    "device": "A5EB013BB23BE4SCS",
                    "programming_profile": "de25-core-v2",
                },
                "payload": {
                    "file": "core.rbf",
                    "size": len(rbf),
                    "sha256": rbf_sha,
                },
                "abi": {"id": "fes.core", "major": 2, "minor": 0},
                "interfaces": [
                    {"id": "fes.fabric.firmware-upload", "major": 1, "minor": 0, "required": True},
                ],
                "rom": {
                    "id": "boot",
                    "role": "firmware",
                    "source_size": 16384,
                    "file": "rom-map.json",
                    "size": len(rom_map),
                    "sha256": hashlib.sha256(rom_map).hexdigest(),
                },
                "build": {
                    "id": "112233445566778899aabbccddeeff00",
                    "repository": "https://github.com/fes-system/fes",
                    "revision": "a" * 40,
                    "recipe_sha256": "b" * 64,
                    "toolchain": "quartus 26.3",
                },
            }
            manifest = de25_pkg.encode_manifest(fields)
            archive = (
                de25_pkg._ustar_header("manifest.toml", len(manifest))
                + manifest
                + b"\0" * ((-len(manifest)) % 512)
                + de25_pkg._ustar_header("core.rbf", len(rbf))
                + rbf
                + b"\0" * ((-len(rbf)) % 512)
                + de25_pkg._ustar_header("rom-map.json", len(rom_map))
                + rom_map
                + b"\0" * ((-len(rom_map)) % 512)
                + b"\0" * 1024
            )
            base_path = tmp / "fmt3.fcore"
            base_path.write_bytes(archive)
            with self.assertRaisesRegex(de25_pkg.PackageError, "format-3 firmware-upload"):
                repack_package(base_path, {"abi": "fes.appcore.v1", "slots": {}}, tmp / "out")


if __name__ == "__main__":
    unittest.main()
