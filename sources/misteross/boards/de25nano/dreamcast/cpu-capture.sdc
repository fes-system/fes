# Both window-control clocks are constrained to 100 MHz. Bundles must
# arrive within the shorter whole cycle, with the six sync heads excepted.
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}
# Window control block (fes_de25_hps_window_control).
foreach {label source head expected} {
    window_drained {window_control|drained_source} {window_control|drained_sync[0]} 1
    window_held {window_control|held_source} {window_control|held_sync[0]} 1
    window_fault_request {window_control|fault_request} {window_control|fault_request_sync[0]} 1
    window_fault_ack {window_control|fault_ack} {window_control|fault_ack_sync[0]} 1
    window_granted {window_control|granted} {window_control|granted_sync[0]} 1
    window_clear {window_control|clear_toggle} {window_control|clear_sync[0]} 1
} {
    set launches [get_registers "${base}|${source}"]
    set first_d [get_pins -compatibility_mode -nocase "${base}|${head}|d"]
    if {[get_collection_size $launches] != $expected || [get_collection_size $first_d] != 1} {
        error "DE25 Dreamcast $label synchronizer endpoints changed"
    }
    set_false_path -from $launches -to $first_d
}

foreach {label sources sinks launches_min launches_max captures_min captures_max} {
    window_base {window_control|base_lo[*] window_control|base_lo[*]~DUPLICATE*} {window_control|base_machine[*]} 20 64 20 32
    window_fault_record {window_control|fault_launch[*]} {window_control|machine_fault[*]} 5 5 5 5
} {
    set patterns {}
    foreach name $sources {lappend patterns "${base}|${name}"}
    set launches [get_registers -nowarn $patterns]
    set captures [get_registers -nowarn "${base}|${sinks}"]
    if {[get_collection_size $launches] < $launches_min || [get_collection_size $launches] > $launches_max ||
        [get_collection_size $captures] < $captures_min || [get_collection_size $captures] > $captures_max} {
        error "DE25 Dreamcast held $label bundle endpoints changed"
    }
    set_net_delay -max 9.999 -from $launches -to $captures
    set_data_delay 9.999 -from $launches -to $captures
    set_max_skew 9.999 -from $launches -to $captures
    set_max_delay 9.999 -from $launches -to $captures
    set_min_delay 0.000 -from $launches -to $captures
}
