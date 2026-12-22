
# DDRAM on the board's FPGA-only LPDDR4 (fes_mister_lpddr.v, a port with
# fes/ddram.toml). The core's DDRAM_* and the memory controller's AXI4 port
# share DDRAM_CLK, so every path between them is timed. What crosses is three
# levels, each one launch register into one first synchronizer stage: the
# shell's hold and its answer, and the calibration result, which rises once
# after configuration. The controller's own constraints come with its IP.
foreach {label source head} {
    lpddr_flush {ddram|flush_source} {ddram|flush_sync[0]}
    lpddr_drained {ddram|drained_source} {ddram|drained_sync[0]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
        error "DE25 MiSTer shell $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}
set lpddr_calibrated [get_registers {fpga_ddr|calibration|r_cal_done_rst_n*}]
set lpddr_calibrated_d [get_pins -compatibility_mode -nocase "${base}|ddram|calibrated_sync[0]|d"]
if {[get_collection_size $lpddr_calibrated] == 0 || [get_collection_size $lpddr_calibrated_d] != 1} {
    error "DE25 MiSTer shell LPDDR4 calibration synchronizer endpoints changed"
}
set_false_path -from $lpddr_calibrated -to $lpddr_calibrated_d
