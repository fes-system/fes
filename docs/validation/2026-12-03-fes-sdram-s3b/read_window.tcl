# quartus_sta -t read_window.tcl <project dir> <revision> <out.tsv>
#
# Stage B's capture phase rule, step 1: on one check fit, for every DQ pin and
# every operating condition, the worst setup and hold path from the pin, launched
# by DRAM_CLK, to the read-capture registers, with its slack, launch and
# latch times and data arrival and required times (ns). read_window.py turns
# these into the capture window. Run under the Quartus Pro lease.
set project_dir [lindex $argv 0]
set revision [lindex $argv 1]
set out_path [lindex $argv 2]
cd $project_dir
project_open -revision $revision $revision
create_timing_netlist
read_sdc
update_timing_netlist
set base {soc_inst|subsys_periph|fes_scanout|fes_scanout}
set capture [get_registers "${base}|sdram|phy|dq_capture\[*\]"]
if {[get_collection_size $capture] != 16} {error "capture registers changed"}
set out [open $out_path w]
puts $out [join {condition check pin slack launch latch arrival required from to} "\t"]
foreach condition [get_available_operating_conditions] {
    set_operating_conditions $condition
    update_timing_netlist
    for {set pin 0} {$pin < 16} {incr pin} {
        foreach check {setup hold} {
            # An input path starts at its port; the set_input_delay on it names DRAM_CLK as the launch clock.
            set paths [get_timing_paths -from [get_ports "DRAM_DQ\[$pin\]"] -to $capture -$check -npaths 1]
            if {[get_collection_size $paths] != 1} {error "no $check path from DRAM_DQ\[$pin\] at $condition"}
            foreach_in_collection path $paths {
                set launch_clock [get_clock_info -name [get_path_info $path -from_clock]]
                if {$launch_clock ne "DRAM_CLK"} {error "DRAM_DQ\[$pin\] $check path launched by $launch_clock"}
                puts $out [join [list $condition $check $pin [get_path_info $path -slack] \
                    [get_path_info $path -launch_time] [get_path_info $path -latch_time] \
                    [get_path_info $path -arrival_time] [get_path_info $path -required_time] \
                    [get_node_info -name [get_path_info $path -from]] \
                    [get_node_info -name [get_path_info $path -to]]] "\t"]
            }
        }
    }
}
close $out
delete_timing_netlist
project_close
