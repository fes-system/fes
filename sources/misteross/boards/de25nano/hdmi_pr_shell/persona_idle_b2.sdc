# Stage B2 idle persona CDC exception for diagnostic slot activation
set launches [get_registers {slot_inst|diag_en_q}]
set first_d [get_pins -compatibility_mode -nocase {slot_inst|pix_diag_sync[0]|d}]
if {[get_collection_size $launches] == 1 && [get_collection_size $first_d] == 1} {
    set_false_path -from $launches -to $first_d
}
