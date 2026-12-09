# Exact fitted reset_pending family, read-only on an independent project copy.
set base {dreamcast_guest|console|wave_service|reset_pending}
set copy "$base~DUPLICATE"
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set ref {fes_video_inst|video_clock|iopll_0_refclk}
proc emit {f args} {foreach a $args {if {[regexp {[\t\n]} $a]} {error "unsafe TSV field"}}; puts $f [join $args "\t"]}
proc atom_name {a} {get_atom_node_info -node $a -key NAME}
proc atom_type {a} {get_atom_node_info -node $a -key TYPE}
proc pin {n p dir key} {get_atom_port_info -node $n -port_id $p -type $dir -key $key}
proc atom_inputs {f role a depth seenVar} {
    upvar 1 $seenVar seen
    if {[dict exists $seen $a]} {return}
    if {[dict size $seen]>=512 || $depth>24} {emit $f TRUNC $role $a; return}
    dict set seen $a 1
    set name [atom_name $a]
    set type [atom_type $a]
    emit $f NODE $role $a $name $type
    # Retain exact raw LUT masks and input pins if the two D routes turn out
    # to use different physical roots. This query does not assert equivalence.
    if {$depth && ![regexp -nocase {^(LCELL_COMB|LCELL|COMB|LUT|BUF|NOT)$} $type]} {return}
    foreach o [get_atom_oports -node $a] {
        set mask ""
        if {$depth} {catch {set mask [pin $a $o oport lutmask]}}
        emit $f FUNC $role $a $o [pin $a $o oport type] [pin $a $o oport name] $mask
        if {$depth} {continue}
        set peers [pin $a $o oport fanout]
        emit $f QCOUNT $role $o [llength $peers]
        foreach peer $peers {
            if {[llength $peer]!=2} {error "unexpected CMP Q fanout record $peer"}
            lassign $peer b i
            emit $f QEDGE $role $o $b $i [atom_name $b] [atom_type $b] [pin $b $i iport type]
        }
    }
    foreach i [get_atom_iports -node $a] {
        set x [pin $a $i iport fanin]
        set b {}; set bo {}; set bn {}; set signal {}
        if {[llength $x]==2} {
            lassign $x b bo
            set bn [atom_name $b]
            set signal [pin $b $bo oport name]
        } elseif {[llength $x]} {error "unexpected CMP FF fanin record $x"}
        emit $f IN $role $a $i [pin $a $i iport type] [pin $a $i iport literal_index] \
            [pin $a $i iport is_logical_gnd] [pin $a $i iport is_logical_vcc] \
            [pin $a $i iport is_inverted] $b $bo $bn $signal
        if {[llength $x]} {atom_inputs $f $role $b [expr {$depth+1}] seen}
    }
}
proc native_atoms {out members singleton} {
    global base
    set f [open [file join $out cmp.tsv] {WRONLY CREAT EXCL}]
    try {
        set found {}
        foreach_in_collection a [get_atom_nodes -matching "$base*"] {
            set name [atom_name $a]
            if {$singleton && [atom_type $a] ne "FF"} {continue}
            if {$name ni $members} {
                if {$singleton} {error "unreviewed fitted reset FF $name"}
                continue
            }
            if {[dict exists $found $name]} {error "ambiguous exact CMP reset atom $name"}
            dict set found $name $a
            emit $f REG $name $a [atom_type $a] [get_atom_node_info -node $a -key LOCATION]
            if {$singleton} {
                foreach flag {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
                    set value [get_atom_node_info -node $a -key $flag]
                    emit $f MODE $name $flag $value
                    if {$value ne "0"} {error "reset_pending atom is not an ordinary active FF"}
                }
            }
            set seen {}
            atom_inputs $f $name $a 0 seen
        }
        if {[lsort [dict keys $found]] ne [lsort $members]} {error "incomplete CMP reset family"}
    } finally {close $f}
}
proc node {value} {get_node_info -name $value}
proc exact {kind name} {
    if {$kind eq "reg"} {set c [get_registers -nowarn $name]
    } else {set c [get_pins -compatibility_mode -nocase -nowarn $name]}
    set got {}
    foreach_in_collection x $c {if {[node $x] eq $name} {lappend got $x}}
    if {[llength $got]!=1} {error "missing or ambiguous exact $kind $name"}
    return [lindex $got 0]
}
proc timing {f model role name kind args} {
    set ps [get_timing_paths -$kind {*}$args -npaths 1]
    emit $f COUNT $model $role $name $kind [get_collection_size $ps]
    foreach_in_collection p $ps {
        set points {}
        foreach_in_collection point [get_path_info -arrival_points $p] {
            set ref [get_point_info -node $point]
            if {$ref ne ""} {lappend points [node $ref]}
        }
        emit $f TIMING $model $role $name $kind [node [get_path_info -from $p]] [node [get_path_info -to $p]] \
            [get_clock_info -name [get_path_info -from_clock $p]] [get_clock_info -name [get_path_info -to_clock $p]] \
            [get_path_info -slack $p] [join $points ";"]
    }
}
proc outbound {f b out model kind r serial} {
    global base holly ref
    set cap 32768
    set ps [get_timing_paths -$kind -from $r -npaths $cap -nworst 1]
    set n [get_collection_size $ps]
    emit $b BATCH $model $kind $n
    if {!$n || $n >= $cap} {error "empty or capped complete outgoing query"}
    set seen {}
    foreach_in_collection p $ps {
        set src [node [get_path_info -from $p]]
        set dst [node [get_path_info -to $p]]
        set fc [get_clock_info -name [get_path_info -from_clock $p]]
        set tc [get_clock_info -name [get_path_info -to_clock $p]]
        set v [get_path_info -slack $p]
        set points {}
        foreach_in_collection point [get_path_info -arrival_points $p] {
            set q [get_point_info -node $point]
            if {$q ne ""} {lappend points [node $q]}
        }
        if {$src ne $base || $fc ne $holly || $tc ni [list $holly $ref] ||
            [dict exists $seen $dst] || [llength $points]<4 || [lindex $points 1] ne "$base|q" ||
            ![string is double -strict $v]} {error "unbound or duplicate outgoing endpoint $dst $fc $tc"}
        # Hash/compare full end-to-end report membership offline; avoid the
        # quadratic endpoint-list update of lsearch on ~14k wires.
        dict set seen $dst 1
        emit $b TIMED $model $kind $src $dst $fc $tc $v [lindex $points end-1] [lindex $points end]
    }
    set file [format "out-%02d-%s.rpt" $serial $kind]
    report_timing -$kind -from $r -npaths 1 -detail full_path -file [file join $out $file]
    emit $f FULL $model $kind $file
    flush $b
}
proc native_timing {out members singleton} {
    global base copy holly ref
    set f [open [file join $out timing.tsv] {WRONLY CREAT EXCL}]
    set b {}
    try {
        if {$singleton} {set b [open [file join $out outbound.tsv] {WRONLY CREAT EXCL}]}
        set aps [get_pins -compatibility_mode -nocase -nowarn {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
        if {![get_collection_size $aps]} {error "empty native async pin census"}
        set regs {}
        foreach_in_collection r [get_registers -nowarn "$base*"] {lappend regs [node $r]}
        if {[lsort $regs] ne [lsort $members]} {error "changed reset family inventory $regs"}
        set srcdict {}
        set discoveries {}
        foreach n $members {
            set r [exact reg $n]
            dict set srcdict $n $r
            set cell [get_node_info -cell $r]
            emit $f TQREG $n [get_cell_info -wysiwyg_type $cell]
            set clocks {}
            foreach_in_collection c [get_clocks -nowarn -of_objects $r] {
                lappend clocks [get_clock_info -name $c]
                emit $f CLK $n [get_clock_info -name $c] [get_clock_info -period $c] [string trim [get_clock_info -waveform $c]]
            }
            if {$clocks ne [list $holly]} {error "unexpected raw reset role clock $n -> $clocks"}
            foreach_in_collection x [get_fanins $r] {emit $f INFAN $n [node $x]}
            foreach_in_collection x [get_fanouts $r] {emit $f OUTFAN $n [node $x]}
            foreach_in_collection q [get_cell_info -in_pins $cell] {
                emit $f INPUT_PIN $n [node $q] [get_pin_info -suffix $q]
                foreach_in_collection x [get_fanins $q] {emit $f PIN_ROOT $n [node $q] [node $x]}
            }
            set async [get_fanouts -through $aps $r]
            emit $f ASYNC $n [get_collection_size $aps] [get_collection_size $async]
            set pinset {}
            foreach_in_collection x $async {
                set victim [node $x]
                emit $f ASYNC_TERM $n $victim
                if {[regexp {\|(clrn|prn|aclr|aset|aload|asdata)$} $victim]} {
                    set candidates [list [exact pin $victim]]
                } else {
                    set candidates {}
                    foreach_in_collection pin [get_cell_info -in_pins [get_node_info -cell $x]] {lappend candidates $pin}
                }
                set bound 0
                foreach q $candidates {
                    if {![regexp {\|(clrn|prn|aclr|aset|aload|asdata)$} [node $q]]} {continue}
                    if {[get_collection_size [get_fanouts -through $q $r]]} {
                        emit $f ASYNC_PIN $n $victim [node $q]
                        dict set pinset [node $q] $q
                        incr bound
                    }
                }
                if {!$bound} {error "async terminal $victim could not be tied to exact fitted async pin"}
            }
            dict set discoveries $n $pinset
        }
        flush $f
        set models {}; set serial 0
        foreach_in_collection c [get_available_operating_conditions] {
            set_operating_conditions $c
            update_timing_netlist
            set model [get_operating_conditions_info -display_name $c]
            lappend models $model
            dict for {n r} $srcdict {
                foreach k {setup hold} {
                    timing $f $model outgoing $n $k -from $r
                    if {$singleton} {outbound $f $b $out $model $k $r $serial}
                    timing $f $model incoming $n $k -to $r
                    timing $f $model data $n $k -to [exact pin "$n|d"]
                }
                dict for {pn pin} [dict get $discoveries $n] {
                    foreach k {recovery removal} {
                        timing $f $model async "$n -> $pn" $k -from $r -to $pin
                    }
                }
            }
            flush $f
            incr serial
        }
        if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
            error "unexpected fitted corner inventory"
        }
        if {$singleton} {emit $b END $serial}
    } finally {
        close $f
        if {$b ne ""} {close $b}
    }
}
proc main {project out {singleton 0}} {
    global base copy
    set members [expr {$singleton ? [list $base] : [list $base $copy]}]
    set project [file normalize $project]
    set out [file normalize $out]
    if {![file isdirectory $out] || [string first "${project}/" "${out}/"]==0} {
        error "create independent output outside this private fitted project"
    }
    load_package sta
    load_package atoms
    cd $project
    project_open golden_top -revision golden_top
    try {
        read_atom_netlist -type cmp
        try {native_atoms $out $members $singleton} finally {unload_atom_netlist}
        create_timing_netlist
        try {read_sdc; update_timing_netlist; native_timing $out $members $singleton} finally {delete_timing_netlist}
    } finally {project_close}
}
