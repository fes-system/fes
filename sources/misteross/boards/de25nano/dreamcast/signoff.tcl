# Query the fitted reset releases and the one Bank B hard-IP timing exception.
load_package sta
# Query one literal controller-ready route replica on an authenticated private
# fitted copy. This mode is independent of the ordinary and wet common queries.
if {[llength $quartus(args)] == 3 && [lindex $quartus(args) 2] eq "controller-ready"} {
    load_package atoms
    namespace eval ::controller_ready_review {
        proc row {args} {
            variable f
            foreach field $args {if {[regexp {[\r\n\t]} $field]} {error "unsafe native field"}}
            puts $f [join $args \t]
        }
        proc name {obj} {get_node_info -name $obj}
        proc atom {obj key} {get_atom_node_info -node $obj -key $key}
        proc port {obj p direction key} {get_atom_port_info -node $obj -port_id $p -type $direction -key $key}
        proc exact {kind label} {
            if {$kind eq "reg"} {set c [get_registers -nowarn $label]
            } else {set c [get_pins -compatibility_mode -nocase -nowarn $label]}
            set got {}
            foreach_in_collection x $c {if {[name $x] eq $label} {lappend got $x}}
            if {[llength $got] != 1} {error "missing or ambiguous exact $kind $label"}
            return [lindex $got 0]
        }
        proc arc_edge {src dst} {
            set to [exact pin $dst]
            set got {}
            foreach e [get_node_info -synch_edges $to] {
                if {[name [get_edge_info -src $e]] eq $src && [name [get_edge_info -dst $e]] eq $dst} {lappend got $e}
            }
            if {[llength $got] != 1} {error "missing or ambiguous exact edge $src -> $dst"}
            set e [lindex $got 0]
            row EDGE $src $dst [get_edge_info -type $e] [get_edge_info -delay_type $e] \
                [get_edge_info -is_disabled $e] [get_edge_info -unateness $e]
        }
        proc collect {project out} {
            variable f
            if {![catch {file lstat $out state}] && $state(type) ne "directory"} {
                error "bad controller-ready report directory"
            }
            set out [file normalize $out]
            file mkdir $out
            foreach n [glob -nocomplain -tails -directory $out * .*] {
                if {$n ni {. ..}} {error "report directory must be empty"}
            }
            set f [open [file join $out native.tsv] {WRONLY CREAT EXCL}]
            set g {dreamcast_guest|}
            set stage "${g}controller_sync\[0\]"
            set base "${g}controller_sync\[1\]"
            set carrier "$base~DUPLICATE.comb"
            set alias "${base}~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y25_N0_I35_dff"
            set reset "${g}fabric_reset|sync_regs\[1\]"
            set wire "$reset~_wirecell"
            set lut "${g}video_memory_reset~0"
            set pll "${g}fabric_pll|machine_pll|tennm_ph2_iopll"
            set required [list $stage $base $carrier $alias $reset $wire $lut $pll]
            cd $project
            project_open golden_top -revision golden_top
            read_atom_netlist -type cmp
            set nodes {}
            foreach pattern {{dreamcast_guest|controller_sync*} {dreamcast_guest|fabric_reset|sync_regs*} {dreamcast_guest|video_memory_reset*} {dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll*}} {
                foreach_in_collection a [get_atom_nodes -matching $pattern] {
                    set n [atom $a NAME]
                    if {$n ni $required} {continue}
                    if {[dict exists $nodes $n]} {error "duplicate physical atom"}
                    dict set nodes $n $a
                    row ATOM $n $a [atom $a TYPE] [atom $a LOCATION]
                }
            }
            if {[lsort [dict keys $nodes]] ne [lsort $required]} {error "incomplete physical atom inventory"}
            foreach n [list $stage $base $carrier $alias $reset] {
                set a [dict get $nodes $n]
                foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
                    row KEY $n $key [atom $a $key]
                }
            }
            row KEY $alias ENUM_PHYS_MODE [atom [dict get $nodes $alias] ENUM_PHYS_MODE]
            foreach n [list $wire $lut] {
                set a [dict get $nodes $n]
                if {[get_atom_oports -node $a] ne "0"} {error "changed physical LUT output inventory"}
                row KEY $n oport_lutmask [port $a 0 oport lutmask]
            }
            foreach n [list $base $carrier $alias $wire $lut] {
                set a [dict get $nodes $n]
                foreach i [get_atom_iports -node $a] {
                    row INPUT $n $i [port $a $i iport type] [port $a $i iport fanin] \
                        [port $a $i iport is_inverted] [port $a $i iport is_logical_gnd] [port $a $i iport is_logical_vcc]
                }
            }
            set p [dict get $nodes $pll]
            set signal [port $p 51 oport name]
            if {$signal ne "$pll~O_OUT_CLK1"} {error "changed literal physical PLL output"}
            row KEY $pll oport_51 $signal
            foreach n [list $carrier $alias] {
                set a [dict get $nodes $n]
                if {[get_atom_oports -node $a] ne "0"} {error "unexpected Q output inventory"}
                set fans [port $a 0 oport fanout]
                if {$n eq $carrier} {
                    set checked {}
                    foreach q $fans {if {$q eq [list [dict get $nodes $alias] 1]} {lappend checked $q}}
                    set fans $checked
                }
                foreach q $fans {
                    if {[llength $q] != 2} {error "invalid physical Q fanout"}
                    row OUTPUT $n 0 [port $a 0 oport type] [port $a 0 oport name] {*}$q
                }
            }
            unload_atom_netlist

            create_timing_netlist
            read_sdc
            update_timing_netlist
            foreach n [list $carrier $alias $stage $reset] {
                set reg [exact reg $n]
                set cell [get_node_info -cell $reg]
                if {$n in [list $carrier $alias]} {
                    row STA $n [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
                }
                if {$n eq $carrier} {continue}
                foreach_in_collection clk [get_clocks -nowarn -of_objects $reg] {
                    row CLOCK $n [get_clock_info -name $clk] [get_clock_info -period $clk]
                }
                if {$n ne $alias} {continue}
                foreach_in_collection pin [get_cell_info -in_pins $cell] {
                    row PIN $n [name $pin]
                    foreach_in_collection src [get_fanins $pin] {row ROOT [name $pin] [name $src]}
                }
                set sinks [get_fanouts $reg]
                row QCOUNT [get_collection_size $sinks]
                foreach_in_collection sink $sinks {
                    set clocks {}
                    foreach_in_collection clk [get_clocks -nowarn -of_objects $sink] {lappend clocks [get_clock_info -name $clk]}
                    row Q [name $sink] [lsort -unique $clocks]
                }
                set aps [get_pins -compatibility_mode -nocase -nowarn {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
                if {![get_collection_size $aps]} {error "empty TimeQuest async pin census"}
                row ASYNC [get_collection_size [get_fanouts -through $aps $reg]]
            }
            arc_edge "$stage|q" "$carrier|d"
            arc_edge "$carrier|d" "$carrier|q"
            arc_edge "$carrier|sclr" "$carrier|q"
            arc_edge "$carrier|q" "$alias|d"
            arc_edge "$alias|q" "$lut|datae"
            flush $f

            set seq 0
            set seen {}
            foreach_in_collection corner [get_available_operating_conditions] {
                set_operating_conditions $corner
                update_timing_netlist
                set model [get_operating_conditions_info -display_name $corner]
                lappend seen $model
                foreach {role src} [list data $stage reset $reset out $alias] {
                    set opts [list -from [exact reg $src] -npaths 1]
                    if {$role ne "out"} {lappend opts -to [exact pin "$alias|d"]}
                    foreach kind {setup hold} {
                        set timing_args [list -$kind {*}$opts]
                        set pp [get_timing_paths {*}$timing_args]
                        if {[get_collection_size $pp] != 1} {error "missing exact $model $role $kind"}
                        foreach_in_collection p $pp {
                            set fc [get_clock_info -name [get_path_info -from_clock $p]]
                            set tc [get_clock_info -name [get_path_info -to_clock $p]]
                            set slack [get_path_info -slack $p]
                            if {$fc ne $tc || $fc ne {dreamcast_guest|fabric_pll|machine_pll_outclk1} ||
                                ![regexp {^[+]?[0-9]+(\.[0-9]+)?$} $slack]} {
                                error "unexpected $model controller-ready $role $kind clocks or slack"
                            }
                            set file [format {arc-%02d.rpt} $seq]
                            incr seq
                            report_timing {*}$timing_args -detail full_path -file [file join $out $file]
                            set mc {}
                            foreach k {setup_start_multicycle setup_end_multicycle hold_start_multicycle hold_end_multicycle} {
                                lappend mc [get_path_info -$k $p]
                            }
                            row TIME $model $role $kind [name [get_path_info -from $p]] [name [get_path_info -to $p]] \
                                $fc $tc \
                                [get_path_info -launch_time $p] [get_path_info -latch_time $p] \
                                [get_path_info -from_clock_is_inverted $p] [get_path_info -to_clock_is_inverted $p] \
                                $mc $slack 1 $file
                            set pi 0
                            foreach_in_collection point [get_path_info -arrival_points $p] {
                                set node [get_point_info -node $point]
                                if {$node eq ""} {continue}
                                row POINT $model $role $kind $pi [name $node] [get_point_info -type $point] \
                                    [get_point_info -location $point]
                                incr pi
                            }
                        }
                    }
                }
                flush $f
            }
            if {$seq != 24 || [lsort $seen] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
                error "unexpected exact controller timing grid"
            }
            close $f
            delete_timing_netlist
            project_close
        }
    }
    ::controller_ready_review::collect [lindex $quartus(args) 0] [lindex $quartus(args) 1]
    return
}

# b99d has one direct stage-1 LAB and six HIPI copies fed by a bypassed
# carrier. Time every physical copy, separating both related output clocks.
if {[llength $quartus(args)] == 3 && [lindex $quartus(args) 2] in {controller-ready-replicas controller-ready-city controller-ready-road controller-ready-disc combined-post-clear}} {
    set ::post_only [expr {[lindex $quartus(args) 2] eq "combined-post-clear"}]
    set ::disc_ready [expr {[lindex $quartus(args) 2] eq "controller-ready-disc"}]
    set ::road_ready [expr {[lindex $quartus(args) 2] eq "controller-ready-road"}]
    set ::city_ready [expr {$::disc_ready || $::road_ready || [lindex $quartus(args) 2] eq "controller-ready-city"}]
    set ::city_regs {}
    set ::ready_in {dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]}
    set ::idle {dreamcast_guest|console|vram|state.IDLE}
    set ::load {dreamcast_guest|console|machine|renderer.frame|raster|load_context}
    set ::load_copy "${::load}~xsyn_R6_X32_Y23_N0_I5_dff"
    load_package atoms
    lassign $quartus(args) project out
    set out [file normalize $out]
    file mkdir $out
    foreach n [glob -nocomplain -tails -directory $out * .*] {
        if {$n ni {. ..}} {error "controller replica report directory must be empty"}
    }
    cd $project
    project_open golden_top -revision golden_top
    proc row {args} {
        global f
        foreach part $args {if {[regexp {[\r\n\t]} $part]} {error "unsafe native field"}}
        puts $f [join $args \t]
    }
    proc cmp_atom {atom key} {get_atom_node_info -node $atom -key $key}
    proc cmp_pin {atom port side key} {get_atom_port_info -node $atom -port_id $port -type $side -key $key}
    # Resolve each lint driver in CMP. Trace every SCLR, including clears on
    # a bypassed LAB register whose enabled output also feeds HIPI storage.
    proc clear_load {root pin cell} {
        set name [cmp_atom $cell NAME]
        if {[dict exists $::clear_loads $name]} {error "duplicate clear load $name"}
        dict set ::clear_loads $name [list $root $pin]
        row LOAD $root $pin $name [cmp_atom $cell TYPE] [cmp_atom $cell LOCATION] \
            [cmp_atom $cell ENUM_PHYS_MODE] [cmp_atom $cell BOOL_FF_IS_BYPASSED] \
            [cmp_atom $cell BOOL_IS_LATCH] [cmp_atom $cell BOOL_IS_TRANSPARENT] [cmp_atom $cell BOOL_IS_TBFF]
        foreach i [get_atom_iports -node $cell] {
            set driver [cmp_pin $cell $i iport fanin]
            set from {}
            if {[llength $driver] == 2} {
                set from [cmp_atom [lindex $driver 0] NAME]
            } elseif {[llength $driver]} {error "ambiguous clear cell driver"}
            row PIN $name [cmp_pin $cell $i iport type] $from [cmp_pin $cell $i iport is_inverted] \
                [cmp_pin $cell $i iport is_logical_gnd] [cmp_pin $cell $i iport is_logical_vcc]
        }
    }
    proc collect_clears {out} {
        global f
        set original $f
        set f [open [file join $out polarity-cmp.tsv] {WRONLY CREAT EXCL}]
        set ::clear_loads {}
        set bus {dreamcast_guest|console|machine|system_cpu|bus_mux|state.POST}
        set region {dreamcast_guest|console|machine|renderer.frame|regions|}
        set bg "${region}state\[5\]~RTM"
        set origins [dict create $bus $bus "$bus~xsyn" $bus $bg $bg "${region}bg~0RTINV" $bg]
        if {$::post_only} {set origins [dict create $bus $bus "$bus~xsyn" $bus]}
        foreach pat [list "$bus*" "${region}state*" "${region}bg~0RTINV"] {
            foreach_in_collection atom [get_atom_nodes -matching $pat] {
                set name [cmp_atom $atom NAME]
                if {![dict exists $origins $name]} continue
                set root [dict get $origins $name]
                row DRIVER $root $name [cmp_atom $atom TYPE] [cmp_atom $atom LOCATION]
                foreach o [get_atom_oports -node $atom] {
                    foreach pair [cmp_pin $atom $o oport fanout] {
                        lassign $pair cell i
                        if {[cmp_pin $cell $i iport type] ne "SCLR"} continue
                        set pin [cmp_atom $cell NAME]
                        clear_load $root $pin $cell
                        if {![cmp_atom $cell BOOL_FF_IS_BYPASSED]} continue
                        foreach q [get_atom_oports -node $cell] {
                            foreach sink [cmp_pin $cell $q oport fanout] {
                                lassign $sink hipi d
                                if {[cmp_pin $hipi $d iport type] ne "D"} {error "non-data bypass sink"}
                                clear_load $root $pin $hipi
                            }
                        }
                    }
                }
            }
        }
        close $f
        set f $original
    }
    proc collect_cmp {out} {
        global f
        set f [open [file join $out controller-cmp.tsv] {WRONLY CREAT EXCL}]
        set g {dreamcast_guest|}
        set base "${g}controller_sync"
        set release "${g}fabric_reset|sync_regs\[1\]"
        set video "${g}video_memory_reset~0"
        set family [list "$base*" "${g}fabric_reset|sync_regs*" "${g}video_memory_reset*"]
        set pins_to_trace [list "${base}\[1\]~.comb" $video "${video}_Duplicate"]
        set gates {}
        if {$::disc_ready} {
            # Both synchronous clears were folded into the two input LUTs.
            set gates [list "${g}i14~0" "${g}i14~1" $::idle "$::idle~DUPLICATE" "${g}console|vram|i516"]
            lappend family {*}$gates [string range $::ready_in 0 end-3]*
            lappend pins_to_trace {*}$gates
            lappend gates $::ready_in
        }
        if {$::road_ready} {
            set aux [list $::idle "$::idle~DUPLICATE" "${g}console|vram|i417" \
                $::load "$::load~xsyn" $::load_copy]
            lappend family {*}$aux
            lappend pins_to_trace $::idle "$::idle~DUPLICATE" "${g}console|vram|i417" $::load_copy
            set controller $f
            set extra [open [file join $out road-cmp.tsv] {WRONLY CREAT EXCL}]
        }
        read_atom_netlist -type cmp
        foreach pat $family {
            foreach_in_collection atom [get_atom_nodes -matching $pat] {
                set name [cmp_atom $atom NAME]
                if {$::road_ready && $name in $aux} {
                    set f $extra
                } elseif {$name ni $gates && ![string match "$base*" $name] && $name ni [list $release "${release}~_wirecell" $video "${video}_Duplicate"]} {
                    continue
                }
                set kind [cmp_atom $atom TYPE]
                row ATOM $name $kind [cmp_atom $atom LOCATION]
                if {$kind eq "FF"} {
                    if {$::city_ready && [regexp {^dreamcast_guest\|controller_sync\[1\]} $name] &&
                        ![cmp_atom $atom BOOL_FF_IS_BYPASSED]} {
                        dict set ::city_regs $name [cmp_atom $atom ENUM_PHYS_MODE]
                    }
                    foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
                        row KEY $name $key [cmp_atom $atom $key]
                    }
                }
                foreach i [get_atom_iports -node $atom] {
                    set driver [cmp_pin $atom $i iport fanin]
                    set source {}; set source_port {}; set source_signal {}
                    if {[llength $driver] == 2} {
                        lassign $driver n source_port
                        set source [cmp_atom $n NAME]
                        set source_signal [cmp_pin $n $source_port oport name]
                    } elseif {[llength $driver]} {error "unexpected fitted input driver"}
                    row INPUT $name $i [cmp_pin $atom $i iport type] $source $source_port $source_signal \
                        [cmp_pin $atom $i iport is_inverted] [cmp_pin $atom $i iport is_logical_gnd] [cmp_pin $atom $i iport is_logical_vcc]
                }
                foreach o [get_atom_oports -node $atom] {
                    set mask {}
                    if {!$::disc_ready || $kind ne "FF"} {catch {set mask [cmp_pin $atom $o oport lutmask]}}
                    set sinks [cmp_pin $atom $o oport fanout]
                    row OUTPUT $name $o [cmp_pin $atom $o oport type] [cmp_pin $atom $o oport name] $mask [llength $sinks]
                    if {$name ni $pins_to_trace && !($::city_ready && [string match "$base*" $name])} {continue}
                    foreach sink $sinks {
                        if {[llength $sink] != 2} {error "unexpected fitted output load"}
                        lassign $sink n i
                        row SINK $name $o $i [cmp_atom $n NAME] [cmp_atom $n TYPE] [cmp_pin $n $i iport type]
                        if {$::road_ready && $name eq $::load_copy} {
                            row CONTROL [cmp_atom $n NAME] [cmp_atom $n LOCATION] [cmp_atom $n BOOL_FF_IS_BYPASSED] \
                                [cmp_pin $n $i iport is_inverted] [cmp_pin $n $i iport is_logical_gnd] [cmp_pin $n $i iport is_logical_vcc]
                        }
                    }
                }
            }
        }
        if {$::road_ready} {
            close $extra
            set f $controller
        }
        if {$::disc_ready} {collect_clears $out}
        unload_atom_netlist
        close $f
    }
    if {$::post_only} {
        set f stdout
        read_atom_netlist -type cmp
        collect_clears $out
        unload_atom_netlist
    } else {
        collect_cmp $out
    }
    create_timing_netlist
    read_sdc
    update_timing_netlist
    set f [open [file join $out controller-grid.tsv] {WRONLY CREAT EXCL}]
    fconfigure $f -buffering line
    proc nm {object} {get_node_info -name $object}
    proc find {kind name} {
        if {$kind eq "pin"} {
            set coll [get_pins -compatibility_mode -nocase -nowarn $name]
        } else {
            set coll [get_registers -nowarn $name]
        }
        set found {}
        foreach_in_collection n $coll {if {[nm $n] eq $name} {lappend found $n}}
        if {[llength $found] != 1} {error "ambiguous or missing exact $kind $name"}
        return [lindex $found 0]
    }
    proc by_clock {node} {
        set result {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $node] {
            lappend result [get_clock_info -name $c]
        }
        return [lsort -unique $result]
    }
    proc one_path {out corner root role domain setup index args} {
        set opts [list -$setup -npaths 1 {*}$args]
        set paths [get_timing_paths {*}$opts]
        if {[get_collection_size $paths] != 1} {error "missing $corner $root $role $domain $setup"}
        set file [format "path-%03d.rpt" $index]
        report_timing {*}$opts -detail full_path -file [file join $out $file]
        foreach_in_collection p $paths {
            set fc [get_clock_info -name [get_path_info -from_clock $p]]
            set tc [get_clock_info -name [get_path_info -to_clock $p]]
            set mc {}
            foreach k {setup_start_multicycle setup_end_multicycle hold_start_multicycle hold_end_multicycle} {
                lappend mc [get_path_info -$k $p]
            }
            row PATH $corner $root $role $domain $setup [nm [get_path_info -from $p]] [nm [get_path_info -to $p]] \
                $fc $tc [get_path_info -launch_time $p] [get_path_info -latch_time $p] \
                [get_path_info -from_clock_is_inverted $p] [get_path_info -to_clock_is_inverted $p] \
                $mc [get_path_info -slack $p] $file
            set i 0
            foreach_in_collection point [get_path_info -arrival_points $p] {
                set n [get_point_info -node $point]
                if {$n eq ""} continue
                row POINT $file $i [nm $n] [get_point_info -type $point] [get_point_info -location $point]
                incr i
            }
        }
    }
    set base {dreamcast_guest|controller_sync[1]}
    set stage {dreamcast_guest|controller_sync[0]}
    set release {dreamcast_guest|fabric_reset|sync_regs[1]}
    set clock100 {dreamcast_guest|fabric_pll|machine_pll_outclk1}
    set clock200 {dreamcast_guest|fabric_pll|machine_pll_outclk0}
    set stage_reg [find reg $stage]
    set release_reg [find reg $release]
    set roots {}
    if {$::post_only} {
        # The combined placement has no physical controller replica.
        # Its six POST clears are independent of that historical query.
        if {[dict size $::clear_loads] != 6} {error "wrong combined POST inventory"}
    } elseif {$::city_ready} {
        if {[dict size $::city_regs] != ($::disc_ready ? 5 : $::road_ready ? 7 : 11)} {error "unexpected City controller stage inventory"}
        foreach root [dict keys $::city_regs] {
            dict set roots $root [find reg $root]
        }
    } else {
        foreach suffix {DUPLICATE C4_X64_Y17_N0_I17_dff C4_X64_Y26_N0_I18_dff BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y25_N0_I15_dff BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y25_N0_I69_dff R6_X53_Y25_N0_I19_dff R6_X65_Y21_N0_I9_dff} {
            set root "$base~$suffix"
            dict set roots $root [find reg $root]
        }
    }
    set asyncpins [get_pins -compatibility_mode -nocase -nowarn {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
    if {![get_collection_size $asyncpins]} {error "empty async pin census"}
    set domains {}
    dict for {root reg} $roots {
        set names [get_fanouts $reg]
        if {$::city_ready} {
            set cell [get_node_info -cell $reg]
            row CLOCK $root [by_clock $reg] [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
            foreach_in_collection ip [get_cell_info -in_pins $cell] {
                foreach_in_collection start [get_fanins $ip] {row ROOT $root [get_pin_info -suffix $ip] [nm $start]}
            }
        }
        row QCOUNT $root [get_collection_size $names]
        row ASYNC $root [get_collection_size [get_fanouts -through $asyncpins $reg]]
        foreach_in_collection n $names {
            set c [by_clock $n]
            if {[llength $c] != 1 || $c ni [list $clock100 $clock200]} {error "unexpected fanout clock $root $c"}
            row Q $root [nm $n] $c
            dict incr domains $root,$c
        }
    }
    if {$::disc_ready || $::post_only} {
        set ctrl $f
        set clears [open [file join $out polarity-grid.tsv] {WRONLY CREAT EXCL}]
        set f $clears
        set clear_index [expr {$::post_only ? 0 : 144}]
        if {!$::post_only && [dict size $::clear_loads] != 145} {error "wrong synchronous-clear inventory"}
        row CENSUS [get_collection_size $asyncpins] [get_collection_size [get_pins -compatibility_mode -nocase -nowarn {*|sclr}]]
        set clear_roots {}
        dict for {sink pair} $::clear_loads {
            lassign $pair root pin
            if {![dict exists $clear_roots $root]} {
                set reg [find reg $root]
                dict set clear_roots $root $reg
                row ROOT $root [by_clock $reg] [get_collection_size [get_fanouts -through $asyncpins $reg]]
            }
            set reg [find reg $sink]
            set cell [get_node_info -cell $reg]
            row END $sink [by_clock $reg] [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
            if {$pin eq $sink} {
                foreach_in_collection n [get_fanins [find pin "$pin|sclr"]] {row FROM $pin [nm $n]}
            }
        }
        set f $ctrl
    }
    set i 0
    foreach_in_collection c [get_available_operating_conditions] {
        set_operating_conditions $c
        update_timing_netlist
        set corner [get_operating_conditions_info -display_name $c]
        row CORNER $corner
        if {$::disc_ready} {
            set input_reg [find reg $::ready_in]
            set stage_d [find pin "$stage|d"]
            foreach k {setup hold} {
                one_path $out $corner $stage data $clock100 $k $i -from $input_reg -to $stage_d
                incr i
                one_path $out $corner $stage reset $clock100 $k $i -from $release_reg -to $stage_d
                incr i
            }
        }
        dict for {root reg} $roots {
            set d [find pin "$root|d"]
            if {!$::disc_ready && $root eq ($::city_ready && !$::road_ready ? $base : "$base~DUPLICATE")} {
                set clear [find pin "$root|sclr"]
            } else {
                set clear $d
            }
            foreach k {setup hold} {
                one_path $out $corner $root data $clock100 $k $i -from $stage_reg -to $d
                incr i
                one_path $out $corner $root reset $clock100 $k $i -from $release_reg -to $clear
                incr i
                foreach cd [list $clock100 $clock200] {
                    if {![dict exists $domains $root,$cd]} continue
                    one_path $out $corner $root out $cd $k $i -from $reg -to_clock $cd
                    incr i
                }
            }
        }
        if {$::disc_ready || $::post_only} {
            set f $clears
            dict for {sink pair} $::clear_loads {
                lassign $pair root pin
                set route [list -from [dict get $clear_roots $root]]
                set scl [find pin "$pin|sclr"]
                if {$sink eq $pin} {
                    lappend route -to $scl
                } else {
                    lappend route -through $scl -to [find pin "$sink|d"]
                }
                foreach k {setup hold} {
                    one_path $out $corner $root $pin $clock100 $k $clear_index {*}$route
                    incr clear_index
                }
            }
            set f $ctrl
        }
    }
    row TOTAL $i
    close $f
    if {$::disc_ready || $::post_only} {close $clears}
    if {$::road_ready} {
        # Cover the two VRAM idle registers and the single mixed SCLR/ENA
        # driver independently of the seven controller registers.
        set f [open [file join $out road-grid.tsv] {WRONLY CREAT EXCL}]
        set extra_regs {}
        foreach root [list $::idle "$::idle~DUPLICATE" $::load_copy] {
            set reg [find reg $root]
            dict set extra_regs $root $reg
            set cell [get_node_info -cell $reg]
            row CLOCK $root [by_clock $reg] [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
            row ASYNC $root [get_collection_size [get_fanouts -through $asyncpins $reg]]
            foreach direction {in out} query {get_fanins get_fanouts} {
                set nodes [$query $reg]
                row COUNT $root $direction [get_collection_size $nodes]
                foreach_in_collection n $nodes {row END $root $direction [nm $n] [by_clock $n]}
            }
        }
        foreach_in_collection c [get_available_operating_conditions] {
            set_operating_conditions $c
            update_timing_netlist
            set corner [get_operating_conditions_info -display_name $c]
            row CORNER $corner
            dict for {root reg} $extra_regs {
                foreach k {setup hold} {
                    one_path $out $corner $root in $clock100 $k $i -to $reg
                    incr i
                    one_path $out $corner $root out $clock100 $k $i -from $reg
                    incr i
                }
            }
        }
        row TOTAL $i
        close $f
    }
    delete_timing_netlist
    project_close
    return
}

cd [lindex $quartus(args) 0]
set output [lindex $quartus(args) 1]
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist

proc exact_register {name} {
    set matches {}
    foreach_in_collection reg [get_registers -nowarn $name] {
        if {[get_node_info -name $reg] eq $name} {lappend matches $reg}
    }
    if {[llength $matches] != 1} {error "expected just one fitted register named $name"}
    return [lindex $matches 0]
}

set guest dreamcast_guest
set cal_meta {dreamcast_guest|calibration_sync[0]}
set cal_fanout [open [file join $output bank-b-ready.tsv] w]
foreach_in_collection load [get_fanouts [exact_register $cal_meta]] {
    puts $cal_fanout [join [list $cal_meta [get_node_info -name $load]] "\t"]
}
close $cal_fanout

set pvr_tension [dict create]
set mux_count [lindex $quartus(args) 2]
set trace_count [lindex $quartus(args) 3]
if {![string is integer -strict $trace_count] || $trace_count < 0 || $trace_count > 3} {
    error "invalid fitted render trace snapshot bus count"
}
set connection_count [lindex $quartus(args) 4]
set profile [lindex $quartus(args) 5]
if {$profile ni {ordinary wet wet-hps}} {error "unknown Dreamcast fitted review profile"}
# The fixed wet profile can also nominate the exact diagnostic system
# read-valid arc. Query only directed pairs observed in the bus reports.
set hps_only [expr {$profile eq "wet-hps"}]
if {$hps_only} {
    if {$trace_count != 0} {error "trace banks in lean City profile"}
    set profile wet
}
set connection_limit [expr {$profile eq "wet" ? 23 : 22}]
if {![string is integer -strict $connection_count] || $connection_count < 0 || $connection_count > $connection_limit} {
    error "invalid exact PVR connection count"
}
set trace_start [expr {6 + 4 * $connection_count}]
set requested_connections [dict create]
foreach {target source sink stages} [lrange $quartus(args) 6 [expr {$trace_start - 1}]] {
    if {$stages eq "none"} {set stages {}}
    dict set requested_connections [list $target $source $sink] $stages
}
set observed_connections [dict create]
proc observe_connection {target source sink} {
    upvar 1 requested_connections requests observed_connections observed
    set key [list $target $source $sink]
    if {[dict exists $requests $key]} {
        dict set observed [list $source $sink] 1
        foreach {a b} [dict get $requests $key] {dict set observed [list $a $b] 1}
    }
}
set trace_end [expr {$trace_start + 2 * $trace_count}]
set trace_banks [lrange $quartus(args) $trace_start [expr {$trace_end - 1}]]
set candidates [lrange $quartus(args) $trace_end end]
if {![string is integer -strict $mux_count] || $mux_count < 0 || $mux_count > [llength $candidates]} {
    error "invalid fitted PVR mux candidate count"
}
foreach name $candidates {dict set pvr_tension $name [exact_register $name]}
set channel_owner {dreamcast_guest|console|machine|channel0_owner.PVR_DEVICE}
set channel_copy "${channel_owner}~DUPLICATE"
set extra_cones {}
if {[dict exists $pvr_tension $channel_copy]} {
    dict set pvr_tension $channel_owner [exact_register $channel_owner]
    lappend extra_cones $channel_owner $channel_copy
}

# Check only the buses named by the resource advisory. The live address and
# timestamp values belong to diagnostic latches and may not feed functional logic.
set trace_loads [open [file join $output trace-snapshot-loads.tsv] w]
set trace_timing [open [file join $output trace-snapshot-timing.tsv] w]
set trace_regs [dict create]
foreach {bus width} $trace_banks {
    set collection [get_registers -nowarn "$bus*"]
    if {[get_collection_size $collection] != $width} {error "unexpected render trace bus register width: $bus"}
    dict set trace_regs $bus $collection
    foreach_in_collection reg $collection {
        set name [get_node_info -name $reg]
        puts $trace_loads [join [list register $bus $name $name] "\t"]
        foreach_in_collection peer [get_fanouts $reg] {
            puts $trace_loads [join [list load $bus $name [get_node_info -name $peer]] "\t"]
        }
    }
}
close $trace_loads

# The unlabelled passthrough must be driven by a named PVR grant and feed
# the renderer's region stage in this fit. Timing checks below still cover
# the worst input and output setup/hold paths at all four corners.
set mux_cones [open [file join $output pvr-mux-cones.tsv] w]
set pvr_machine "$guest|console|machine|"
foreach name [lrange $candidates 0 [expr {$mux_count - 1}]] {
    set reg [dict get $pvr_tension $name]
    set grants [dict create]
    foreach_in_collection peer [get_fanins $reg] {
        set peer_name [get_node_info -name $peer]
        if {[string match "${pvr_machine}renderer.select_*" $peer_name]} {
            dict set grants $peer_name 1
        }
    }
    foreach grant [lsort [dict keys $grants]] {
        puts $mux_cones [join [list $name -to $grant] "\t"]
    }
    foreach_in_collection peer [get_fanouts $reg] {
        set peer_name [get_node_info -name $peer]
        if {[string match "${pvr_machine}renderer.frame|regions|*" $peer_name]} {
            puts $mux_cones [join [list $name -from $peer_name] "\t"]
            break
        }
    }
}
close $mux_cones
set pvr_timing [open [file join $output pvr-tension.tsv] w]
set jtag "$guest|memory|loader_jtag|loader_jtag"
set stream "$jtag|jtag_phy_embedded_in_jtag_master|normal.jtag_dc_streaming"
set chains [dict create \
    fabric {dreamcast_guest|fabric_reset|sync_regs[1]} \
    calibration {dreamcast_guest|calibration_reset|sync_regs[1]} \
    hdmi_config {fes_video_inst|config_reset|sync_regs[1]} \
    jtag_controller "$jtag|rst_controller|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain_out" \
    jtag_fifo "$stream|sink_crosser|alt_rst_req_sync_in_rst|altera_reset_synchronizer_int_chain_out" \
    jtag_clock "$stream|jtag_streaming|clock_sense_reset_n_synchronizer|dreg\[6\]"]
if {$hps_only} {
    if {[get_collection_size [get_registers -nowarn {*|loader_jtag|*}]] != 0} {
        error "unexpected JTAG loader in HPS-only fit"
    }
    set chains [dict remove $chains jtag_controller jtag_fifo jtag_clock]
}
set loads [open [file join $output loads.tsv] w]
dict for {name pattern} $chains {
    set reg [get_registers $pattern]
    if {[get_collection_size $reg] != 1} {error "missing or ambiguous reset release: $name"}
    foreach_in_collection load [get_fanouts $reg] {
        puts $loads [join [list $name [get_node_info -name $reg] [get_node_info -name $load]] "\t"]
    }
}
close $loads

# A fitted copy of the last GD-ROM Holly release stage must keep the original
# stage's inputs and serve only the two CDC FIFOs. Record both nodes by name.
set release_pipe {soc_inst|subsys_periph|gdrom_holly_reset_sync|release_pipe}
set stage "$release_pipe\[4\]"
set replica "$stage~DUPLICATE"
set releases [dict create]
foreach_in_collection reg [get_registers -nowarn "$release_pipe*"] {
    set name [get_node_info -name $reg]
    if {$name eq $stage || $name eq $replica} {
        dict set releases $name $reg
    }
}
set topology [open [file join $output gdrom-release-copy.tsv] w]
if {[dict exists $releases $replica]} {
    dict for {name reg} $releases {
        foreach_in_collection node [get_fanins $reg] {
            puts $topology [join [list $name from [get_node_info -name $node]] "\t"]
        }
        foreach_in_collection node [get_fanouts $reg] {
            puts $topology [join [list $name to [get_node_info -name $node]] "\t"]
        }
    }
}
close $topology

set divider {dreamcast_guest|console|machine|renderer.frame|raster|texture_raster.sampler|full_load}
set driver [get_registers $divider]
if {[get_collection_size $driver] != 1} {error "unexpected divider stage register"}
set fanout [open [file join $output divider.tsv] w]
foreach_in_collection load [get_fanouts $driver] {
    puts $fanout [join [list [get_node_info -name $driver] [get_node_info -name $load]] "\t"]
}
close $fanout

proc paths_to_tsv {stream model name kind paths limit} {
    set size [get_collection_size $paths]
    if {$size == 0 || $size >= $limit} {error "empty or truncated $kind coverage for $name at $model"}
    foreach_in_collection path $paths {
        puts $stream [join [list $model $name $kind [get_node_info -name [get_path_info -from $path]] \
            [get_node_info -name [get_path_info -to $path]] [get_path_info -slack $path] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]]] "\t"]
    }
}

# Fabric release also reaches the two wet reset synchronizers, on Holly and
# the related SDRAM clock. A path to the register alone cannot prove its role.
proc wet_clear_witness {stream model kind source paths} {
    global wave_clear_clocks wave_clear_pins
    set fabric [get_node_info -name $source]
    foreach_in_collection path $paths {
        set sink [get_path_info -to $path]
        set target [get_node_info -name $sink]
        set latch [get_clock_info -name [get_path_info -to_clock $path]]
        if {![dict exists $wave_clear_clocks $target] ||
            $latch ne [dict get $wave_clear_clocks $target]} {continue}
        if {![dict exists $wave_clear_pins $target]} {
            set matches {}
            foreach leaf {clrn aclr} {
                set clear "$target|$leaf"
                foreach_in_collection pin [get_pins -compatibility_mode -nocase -nowarn $clear] {
                    if {[get_node_info -name $pin] eq $clear} {lappend matches $pin}
                }
            }
            if {[llength $matches] != 1} {error "missing or ambiguous exact wave clear pin: $target"}
            set pin [lindex $matches 0]
            dict set wave_clear_pins $target $pin
            set clear [get_node_info -name $pin]
            foreach_in_collection driver [get_fanins $pin] {
                puts $stream [join [list fanin $target $clear [get_node_info -name $driver] {} {} {} {} {}] "\t"]
            }
        }
        set pin [dict get $wave_clear_pins $target]
        set clear [get_node_info -name $pin]
        set exact [get_timing_paths -$kind -from $source -to $pin -npaths 1]
        if {[get_collection_size $exact] != 1} {error "missing $kind timing through $clear at $model"}
        foreach_in_collection p $exact {
            if {[get_node_info -name [get_path_info -from $p]] ne $fabric ||
                [get_node_info -name [get_path_info -to $p]] ni [list $target $clear]} {
                error "changed directed wave clear timing endpoints"
            }
            puts $stream [join [list path $target $clear $fabric $model $kind \
                [get_clock_info -name [get_path_info -from_clock $p]] \
                [get_clock_info -name [get_path_info -to_clock $p]] [get_path_info -slack $p]] "\t"]
        }
    }
}

set timing [open [file join $output paths.tsv] w]
set c2_paths [dict create]
set mode_prefix [format {%sc2dma|lmmode[} $pvr_machine]
set mirror_prefix [format {%sc2dma|destination[23]} $pvr_machine]
set boot_running "$guest|console|boot_loader|running"
set vram_scope "$guest|console|vram|"
if {$profile eq "wet" && ![file exists dreamcast/aica-sdram.sdc]} {error "missing fitted wet SDRAM constraints"}
if {$profile eq "wet"} {
    set wave_clear [open [file join $output wet-fabric-clear.tsv] w]
    set wave_clear_clocks [dict create \
        {dreamcast_guest|console|wave_service|fab_rst[0]} {dreamcast_guest|fabric_pll|machine_pll_outclk1} \
        {dreamcast_guest|console|wave_service|fab_rst[1]} {dreamcast_guest|fabric_pll|machine_pll_outclk1} \
        {dreamcast_guest|console|wave_service|sd_rst[0]} {fes_video_inst|video_clock|iopll_0_refclk} \
        {dreamcast_guest|console|wave_service|sd_rst[1]} {fes_video_inst|video_clock|iopll_0_refclk}]
    set wave_clear_pins [dict create]
}
# Wet timing is checked by the separate native bridge and pin proof.
set wave_enabled [expr {$profile eq "ordinary" && [file exists dreamcast/aica-sdram.sdc]}]
if {$wave_enabled} {
    set wave_timing [open [file join $output sdram-paths.tsv] w]
    set wave_dq [get_ports {DRAM_DQ[*]}]
    set wave_ports [get_ports {DRAM_DQ[*] DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n
        DRAM_WE_n DRAM_LDQM DRAM_UDQM}]
    set wave_scope {dreamcast_guest|console|wave_memory|}
    set wave_request_src [get_registers "${wave_scope}saved_* ${wave_scope}request_level"]
    set wave_request_dst [get_registers "${wave_scope}active_* ${wave_scope}request_sync*"]
    set wave_reply_src [get_registers "${wave_scope}reply_packet* ${wave_scope}reply_level"]
    # Some tools preserve the line RAM's hierarchical name and some keep
    # only the registered read output. The guest rdata and handshake remain.
    set wave_reply_dst [get_registers "${wave_scope}rdata* ${wave_scope}reply_sync*"]
}
set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "unexpected timing corners"}
set selector {dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    dict for {bus reg} $trace_regs {
        foreach direction {-from -to} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind $direction $reg -npaths 1]
                if {[get_collection_size $paths] != 1} {error "missing $kind $direction $bus at $model"}
                foreach_in_collection path $paths {
                    observe_connection $bus [get_node_info -name [get_path_info -from $path]] [get_node_info -name [get_path_info -to $path]]
                    puts $trace_timing [join [list $model $bus $direction $kind \
                        [get_node_info -name [get_path_info -from $path]] [get_node_info -name [get_path_info -to $path]] \
                        [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] \
                        [get_clock_info -name [get_path_info -to_clock $path]]] "\t"]
                }
            }
        }
    }
    dict for {name reg} $pvr_tension {
        foreach direction {-from -to} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind $direction $reg -npaths 1]
                if {[get_collection_size $paths] != 1} {error "missing $kind $direction $name at $model"}
                foreach_in_collection path $paths {
                    set source [get_path_info -from $path]
                    set sink [get_path_info -to $path]
                    set source_name [get_node_info -name $source]
                    set sink_name [get_node_info -name $sink]
                    observe_connection $name $source_name $sink_name
                    puts $pvr_timing [join [list $model $name $direction $kind \
                        $source_name $sink_name \
                        [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] \
                        [get_clock_info -name [get_path_info -to_clock $path]]] "\t"]
                    if {$direction eq "-to" && [string first $mode_prefix $name] == 0 &&
                        $source_name eq $boot_running} {
                        dict set c2_paths [list $name $direction $source_name] boot
                    }
                    if {$direction eq "-from" && [string first $mirror_prefix $name] == 0 &&
                        [string first $vram_scope $sink_name] == 0} {
                        dict set c2_paths [list $name $direction $sink_name] mirror
                    }
                }
            }
        }
    }
    dict for {name pattern} $chains {
        set reg [get_registers $pattern]
        foreach kind {recovery removal} {
            set paths [get_timing_paths -$kind -from $reg -npaths 4096 -nworst 1]
            paths_to_tsv $timing $model $name $kind $paths 4096
            if {$profile eq "wet" && $name eq "fabric"} {
                wet_clear_witness $wave_clear $model $kind $reg $paths
            }
        }
    }
    set sink [get_registers $selector]
    if {[get_collection_size $sink] != 1} {error "unexpected Bank B hard-IP endpoint"}
    foreach kind {setup hold} {
        paths_to_tsv $timing $model bank_b $kind [get_timing_paths -$kind -to $sink -npaths 64 -nworst 1] 64
        if {$wave_enabled} {
            paths_to_tsv $wave_timing $model sdram_input $kind [get_timing_paths -$kind -from $wave_dq -npaths 512 -nworst 1] 512
            paths_to_tsv $wave_timing $model sdram_output $kind [get_timing_paths -$kind -to $wave_ports -npaths 512 -nworst 1] 512
            paths_to_tsv $wave_timing $model sdram_request $kind [
                get_timing_paths -$kind -from $wave_request_src -to $wave_request_dst -npaths 512 -nworst 1] 512
            paths_to_tsv $wave_timing $model sdram_reply $kind [
                get_timing_paths -$kind -from $wave_reply_src -to $wave_reply_dst -npaths 512 -nworst 1] 512
        }
    }
}
close $pvr_timing
close $timing
close $trace_timing
if {$profile eq "wet"} {close $wave_clear}
if {$wave_enabled} {close $wave_timing}
# The path itself must have all the normal corner checks. Independently
# record its fitted source, direct upload grant and adapter output cone.
set c2_cones [open [file join $output pvr-c2-cones.tsv] w]
set grant_prefix "$pvr_machine"
append grant_prefix renderer.select_direct
set data_prefix [format {%srdata[} $vram_scope]
set address_prefix [format {%scaptured_address[} $vram_scope]
dict for {link route} $c2_paths {
    lassign $link target direction peer
    if {$route eq "boot"} {
        foreach_in_collection node [get_fanins [exact_register $target]] {
            if {[get_node_info -name $node] eq $peer} {
                puts $c2_cones [join [list {*}$link source $peer] "\t"]
            }
        }
    } else {
        set alias [exact_register $peer]
        foreach_in_collection node [get_fanins $alias] {
            set name [get_node_info -name $node]
            if {$name eq $target} {
                puts $c2_cones [join [list {*}$link source $name] "\t"]
            } elseif {[string first $grant_prefix $name] == 0} {
                puts $c2_cones [join [list {*}$link grant $name] "\t"]
            }
        }
        foreach_in_collection node [get_fanouts $alias] {
            set name [get_node_info -name $node]
            if {[string first $data_prefix $name] == 0 || [string first $address_prefix $name] == 0} {
                puts $c2_cones [join [list {*}$link result $name] "\t"]
            }
        }
    }
}
close $c2_cones

# Independently time each exact pair whose peer was seen in an advisory
# worst-path report. A pair can be worst at only one corner or for hold only.
set controller_meta {dreamcast_guest|controller_sync[0]}
set controller_ready {dreamcast_guest|controller_sync[1]}
if {[dict exists $observed_connections [list $controller_meta $controller_ready]]} {
    set controller_copy "${controller_ready}~DUPLICATE"
    # Discover the replica independently of its data or reset driver. A
    # miswired register must fail the pair/cone checks, even if it no longer
    # appears in the first stage's fanout.
    foreach_in_collection reg [get_registers -nowarn $controller_copy] {
        if {[get_node_info -name $reg] eq $controller_copy} {
            dict set observed_connections [list $controller_meta $controller_copy] 1
        }
    }
}
set connection_cones [open [file join $output pvr-connection-cones.tsv] w]
set connection_timing [open [file join $output pvr-connection-timing.tsv] w]
set connection_regs [dict create]
foreach pair [dict keys $observed_connections] {
    set source [lindex $pair 0]
    if {$source in {{dreamcast_guest|console|machine|pvr_config|render_pending~DUPLICATE}
                    {dreamcast_guest|console|machine|renderer.frame|decoder|state[1]~DUPLICATE}
                    {dreamcast_guest|console|gdrom|ticks[28]~DUPLICATE}}} {
        lappend extra_cones [lindex [split $source ~] 0]
    }
}
set cone_nodes [lsort -unique [concat $extra_cones {*}[dict keys $observed_connections]]]
foreach name $cone_nodes {
    set reg [exact_register $name]
    dict set connection_regs $name $reg
    foreach_in_collection peer [get_fanins $reg] {
        puts $connection_cones [join [list $name IN [get_node_info -name $peer]] "\t"]
    }
    foreach_in_collection peer [get_fanouts $reg] {
        puts $connection_cones [join [list $name OUT [get_node_info -name $peer]] "\t"]
    }
}
close $connection_cones
if {[dict size $observed_connections]} {
    foreach_in_collection corner $corners {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach pair [dict keys $observed_connections] {
            lassign $pair source sink
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from [dict get $connection_regs $source] \
                               -to [dict get $connection_regs $sink] -npaths 1 -nworst 1]
                if {[get_collection_size $paths] != 1} {error "missing $kind path between $source and $sink at $model"}
                foreach_in_collection path $paths {
                    puts $connection_timing [join [list $model $kind [get_node_info -name [get_path_info -from $path]] \
                        [get_node_info -name [get_path_info -to $path]] [get_path_info -slack $path] \
                        [get_clock_info -name [get_path_info -from_clock $path]] \
                        [get_clock_info -name [get_path_info -to_clock $path]]] "\t"]
                }
            }
        }
    }
}
close $connection_timing
delete_timing_netlist
project_close
