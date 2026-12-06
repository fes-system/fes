# Bank B calibration exports a single stable status bit from the board
# reference domain. Bound its flight to the first Holly synchronizer stage
# without cutting the original setup/hold path or either clock.
set dc_cal_source [get_registers {dreamcast_guest|calibration|r_cal_done_rst_n*}]
set dc_cal_ingress [get_registers {dreamcast_guest|calibration_sync[0]}]
if {[get_collection_size $dc_cal_source] == 0 || [get_collection_size $dc_cal_ingress] != 1} {
    error "Dreamcast Bank B calibration ready endpoints changed"
}
# The stage's synchronous reset can add a mux. Constrain the whole datapath
# including that logic, not a direct net that the fitted design need not have.
set_data_delay 10.000 -from $dc_cal_source -to $dc_cal_ingress
set_max_skew 10.000 -from $dc_cal_source -to $dc_cal_ingress
