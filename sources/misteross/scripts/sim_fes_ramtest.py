# SPDX-License-Identifier: GPL-2.0-or-later
"""Simulate the RAM tester against the SDRAM addon and HPS DDR models."""

import os
import shutil
import subprocess
import sys
from pathlib import Path

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts.verilator_waivers import lint_config

ROOT = Path(__file__).resolve().parents[1]
CORE = ROOT / "cores" / "fes-ramtest"
COMMON = ROOT / "cores" / "fes-common"
VERILATOR = os.environ.get("VERILATOR", "verilator")
# Every rate the tester builds (top.v's RAM_MHZ table).
RATES = (50, 100, 120, 133, 143, 167)
# top.v's 100 MHz read sample time, after the chip edge that launches a word.
SAMPLE_100_PS = 14167


def pattern_counts() -> None:
    """The pattern table includes a mismatch on the final word."""
    output = ROOT / "build" / "fes-ramtest-pattern-count"
    output.mkdir(parents=True, exist_ok=True)
    sources = [
        CORE / "rtl" / "mem_channel.v",
        CORE / "rtl" / "pattern_latch.v",
        CORE / "sim" / "pattern_count_bench.v",
        CORE / "sim" / "pattern_count_tb.cpp",
    ]
    subprocess.run(
        [
            VERILATOR, *lint_config(VERILATOR), "--cc", "--exe", "--build", "--top-module", "pattern_count_bench",
            "-Wall", "-Wno-DECLFILENAME", "-Wno-PINCONNECTEMPTY",
            "-Wno-UNUSEDSIGNAL", "-Wno-UNUSEDPARAM", "-Wno-BLKSEQ",
            "-Mdir", str(output),
            "-o", "sim",
            *map(str, sources),
        ],
        check=True,
    )
    subprocess.run([str(output / "sim")], check=True)


def latency_stats() -> None:
    """Latency percentiles match a reference model of the histogram."""
    output = ROOT / "build" / "fes-ramtest-latency-stats"
    output.mkdir(parents=True, exist_ok=True)
    subprocess.run(
        [
            VERILATOR, *lint_config(VERILATOR), "--cc", "--exe", "--build", "--top-module", "lat_stats",
            "-GSAMPLES=16'd100",
            "-Wall", "-Wno-DECLFILENAME", "-Wno-PINCONNECTEMPTY",
            "-Wno-UNUSEDSIGNAL", "-Wno-UNUSEDPARAM", "-Wno-BLKSEQ",
            "-Mdir", str(output),
            "-o", "sim",
            str(CORE / "rtl" / "lat_stats.v"), str(CORE / "sim" / "lat_stats_tb.cpp"),
        ],
        check=True,
    )
    subprocess.run([str(output / "sim")], check=True)


def guard_regression() -> str:
    """Run the shared guard test with stable tool paths and no silent skip."""
    env = os.environ.copy()
    # The unittest runs from ROOT; preserve relative PATH entries across chdir.
    env["PATH"] = os.pathsep.join(str(Path(part or ".").resolve())
                                  for part in env.get("PATH", "").split(os.pathsep))
    configured = env.get("VERILATOR", "verilator")
    resolved = shutil.which(configured, path=env["PATH"])
    if not resolved:
        raise SystemExit(f"simulation requires executable: {configured}")
    for tool in ("make", "c++"):
        if not shutil.which(tool, path=env["PATH"]):
            raise SystemExit(f"simulation requires executable: {tool}")
    env["VERILATOR"] = str(Path(resolved).resolve())
    env["FES_HPS_DDR_GUARD_REQUIRED"] = "1"
    subprocess.run([sys.executable, "-m", "unittest", "-v", "tests.test_fes_hps_ddr_guard"],
                   cwd=ROOT, env=env, check=True)
    return env["VERILATOR"]


def main() -> None:
    if os.environ.get("FES_TOOLCHAIN_CACHE_ROOT"):
        raise SystemExit("simulation refuses a shared toolchain cache")
    global VERILATOR
    VERILATOR = guard_regression()
    pattern_counts()
    latency_stats()
    output = ROOT / "build" / "fes-ramtest-sim"
    output.mkdir(parents=True, exist_ok=True)
    controller = [COMMON / "rtl" / "sdram" / "fes_sdram.v",
                  COMMON / "rtl" / "sdram" / "fes_sdram_de10.v",
                  COMMON / "sim" / "sdram" / "fes_sdram_chip.v",
                  COMMON / "sim" / "sdram" / "sdram_board_return.v"]
    # fes_sdram's own waivers, for a Verilator that knows their rules.
    waivers = [COMMON / "sim" / "sdram" / "verilator.vlt"] if lint_config(VERILATOR) else []
    # The byte preflight through fes_sdram_de10 and a timing-checking chip at
    # every rate the tester builds, with the board's word placed on the rate's
    # read sample time. At 100 MHz a controller built to sample a clock early
    # or a clock late must fail with a read mismatch.
    byte_cases = [(mhz, None, None) for mhz in RATES] + [
        (100, SAMPLE_100_PS - 10000, "step="),
        (100, SAMPLE_100_PS + 10000, "step="),
    ]
    for mhz, phy_sample, signature in byte_cases:
        byte_output = output / (f"byte-{mhz}" if phy_sample is None else f"byte-{mhz}-phy-{phy_sample}")
        byte_output.mkdir(exist_ok=True)
        subprocess.run([
            VERILATOR, *lint_config(VERILATOR), "--cc", "--exe", "--build", "--top-module", "byte_bench",
            "-Wall", "-Wno-DECLFILENAME", "-Wno-PINCONNECTEMPTY", "-Wno-UNUSEDSIGNAL",
            "-Wno-UNUSEDPARAM", "-Wno-BLKSEQ", f"+define+RAM_MHZ={mhz}", "-CFLAGS", f"-DRAM_MHZ={mhz}",
            *(() if phy_sample is None else (f"-GPHY_READ_SAMPLE_PS={phy_sample}",)),
            "-Mdir", str(byte_output), "-o", "sim",
            *map(str, [*waivers, CORE / "rtl" / "sdram_byte_lane.v", *controller,
                       CORE / "sim" / "board_models.v", CORE / "sim" / "altiobuf_model.v",
                       CORE / "sim" / "byte_bench.v", CORE / "sim" / "byte_tb.cpp"]),
        ], check=True)
        if phy_sample is None:
            subprocess.run([str(byte_output / "sim")], check=True)
            continue
        result = subprocess.run([str(byte_output / "sim")], capture_output=True, text=True)
        if result.returncode == 0 or signature not in result.stderr:
            raise RuntimeError(f"byte negative control (sample {phy_sample} ps) did not fail as expected: "
                               f"{result.stderr}")
        print(f"PASS: a controller built to sample at {phy_sample} ps fails the byte "
              f"preflight ({result.stderr.splitlines()[0]})", flush=True)
    sources = [
        *waivers,
        CORE / "rtl" / "top.v",
        CORE / "rtl" / "mem_channel.v",
        CORE / "rtl" / "sdram_byte_lane.v",
        CORE / "rtl" / "pattern_latch.v",
        CORE / "rtl" / "ram_font.v",
        CORE / "rtl" / "ram_display.v",
        *controller,
        CORE / "rtl" / "ddr_channel.v",
        CORE / "rtl" / "ddr_rates.v",
        CORE / "rtl" / "lat_stats.v",
        CORE / "rtl" / "lat_monitor.v",
        COMMON / "rtl" / "fes_hps_ddr.v",
        COMMON / "rtl" / "fes_hps_ddr_guard.v",
        COMMON / "rtl" / "fes_application_gp.v",
        COMMON / "rtl" / "fes_video_720p.v",
        CORE / "sim" / "bench.v",
        CORE / "sim" / "board_models.v",
        CORE / "sim" / "altiobuf_model.v",
        CORE / "sim" / "hps_ddr_model.v",
        CORE / "sim" / "tb.cpp",
    ]
    # The shipped 100 MHz rate (CAS 2) with the DDR fault matrix, a CAS 3
    # rate, and the 100 MHz build with the core built to sample a clock early
    # or late, which must fail. The benches run on half clocks: they check
    # that the capture edge and read depth meet the word where the board model
    # places it, not the physical IO window.
    top_source = CORE / "rtl" / "top.v"
    variants = (
        (output / "integrated-100", ("+define+RAM_MHZ=100",), "ddr-faults", None),
        (output / "integrated-143", ("+define+RAM_MHZ=143",), "pass", None),
        (output / "integrated-100-phy-early", ("+define+RAM_MHZ=100",), "negative",
         (SAMPLE_100_PS - 10000, "RAMTEST_BYTE_PREFLIGHT_READ_MISMATCH")),
        (output / "integrated-100-phy-late", ("+define+RAM_MHZ=100",), "negative",
         (SAMPLE_100_PS + 10000, "RAMTEST_BYTE_PREFLIGHT_READ_MISMATCH")),
    )
    for build, defines, mode, negative in variants:
        build.mkdir(parents=True, exist_ok=True)
        build_sources = sources
        if negative is not None:
            text = top_source.read_text()
            anchor = f"RAM_RATE_MHZ == 100 ? {SAMPLE_100_PS} :"
            if text.count(anchor) != 1:
                raise RuntimeError("cannot construct the read-sample negative control")
            # Keep the copy's path ending fes-ramtest/rtl/top.v, so the lint
            # waivers that name top.v apply to it as to the original.
            mutated = build / "fes-ramtest" / "rtl" / top_source.name
            mutated.parent.mkdir(parents=True, exist_ok=True)
            mutated.write_text(text.replace(anchor, f"RAM_RATE_MHZ == 100 ? {negative[0]} :"))
            build_sources = [mutated if source == top_source else source for source in sources]
        test_env = os.environ.copy()
        test_env.pop("RAMTEST_DDR_FAULT_CASES", None)
        if mode == "ddr-faults":
            test_env["RAMTEST_DDR_FAULT_CASES"] = "1"
        subprocess.run(
            [
                VERILATOR, *lint_config(VERILATOR), "--cc", "--exe", "--build", "--top-module", "bench",
                "+define+SIM", *defines,
                "-Wall", "-Wno-DECLFILENAME", "-Wno-PINCONNECTEMPTY",
                "-Wno-UNUSEDSIGNAL", "-Wno-UNUSEDPARAM", "-Wno-BLKSEQ",
                f"-I{COMMON / 'generated'}",
                "-Mdir", str(build),
                "-o", "sim",
                *map(str, build_sources),
            ],
            check=True,
        )
        if mode == "negative":
            result = subprocess.run([str(build / "sim")], capture_output=True, text=True, env=test_env)
            if result.returncode == 0 or negative[1] not in result.stderr:
                raise RuntimeError(f"read-sample negative control did not fail as expected: {result.stderr}")
            print(f"PASS: a core built to sample at {negative[0]} ps fails the byte preflight",
                  flush=True)
        elif mode == "ddr-faults":
            result = subprocess.run([str(build / "sim")], capture_output=True, text=True, env=test_env)
            print(result.stdout, end="", flush=True)
            print(result.stderr, end="", file=sys.stderr, flush=True)
            result.check_returncode()
            if "PASS: twelve DDR latency fault and stop cases" not in result.stdout:
                raise RuntimeError("the 100 MHz simulation did not run the DDR fault cases")
        else:
            subprocess.run([str(build / "sim")], check=True, env=test_env)

if __name__ == "__main__":
    main()
