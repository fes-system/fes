set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -max 4.190 [get_ports {SDRAM_DQ[*]}]
set_input_delay -clock {ram_clock.clocks[0]} -clock_fall -min -4.216 [get_ports {SDRAM_DQ[*]}]
