# Board SDRAM uses the 50 MHz reference and the common DE25 inverted-clock
# PHY. Both wave bridge clock domains are related and remain timed.
set wave_clock_in [get_ports CLOCK0_50]
set wave_clock_out [get_ports DRAM_CLK]
if {[get_collection_size $wave_clock_in] != 1 || [get_collection_size $wave_clock_out] != 1} {
    error "AICA SDRAM clock pins changed"
}
create_generated_clock -name DRAM_CLK -source $wave_clock_in -invert $wave_clock_out

# ISSI IS42/45VM16320G Rev. 0A, Table 11: the common DE25 PHY's worst-grade
# command/address/data setup and hold, plus CL2 access and read-data hold.
set wave_outputs [get_ports {DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n
    DRAM_LDQM DRAM_UDQM DRAM_DQ[*]}]
set wave_data [get_ports {DRAM_DQ[*]}]
if {[get_collection_size $wave_outputs] != 39 || [get_collection_size $wave_data] != 16} {
    error "AICA SDRAM data or command pins changed"
}
set_output_delay -clock DRAM_CLK -max 2.000 $wave_outputs
set_output_delay -clock DRAM_CLK -min -1.000 $wave_outputs
set_input_delay -clock DRAM_CLK -max 8.000 $wave_data
set_input_delay -clock DRAM_CLK -min 2.100 $wave_data

# Only the asynchronous clear pins of the dedicated release chain.
# The chain's output and the request, reply and payload paths stay timed.
set wave_reset_pins [get_pins -compatibility_mode -nocase -nowarn {dreamcast_guest|wave_reset|sync_regs*|clrn}]
if {[get_collection_size $wave_reset_pins] == 0} {
    set wave_reset_pins [get_pins -compatibility_mode -nocase -nowarn {dreamcast_guest|wave_reset|sync_regs*|aclr}]
}
if {[get_collection_size $wave_reset_pins] != 2} {
    error "Expected two asynchronous reset pins for the AICA SDRAM release chain"
}
set_false_path -to $wave_reset_pins
