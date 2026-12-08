# Exact retained timing netlist only; never alters SDC or the fitted QDB.
load_package sta
if {[llength $quartus(args)] != 2} {error "need project directory and new report directory"}
lassign $quartus(args) project output
set output [file normalize $output]
if {[file exists $output]} {error "need fresh output"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set base {dreamcast_guest|guest_audio}
set pairs {{request request_meta} {acknowledge ack_meta} {source_hold hold_meta}}
for {set bit 0} {$bit < 32} {incr bit} {
    lappend pairs [list [format {held_sample[%d]} $bit] [format {pcm[%d]} $bit]]
}
set models [get_available_operating_conditions]
if {[get_collection_size $models] != 4} {error "expected four corners"}
set index 0
set inv [open [file join $output corners.tsv] w]
foreach_in_collection c $models {
    incr index
    set_operating_conditions $c
    update_timing_netlist
    puts $inv "$index\t[get_operating_conditions_info -display_name $c]"
    foreach pair $pairs {
        lassign $pair a b
        set src [get_registers -nowarn "$base|$a"]
        set snk [get_pins -compatibility_mode -nocase -nowarn "$base|$b|d"]
        foreach item [list $src $snk] expected [list "$base|$a" "$base|$b|d"] {
            if {[get_collection_size $item] != 1} {error "missing $expected"}
            foreach_in_collection n $item {
                if {[get_node_info -name $n] ne $expected} {error "mismatched $expected"}
            }
        }
        foreach {role options} {max {-setup} min {-hold} data {-setup -data_delay}} {
            set res [report_timing {*}$options -from $src -to $snk -npaths 1 \
                -detail path_only -append -file [file join $output "$index-$role.rpt"]]
            if {[lindex $res 0] != 1} {error "missing $index $role $a -> $b"}
        }
    }
}
close $inv
report_exceptions -file [file join $output exceptions.rpt]
report_sdc -ignored -file [file join $output ignored.rpt]
delete_timing_netlist
project_close
