load_package atoms
if {[llength $quartus(args)] != 2} {error "need project directory and new report directory"}
lassign $quartus(args) project out
set out [file normalize $out]
if {[file exists $out]} {error "output already exists"}
file mkdir $out
cd $project
proc row {args} {global f; puts $f [join $args \t]}
proc tn {n} {get_node_info -name $n}
proc exact {kind name} {
    set hits {}
    foreach_in_collection n [$kind -nowarn $name] {
        if {[tn $n] eq $name} {lappend hits $n}
    }
    if {[llength $hits] != 1} {error "missing/ambiguous $kind $name"}
    lindex $hits 0
}
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set base {dreamcast_guest|console|machine|renderer.select_direct}
set src "${base}~C4_X70_Y21_N0_I3_dff"
set ram {dreamcast_guest|console|vram|video_lines_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a255}
set dst "${ram}~reg0"
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set f [open [file join $out timing.tsv] {WRONLY CREAT EXCL}]
set s [exact get_registers $src]
set d [exact get_registers $dst]
foreach n [list $s $d] {
    set name [tn $n]
    set cell [get_node_info -cell $n]
    row cell $name [get_cell_info -wysiwyg_type $cell]
    foreach_in_collection c [get_clocks -nowarn -of_objects $n] {
        row clock $name [get_clock_info -name $c] [get_clock_info -period $c] [get_clock_info -waveform $c]
    }
    foreach_in_collection p [get_cell_info -in_pins $cell] {
        row pin $name [tn $p] [get_pin_info -suffix $p]
        foreach_in_collection g [get_fanins $p] {row root $name [tn $p] [tn $g]}
    }
    foreach_in_collection x [get_fanins $n] {row from $name [tn $x]}
    foreach_in_collection x [get_fanouts $n] {row to $name [tn $x]}
    foreach_in_collection x [get_fanouts -no_logic $n] {row immediate $name [tn $x]}
}
set models {}
foreach_in_collection condition [get_available_operating_conditions] {
    set_operating_conditions $condition
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $condition]
    lappend models $model
    foreach k {setup hold} {
        set opts [list -$k -from $s -to $d -npaths 1]
        set path [get_timing_paths {*}$opts]
        if {[get_collection_size $path] != 1} {error "missing literal directed path $model $k"}
        foreach_in_collection h $path {
            set src_clock [get_clock_info -name [get_path_info -from_clock $h]]
            set dst_clock [get_clock_info -name [get_path_info -to_clock $h]]
            if {[tn [get_path_info -from $h]] ne $src || [tn [get_path_info -to $h]] ne $dst ||
                $src_clock ne $holly || $dst_clock ne $holly} {error "wrong directed path identity"}
            row timing $model $k $src $dst $src_clock $dst_clock [get_path_info -slack $h]
            foreach phase {arrival required} {
                foreach_in_collection point [get_path_info "-${phase}_points" $h] {
                    set node [get_point_info -node $point]
                    if {$node ne ""} {row point $model $k $phase [tn $node]}
                }
            }
        }
        report_timing {*}$opts -detail full_path -file [file join $out "[llength $models]-$k.rpt"]
    }
}
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected corners"
}
close $f
delete_timing_netlist
project_close

project_open golden_top -revision golden_top
read_atom_netlist -type cmp
proc ai {a k} {get_atom_node_info -node $a -key $k}
proc ap {a p d k} {get_atom_port_info -node $a -port_id $p -type $d -key $k}
proc dump_atom {a} {
    set n [ai $a NAME]
    set type [ai $a TYPE]
    row atom $a $n $type [ai $a LOCATION]
    if {$type eq "FF"} {
        foreach k {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
            row attr $a $k [ai $a $k]
        }
    }
    foreach p [get_atom_iports -node $a] {
        set peer {}; set term {}
        set pair [ap $a $p iport fanin]
        if {[llength $pair]==2} {
            lassign $pair da dp
            set peer [ai $da NAME]
            set term [ap $da $dp oport name]
        } elseif {[llength $pair]} {error "malformed CMP input"}
        row input $a $p [ap $a $p iport type] [ap $a $p iport literal_index] \
            [ap $a $p iport is_logical_gnd] [ap $a $p iport is_logical_vcc] \
            [ap $a $p iport is_inverted] $pair $peer $term
    }
    foreach p [get_atom_oports -node $a] {
        set loads [ap $a $p oport fanout]
        row output $a $p [ap $a $p oport type] [ap $a $p oport name] [llength $loads]
        foreach pair $loads {
            lassign $pair sink ip
            row sink $a $p $sink $ip [ai $sink NAME] [ai $sink TYPE] [ap $sink $ip iport type] [ap $sink $ip iport literal_index]
        }
    }
}
set f [open [file join $out physical.tsv] {WRONLY CREAT EXCL}]
set seen {}
set captured {}
foreach prefix [list $base $ram] {
    foreach_in_collection a [get_atom_nodes -matching "${prefix}*"] {
        set n [ai $a NAME]
        if {[string first $prefix $n] != 0} {continue}
        if {$prefix eq $ram && $n ne $ram && [string first "${ram}~" $n] != 0} {continue}
        if {$n in $seen} {error "duplicated exact CMP atom"}
        lappend seen $n
        lappend captured $a
    }
}
if {$src ni $seen || ($ram ni $seen && $dst ni $seen)} {error "missing CMP source or RAM atom: $seen"}
set roots {}
foreach a $captured {
    dump_atom $a
    if {[ai $a NAME] ne $src} {continue}
    foreach p [get_atom_iports -node $a] {
        if {[ap $a $p iport type] ne "D"} {continue}
        set pair [ap $a $p iport fanin]
        if {[llength $pair] != 2} {error "missing exact source data driver"}
        lappend roots [lindex $pair 0]
    }
}
foreach a [lsort -unique $roots] {
    if {$a ni $captured} {dump_atom $a}
}
close $f
unload_atom_netlist
project_close
