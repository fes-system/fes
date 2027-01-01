load_package sta
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set fd [open ../registers.tsv {WRONLY CREAT EXCL}]
set count 0
foreach_in_collection x [get_registers -nowarn {soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|*}] {
    set n [get_node_info -name $x]
    set cls {}
    foreach_in_collection c [get_clocks -nowarn -of_objects $x] {
        lappend cls [list [get_clock_info -name $c] [get_clock_info -period $c]]
    }
    puts $fd [join [list $n [llength $cls] [join $cls &]] "\t"]
    incr count
}
close $fd
puts "Registers: $count"
if {$count < 1000} {error "missing clock observations"}
delete_timing_netlist
project_close
