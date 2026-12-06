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
}
