# Evidence only, on a dedicated private copy of the exact fitted project.
load_package sta
if {[llength $quartus(args)] != 2} {error "need project and new output"}
lassign $quartus(args) project output
set base {dreamcast_guest|console|machine|pvr_display|soft_reset[1]}
set data {dreamcast_guest|console|machine|pvr_display|write_data[1]}
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set replica "${base}~DUPLICATE"
set output [file normalize $output]
if {[file exists $output]} {error "output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
proc node {value} {return [get_node_info -name $value]}
proc emit {stream args} {puts $stream [join $args "\t"]}
proc exact_reg {name} {
    set hit {}
    foreach_in_collection r [get_registers -nowarn $name] {
        if {[node $r] eq $name} {lappend hit $r}
    }
    if {[llength $hit]!=1} {error "missing/ambiguous literal register $name"}
    return [lindex $hit 0]
}
set stream [open [file join $output proof.tsv] w]
set seen {}
foreach_in_collection r [get_registers -nowarn "${base}*"] {lappend seen [node $r]}
set regs_seen [lsort $seen]
if {$regs_seen ne [list $base] && $regs_seen ne [list $base $replica]} {error "unexpected wet reset replicas $seen"}
emit $stream inventory {*}$regs_seen
set h [get_clocks $holly]
if {[get_collection_size $h]!=1 || [get_clock_info -name $h] ne $holly ||
    abs([get_clock_info -period $h]-10.0)>0.002} {error "wrong Holly timing clock"}
emit $stream clock $holly [get_clock_info -period $h] [string trim [get_clock_info -waveform $h]]
set aps [get_pins -compatibility_mode -nocase {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
if {![get_collection_size $aps]} {error "empty physical async pin census"}
foreach name $regs_seen {
    set r [exact_reg $name]
    set regs($name) $r
    set d_pin [get_pins -compatibility_mode -nocase -nowarn "$name|d"]
    set pins {}
    foreach_in_collection dp $d_pin {lappend pins [node $dp]}
    if {$pins ne [list "$name|d"]} {error "missing/ambiguous physical D pin $name: $pins"}
    set d_pins($name) $d_pin
    set cell [get_node_info -cell $r]
    emit $stream cell $name [get_cell_info -wysiwyg_type $cell]
    set clocks {}
    foreach_in_collection c [get_clocks -nowarn -of_objects $r] {lappend clocks [get_clock_info -name $c]}
    if {$clocks ne [list $holly]} {error "unexpected reset register clock $name: $clocks"}
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        foreach_in_collection driver [get_fanins $pin] {
            emit $stream root $name [get_pin_info -suffix $pin] [node $driver]
        }
    }
    foreach_in_collection peer [get_fanins $r] {emit $stream from $name [node $peer]}
    foreach_in_collection peer [get_fanouts $r] {emit $stream to $name [node $peer]}
    set async [get_fanouts -through $aps $r]
    emit $stream async $name [get_collection_size $aps] [get_collection_size $async]
    foreach_in_collection peer $async {emit $stream async-load $name [node $peer]}
}
flush $stream
proc timing {stream corner role name kind args} {
    set paths [get_timing_paths -$kind {*}$args -npaths 1]
    if {[get_collection_size $paths]!=1} {error "missing $corner $role $name $kind"}
    foreach_in_collection path $paths {
        set points {}
        foreach_in_collection point [get_path_info -arrival_points $path] {
            set ref [get_point_info -node $point]
            if {$ref ne ""} {lappend points [node $ref]}
        }
        emit $stream path $corner $role $name $kind \
            [node [get_path_info -from $path]] [node [get_path_info -to $path]] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] \
            [get_path_info -slack $path] [join $points ";"]
    }
}
set src [exact_reg $data]
set models {}
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach name $regs_seen {
        set r $regs($name)
        foreach kind {setup hold} {
            timing $stream $model from $name $kind -from $r
            timing $stream $model to $name $kind -to $r
            timing $stream $model data $name $kind -from $src -to $d_pins($name)
        }
    }
    flush $stream
}
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected fitted corner inventory"
}
close $stream
delete_timing_netlist
project_close
