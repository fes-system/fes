# Stage B2 RISC-V PR persona 100 MHz <-> 74.25 MHz CDC constraints inside slot_inst
set base {slot_inst}

# Slot reset crosses once from 100 MHz reset_q into 74.25 MHz pix_reset_sync.
set launches [get_registers "${base}|reset_q"]
set first_d [get_pins -compatibility_mode -nocase "${base}|pix_reset_sync[0]|d"]
if {[get_collection_size $launches] != 1 || [get_collection_size $first_d] != 1} {
    error "Stage B2 RISC-V pixel reset synchronizer endpoints changed"
}
set_false_path -from $launches -to $first_d

# fes_gp_crossing toggles cut only ingress to the 2-stage synchronizers.
foreach {label source head second} {
    gp_request {gp_crossing|request_payload[31]} {gp_crossing|request_sync[0]} {gp_crossing|request_sync[1]}
    gp_reply   {gp_crossing|reply_payload[23]}   {gp_crossing|reply_sync[0]}   {gp_crossing|reply_sync[1]}
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    set next_stage [get_registers "${base}|${second}"]
    if {[get_collection_size $launches] != 1 ||
        [get_collection_size $first_d] != 1 || [get_collection_size $next_stage] != 1} {
        error "Stage B2 RISC-V $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

# Held GP payload bundles remain stable across the toggle flight (< 10 ns).
foreach {label source sink toggle launches_min captures_min} {
    gp_request request_payload machine_gpo 31 31 31
    gp_reply   reply_payload   gpi         23 17 17
} {
    set launches [remove_from_collection [get_registers "${base}|gp_crossing|${source}\[*\]"] \
        [get_registers "${base}|gp_crossing|${source}\[$toggle\]"]]
    set captures [remove_from_collection [get_registers "${base}|gp_crossing|${sink}\[*\]"] \
        [get_registers "${base}|gp_crossing|${sink}\[$toggle\]"]]
    if {[get_collection_size $launches] < $launches_min || [get_collection_size $launches] > 31 ||
        [get_collection_size $captures] < $captures_min || [get_collection_size $captures] > 31} {
        error "Stage B2 RISC-V held $label bundle endpoints changed"
    }
    set_net_delay -max 10.000 -from $launches -to $captures
    set_data_delay 10.000 -from $launches -to $captures
    set_max_skew 10.000 -from $launches -to $captures
    set_max_delay 10.000 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
