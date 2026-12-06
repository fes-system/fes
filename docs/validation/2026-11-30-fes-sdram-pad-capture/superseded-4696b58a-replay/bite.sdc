set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -max 3.581 [get_ports {SDRAM_DQ[*]}]
set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -min -6.256 [get_ports {SDRAM_DQ[*]}]
