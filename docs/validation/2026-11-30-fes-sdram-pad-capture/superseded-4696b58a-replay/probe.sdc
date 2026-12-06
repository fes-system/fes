set_output_delay -clock {ram_clock.clocks[0]} -min 0 [get_ports {SDRAM_CLK}]
set_output_delay -clock {ram_clock.clocks[0]} -max 0 [get_ports {SDRAM_CLK}]
