set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -max 2.790 [get_ports {SDRAM_DQ[*]}]
set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -min -0.710 [get_ports {SDRAM_DQ[*]}]
