# DE10-Nano diagnostic. The system, HDMI and I2S clocks are independent
# PLLs. Crossings use the presenter, plane bridge and audio handshakes.
create_clock -name FPGA_CLK1_50 -period 20.000 [get_ports {FPGA_CLK1_50}]
derive_pll_clocks
derive_clock_uncertainty
set_clock_groups -asynchronous \
    -group [get_clocks {*system_clock*}] \
    -group [get_clocks {*video_clock*}] \
    -group [get_clocks {*sound_clock*}]
