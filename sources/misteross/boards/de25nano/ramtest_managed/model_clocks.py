"""Each DE25 RAM tester model's clocks, its SDRAM read timing, and the reviewed pins that go with them.

The tester owns its machine PLL per model, and each model tests the board SDRAM
at one rate (#2451 S3 Stage B, docs/validation/2026-12-03-fes-sdram-s3b). The
whole tester runs at that rate. One PLL on CLOCK1_50 makes, per model:

- output 0, the machine clock, which also leaves inverted on DRAM_CLK;
- output 1, the audio master clock;
- output 2, the SDRAM read-capture clock: the machine clock's rate,
  capture_ps after it.

For each model:
- hz, mhz and clk_ps: output 0 in Hz, to six decimals, and its period in
  whole ps (the controller's CLK_PS).
- cas: the CAS latency the controller programs.
- read_sample_ps: when the capture clock samples a read word, after the chip
  edge that launches it (fes_sdram_de25's READ_SAMPLE_PS); capture_ps is that
  sample's phase after the machine clock (CAPTURE_PS, output 2's phase).
  Stage B's capture phase rule set them from one check fit per model
  (rows.json): R52 and R100c3 hold their chosen values; R100c2 and R133c3,
  whose windows were empty, keep their check fits' provisional ones.
- audio_mhz: output 1, the audio master clock.
- pll_ip and pll_ip_sha256: the model's PLL IP (ramtest_managed/<pll_ip>).
  scanout/audio_reference.py reviews the audio master against this digest.
- pll_outputs: the PLL outputs the board top wires beside the audio, as
  machine/board.py writes them.
- parent_sha256: the reviewed digest of the Qsys peripheral-subsystem parent
  the model generates. The shared FIFO reset derivation checks it.

A sweep model ("sweep" present) measures the read window on the kit instead
of sampling at one fixed point (sweep_control.v): its capture clock, output 2
of the machine PLL, starts in phase with the machine clock (capture_ps 0, no
read_sample_ps) and moves at run time by whole VCO periods, live, through the
PLL's HVIO reconfiguration bus (capture_step.v), which its IP enables
(gui_en_hvio_reconf) and the board top wires to the tester on the capture
clock (pll_outputs). Its "sweep" holds phase_steps, the phase steps per clock
(one per VCO period: the capture output's C counter), and clock_min and
clock_max, the whole clocks after a READ that the sample may start in. parent_sha256 is None until the
model's parent is generated and reviewed; the board flow refuses such a model.

ramtest_managed/build.py, scanout/audio_reference.py and
scripts/sim_fes_sdram.py read this file, which is in the RAM tester's source
closure only. It holds data alone, so each can load it by path.
"""

# The capture clock leaves the PLL as output 2, the SDRAM conduit's cap_clk.
CAPTURE_OUTPUT = 2
PLL_OUTPUTS = ".outclk_2(machine_sdram_cap_clk),"

# The generated Qsys parent, reviewed at R52 (docs/validation/2026-12-03-fes-sdram-s3b/parent-r52.diff):
# Stage A's parent with the SDRAM conduit's cap_clk input added. No model's clock names a module in it.
PARENT_SHA256 = "ef1886576985f104450e36691e2616c441761fe3bea01489f7423ba760fa62ab"

# A sweep model's capture clock is the machine PLL's output 2, which also
# clocks the PLL's HVIO reconfiguration bus that moves it (machine/board.py).
SWEEP_PLL_OUTPUTS = (".outclk_2(machine_sdram_cap_clk), .core_avl_clk(machine_sdram_cap_clk),"
                     " .core_avl_address(capture_pll_avl_address), .core_avl_read(capture_pll_avl_read),"
                     " .core_avl_readdata(capture_pll_avl_readdata), .core_avl_write(capture_pll_avl_write),"
                     " .core_avl_writedata(capture_pll_avl_writedata),")


def sweep_model(hz, mhz, clk_ps, cas, phase_steps, audio_mhz, pll, pll_sha256):
    return {"hz": hz, "mhz": mhz, "clk_ps": clk_ps, "cas": cas, "capture_ps": 0,
            "sweep": {"phase_steps": phase_steps, "clock_min": cas, "clock_max": cas + 2},
            "audio_mhz": audio_mhz, "pll_ip": f"machine_pll_{pll}.ip", "pll_ip_sha256": pll_sha256,
            "pll_outputs": SWEEP_PLL_OUTPUTS, "parent_sha256": None}


# A fixed-capture model: a sweep model's PHY and PLL with the capture clock's
# phase in the IP and the PHY's sample cell fixed (build.py checks they agree).
def fixed_model(model, capture_ps, clock, phase):
    return dict(model, capture_ps=capture_ps, fixed={"clock": clock, "phase": phase})


MODEL_CLOCKS = {
    # R52, the shipped tester.
    "sdram": {"hz": 52222222, "mhz": "52.222222", "clk_ps": 19148, "cas": 2,
              "read_sample_ps": 21183, "capture_ps": 11609,
              "audio_mhz": "12.287582",
              "pll_ip": "machine_pll_sdram.ip",
              "pll_ip_sha256": "3b72fec2707112bba1cac94ffe00704c9eae524906d1466e7d4a1607f72c4771",
              "pll_outputs": PLL_OUTPUTS, "parent_sha256": PARENT_SHA256},
    # R100c2, with the PC/XT's audio master.
    "sdram100c2": {"hz": 100000000, "mhz": "100.0", "clk_ps": 10000, "cas": 2,
                   "read_sample_ps": 17500, "capture_ps": 2500,
                   "audio_mhz": "12.295082",
                   "pll_ip": "machine_pll_sdram100c2.ip",
                   "pll_ip_sha256": "cec3e16956cbbd1bae648632a8eb07066ec230d95c83f7e9dd468bc2094e3bad",
                   "pll_outputs": PLL_OUTPUTS, "parent_sha256": PARENT_SHA256},
    # R100c3: R100c2's clocks apart from the capture phase.
    "sdram100c3": {"hz": 100000000, "mhz": "100.0", "clk_ps": 10000, "cas": 3,
                   "read_sample_ps": 15583, "capture_ps": 583,
                   "audio_mhz": "12.295082",
                   "pll_ip": "machine_pll_sdram100c3.ip",
                   "pll_ip_sha256": "ff639724484290617b3369a6cab7fab3b93da216f6d4ca9411cba022dac4b475",
                   "pll_outputs": PLL_OUTPUTS, "parent_sha256": PARENT_SHA256},
    # R133c3.
    "sdram133c3": {"hz": 133333333, "mhz": "133.333333", "clk_ps": 7500, "cas": 3,
                   "read_sample_ps": 15500, "capture_ps": 4250,
                   "audio_mhz": "12.280702",
                   "pll_ip": "machine_pll_sdram133c3.ip",
                   "pll_ip_sha256": "4437837fb0b31b5060c10c754e10832917c6ea59166d8e0065038a2cd12639a6",
                   "pll_outputs": PLL_OUTPUTS, "parent_sha256": PARENT_SHA256},
    # Read-window sweeps (#2451 S3, the DE25 SDRAM's IS42VM16320G-6): 100 MHz at
    # CAS 2 and 3 (Quartus Pro 26.3 ip-deploy: VCO 3000 MHz, output 2's C counter
    # 30; the two models share one IP), and 112 MHz at CAS 3, which
    # measures how far the read path closes for MiSTer ports: VCO 2800 MHz with
    # N 1, as the 100 MHz IP has, output 2's C counter 25. The 120 and 126 MHz
    # live sweeps are gone: at those rates a live capture step broke the SDRAM
    # read path on most launches, and a re-init did not recover it
    # (docs/de25-sdram.md); fixed126c3 below stands in for them.
    "sweep100c2": sweep_model(100000000, "100.0", 10000, 2, 30, "12.295082", "sweep100",
                              "8177cd0fa4c3d07ec854606299ca5ae17ce4bb512a120134ee8876a50320bb7a"),
    "sweep100c3": sweep_model(100000000, "100.0", 10000, 3, 30, "12.295082", "sweep100",
                              "8177cd0fa4c3d07ec854606299ca5ae17ce4bb512a120134ee8876a50320bb7a"),
    "sweep112c3": sweep_model(112000000, "112.0", 8928, 3, 25, "12.280702", "sweep112",
                              "e42ed998a636829b3ad2fa5be34a47e3ce8b5b57d83fe35c12cd21e0e0015bd2"),
    # 126 MHz CAS 3 (Archie's SDRAM rate) on a fixed capture phase: the sweep
    # PHY and clocks of a 126 MHz sweep (VCO 3150 MHz, N 1, output 2's C counter
    # 25, so one step is 317.4 ps), with output 2 set 2540 ps (8 VCO periods)
    # after the machine clock in the IP and the PHY sampling clock 4, phase 8:
    # 14443 ps after the DRAM_CLK edge that launches the word, the middle of
    # what the 126 MHz sweeps chose on the kit. Nothing moves it at run time.
    "fixed126c3": fixed_model(sweep_model(126000000, "126.0", 7936, 3, 25, "12.304688", "fixed126",
                                          "404f3902879d36873bbe642fd67a5995d268747dd4f0b1a19fa1826c37cad384"), 2540, 4, 8),
}
