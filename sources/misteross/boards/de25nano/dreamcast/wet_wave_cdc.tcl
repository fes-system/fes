# Wet wave CDC readout from a private fitted database; no SDC changes.
load_package sta
load_package atoms
set opb [expr {[llength $quartus(args)] == 4 && [lindex $quartus(args) 3] eq "opb"}]
set road [expr {[llength $quartus(args)] == 4 && [lindex $quartus(args) 3] eq "road"}]
set city [expr {[llength $quartus(args)] == 4 && [lindex $quartus(args) 3] in {city road opb}}]
set combined [expr {[llength $quartus(args)] == 4 && [lindex $quartus(args) 3] eq "combined"}]
if {!$city && !$combined && [llength $quartus(args)] != 3} { error "need fitted project, new output, literal endpoint inventory" }
lassign $quartus(args) project output inventory
set output [file normalize $output]
set inventory [file normalize $inventory]
if {[file exists $output] || [string first "[file normalize $project]/" "$output/"]==0} { error "output already exists or is within project" }
set expected_arcs {}
set f [open $inventory r]
try {
    while {[gets $f line] >= 0} {
        set row [split $line "\t"]
        if {[llength $row]!=5} {error "bad expected CDC arc row"}
        lappend expected_arcs $row
    }
} finally {close $f}
if {[llength $expected_arcs]!=70} {error "wrong expected arc count"}
set expected_corners {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist

proc names {coll} {
    set n {}
    foreach_in_collection item $coll { lappend n [get_node_info -name $item] }
    return [lsort $n]
}
proc endpoint {kind name} {
    global fabric_regs request_regs
    if {$kind eq "reg" && [info exists request_regs] && [dict exists $request_regs $name]} {
        return [dict get $request_regs $name]
    }
    if {$kind eq "reg" && [info exists fabric_regs] && [dict exists $fabric_regs $name]} {
        return [dict get $fabric_regs $name]
    }
    if {$kind eq "reg"} {
        set coll [get_registers -nowarn $name]
    } else {
        set coll [get_pins -compatibility_mode -nocase -nowarn $name]
    }
    if {[names $coll] ne [list $name]} { error "missing or ambiguous exact $kind $name" }
    return $coll
}
# Compatibility queries may return both literal D pins for a copied FF.
# Recover the exact requested pin and separately prove every fitted load.
proc literal_pin {name} {
    set hits {}
    foreach_in_collection pin [get_pins -compatibility_mode -nocase -nowarn $name] {
        if {[get_node_info -name $pin] eq $name} {lappend hits $pin}
    }
    if {[llength $hits]!=1} {error "missing or ambiguous literal bulk pin $name"}
    return [lindex $hits 0]
}
proc replica_cmp_ports {stream targets pattern {record_q 0}} {
    if {[llength $targets]==1 && !$record_q} {return}
    read_atom_netlist -type cmp
    # Match broad family, then exact identity, never interpret bit brackets
    # as a glob when discovering physical copies.
    set seen {}
    foreach_in_collection atom [get_atom_nodes -matching $pattern] {
        set name [get_atom_node_info -node $atom -key NAME]
        if {$name ni $targets} {
            if {$record_q && [string match $pattern $name]} {error "unexpected CMP physical family member $name"}
            continue
        }
        if {$name in $seen} {error "ambiguous physical replica FF $name"}
        if {$::city && $record_q} {
            foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
                if {[get_atom_node_info -node $atom -key $key] ne "0"} {error "unexpected City FF mode $key on $name"}
            }
        }
        lappend seen $name
        puts $stream [join [list REG [lindex $targets 0] $name $atom [get_atom_node_info -node $atom -key TYPE] \
            [get_atom_node_info -node $atom -key LOCATION]] "\t"]
        if {$record_q} {
            foreach o [get_atom_oports -node $atom] {
                set typ [get_atom_port_info -node $atom -port_id $o -type oport -key type]
                set signal [get_atom_port_info -node $atom -port_id $o -type oport -key name]
                set peers [get_atom_port_info -node $atom -port_id $o -type oport -key fanout]
                puts $stream [join [list OUT [lindex $targets 0] $name $o $typ $signal [llength $peers]] "\t"]
                foreach peer $peers {
                    if {[llength $peer]!=2} {error "invalid physical request Q receiver"}
                    lassign $peer a p
                    puts $stream [join [list Q [lindex $targets 0] $name $o $a $p \
                        [get_atom_node_info -node $a -key NAME] [get_atom_node_info -node $a -key TYPE] \
                        [get_atom_port_info -node $a -port_id $p -type iport -key type]] "\t"]
                }
            }
        }
        foreach port [get_atom_iports -node $atom] {
            set fields {}
            foreach key {type literal_index is_logical_gnd is_logical_vcc is_inverted fanin} {
                lappend fields [get_atom_port_info -node $atom -port_id $port -type iport -key $key]
            }
            lassign $fields type literal gnd vcc invert fanin
            if {[llength $fanin] ni {0 2}} {error "invalid physical replica pin driver"}
            lassign $fanin driver op
            set origin {}; set signal {}
            if {[llength $fanin]} {
                set origin [get_atom_node_info -node $driver -key NAME]
                set signal [get_atom_port_info -node $driver -port_id $op -type oport -key name]
            }
            puts $stream [join [list IN [lindex $targets 0] $name $port $type $literal $gnd $vcc $invert $driver $op $origin $signal] "\t"]
        }
    }
    if {[lsort $seen] ne $targets} {error "missing exact physical replica instance"}
    unload_atom_netlist
}
# TimeQuest may match both physical copies for the bracketed basename.
# Enumerate the exact family, keep distinct handles, and bind each live D
# endpoint to its own unique source. Never relabel a replica path as original.
set fab_stage0 {dreamcast_guest|console|wave_service|fab_rst[0]}
set fab_base {dreamcast_guest|console|wave_service|fab_rst[1]}
set fab_copy "$fab_base~DUPLICATE"
set fabric_regs {}
foreach_in_collection reg [get_registers -nowarn {dreamcast_guest|console|wave_service|fab_rst*}] {
    set n [get_node_info -name $reg]
    if {[string first $fab_base $n]!=0} {continue}
    if {[dict exists $fabric_regs $n]} {error "ambiguous literal fabric reset FF $n"}
    dict set fabric_regs $n $reg
}
set fab_names [lsort [dict keys $fabric_regs]]
if {$fab_names ne [list $fab_base] && $fab_names ne [list $fab_base $fab_copy]} {
    error "unexpected fabric reset stage-1 register inventory: $fab_names"
}
set fab_topo [open [file join $output fab-topology.tsv] w]
set fab_pins {}
foreach n $fab_names {
    set pin [literal_pin "$n|d"]
    if {[names [get_fanouts -no_logic -through $pin [endpoint reg $fab_stage0]]] ne [list $n]} {
        error "fabric reset stage-0 does not drive exact $n D"
    }
    dict set fab_pins $n $pin
    puts $fab_topo [join [list REG $n] "\t"]
    puts $fab_topo [join [list LOCAL_D $n "$n|d" $fab_stage0] "\t"]
}
set live_arcs {}
foreach arc $expected_arcs {
    lassign $arc role src sink fc tc
    if {$role eq "live_cross" && $src eq $fab_base} {
        set pin [literal_pin "$sink|d"]
        set live_sources {}
        foreach n $fab_names {
            set peers [names [get_fanouts -through $pin [dict get $fabric_regs $n]]]
            if {$peers eq [list $sink]} {
                lappend live_sources $n
            } elseif {[llength $peers]} {
                error "unexpected fabric-live D fanout for $n -> $sink"
            }
        }
        if {[llength $live_sources]!=1} {error "missing or ambiguous fabric-live D source for $sink"}
        set n [lindex $live_sources 0]
        puts $fab_topo [join [list LIVE_D $n $sink "$sink|d"] "\t"]
        lappend live_arcs [list $role $n $sink $fc $tc]
    } else {
        lappend live_arcs $arc
    }
}
close $fab_topo
if {$fab_copy in $fab_names} {
    lappend live_arcs [list local_reset_release $fab_stage0 $fab_copy holly holly]
}
# Both reviewed layouts use a single physical Q directly into stage 0.
set req_base {dreamcast_guest|console|wave_service|bridge|request_level}
set req_copy "$req_base~DUPLICATE"
set req_stage0 {dreamcast_guest|console|wave_service|bridge|request_sync[0]}
set request_regs {}
foreach_in_collection reg [get_registers -nowarn "$req_base*"] {
    set n [get_node_info -name $reg]
    if {[string first $req_base $n]!=0} {continue}
    if {[dict exists $request_regs $n]} {error "ambiguous literal request source $n"}
    dict set request_regs $n $reg
}
set req_names [lsort [dict keys $request_regs]]
if {$req_names ne [list $req_base] && $req_names ne [list $req_base $req_copy]} {
    error "unexpected fitted request source inventory: $req_names"
}
set req_pin [literal_pin "$req_stage0|d"]
set req_roots [names [get_fanins $req_pin]]
set req_direct [names [get_fanins -no_logic $req_pin]]
if {[llength $req_roots] != 1 || $req_roots ne $req_direct || [lindex $req_roots 0] ni $req_names} {
    error "ambiguous or indirect wave request launch"
}
set req_launch [lindex $req_roots 0]
if {$city && $req_launch ne $req_copy} {error "missing City request launch"}
set req_second {dreamcast_guest|console|wave_service|bridge|request_sync[1]}
set req_second_copy "$req_second~DUPLICATE"
set req_pins {}
if {$req_launch eq $req_copy} {
    set stages {}
    set stage_names [list $req_stage0 $req_second]
    if {!$city} {lappend stage_names $req_second_copy}
    foreach_in_collection n [get_registers -nowarn {*|wave_service|bridge|request_sync*}] {
        set name [get_node_info -name $n]
        if {$name ni $stage_names || [dict exists $stages $name]} {error "unexpected request synchronizer $name"}
        dict set stages $name $n
        dict set request_regs $name $n
    }
    if {[dict size $stages] != [llength $stage_names]} {error "missing request synchronizer stage"}
    set sc [dict get $stages $req_stage0]
    set sinks [lsort [lrange $stage_names 1 end]]
    if {[names [get_fanouts $sc]] ne $sinks || [names [get_fanouts -no_logic $sc]] ne $sinks} {
        error "unexpected request stage-0 Q loads"
    }
    foreach sink $sinks {
        set d [literal_pin "$sink|d"]
        if {[names [get_fanins $d]] ne [list $req_stage0] ||
            [names [get_fanins -no_logic $d]] ne [list $req_stage0] ||
            [names [get_fanouts -no_logic -through $d $sc]] ne [list $sink]} {error "wrong request release D"}
        dict set req_pins $sink $d
    }
    set renamed {}
    foreach arc $live_arcs {
        if {[lrange $arc 0 2] eq [list bridge_control_cross $req_base $req_stage0]} {
            lset arc 1 $req_launch
        }
        lappend renamed $arc
    }
    if {!$city} {lappend renamed [list bridge_control_release $req_stage0 $req_second_copy ref50 ref50]}
    set bulk_first {dreamcast_guest|console|wave_service|bulk_writes|wlive1}
    set bulk_release {dreamcast_guest|console|wave_service|bulk_writes|wlive2}
    set bulk_release_copy "$bulk_release~DUPLICATE"
    set bulk_live_names [list $bulk_first $bulk_release]
    if {!$city || $road} {lappend bulk_live_names $bulk_release_copy}
    set members {}
    foreach_in_collection n [get_registers -nowarn {*|wave_service|bulk_writes|wlive*}] {
        set name [get_node_info -name $n]
        if {$name ni $bulk_live_names || $name in $members} {error "wrong bulk FIFO live register"}
        lappend members $name
        dict set request_regs $name $n
    }
    set sinks [lsort [lrange $bulk_live_names 1 end]]
    set first [dict get $request_regs $bulk_first]
    if {[lsort $members] ne [lsort $bulk_live_names] || [names [get_fanouts $first]] ne $sinks ||
        [names [get_fanouts -no_logic $first]] ne $sinks} {error "unexpected bulk FIFO live receiver"}
    foreach sink $sinks {
        set d [literal_pin "$sink|d"]
        if {[names [get_fanins $d]] ne [list $bulk_first] ||
            [names [get_fanins -no_logic $d]] ne [list $bulk_first]} {error "wrong bulk live release D"}
        dict set req_pins $sink $d
    }
    if {!$city || $road} {lappend renamed [list live_release $bulk_first $bulk_release_copy ref50 ref50]}
    set live_arcs $renamed
}
set request_topo [open [file join $output request-topology.tsv] w]
foreach n $req_names {
    set sc [dict get $request_regs $n]
    puts $request_topo [join [list REG $n] "\t"]
    foreach_in_collection c [get_clocks -nowarn -of_objects $sc] {
        puts $request_topo [join [list CLOCK $n [get_clock_info -name $c]] "\t"]
    }
    foreach sink [names [get_fanouts $sc]] {
        puts $request_topo [join [list FANOUT $n $sink] "\t"]
    }
    set reaches [names [get_fanouts -through $req_pin $sc]]
    if {($n eq $req_launch && $reaches ne [list $req_stage0]) ||
        ($n ne $req_launch && [llength $reaches])} {
        error "unexpected request source through the exact synchronizer D"
    }
    foreach sink $reaches {
        puts $request_topo [join [list D_CONNECTION $n $sink "$sink|d"] "\t"]
    }
}
foreach n $req_roots {puts $request_topo [join [list D_ROOT $req_stage0 $n] "\t"]}
foreach n $req_direct {puts $request_topo [join [list D_DIRECT $req_stage0 $n] "\t"]}
close $request_topo
# Prove the complete stage-0 Q fanout before timing every literal stage-1 D.
set init_family {dreamcast_guest|console|wave_service|bridge|initialized_sync}
set init_zero "${init_family}\[0\]"
set init_base "${init_family}\[1\]"
set init_copy "${init_base}~DUPLICATE"
set init_regs {}
foreach_in_collection reg [get_registers -nowarn "$init_family*"] {
    set n [get_node_info -name $reg]
    if {[string first $init_family $n]!=0} {continue}
    if {[dict exists $init_regs $n]} {error "ambiguous literal initialized synchronizer FF $n"}
    dict set init_regs $n $reg
}
set init_names [lsort [dict keys $init_regs]]
if {$init_names ne [list $init_zero $init_base] && $init_names ne [list $init_zero $init_base $init_copy]} {
    error "unexpected fitted initialized synchronizer inventory: $init_names"
}
set init_sinks [lrange $init_names 1 end]
set init_src [dict get $init_regs $init_zero]
set init_topo [open [file join $output initialized-topology.tsv] w]
foreach n $init_names {
    puts $init_topo [join [list REG $n] "\t"]
}
if {[names [get_fanouts $init_src]] ne $init_sinks ||
    [names [get_fanouts -no_logic $init_src]] ne $init_sinks} {error "unexpected initialized stage-0 Q fanout"}
set init_pins {}
foreach n $init_sinks {
    set d [literal_pin "$n|d"]
    if {[names [get_fanins $d]] ne [list $init_zero] ||
        [names [get_fanins -no_logic $d]] ne [list $init_zero] ||
        [names [get_fanouts -no_logic -through $d $init_src]] ne [list $n]} {
        error "invalid initialized stage-0 direct Q to $n D"
    }
    dict set init_pins $n $d
    puts $init_topo [join [list D $init_zero $n "$n|d"] "\t"]
}
close $init_topo
set holistic {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set clock_roles(holly) [get_clocks $holistic]
set refport [get_ports CLOCK0_50]
if {[names $refport] ne {CLOCK0_50}} { error "wrong reference port" }
set clock_roles(ref50) [get_clocks -nowarn -of_objects $refport]
set cf [open [file join $output clocks.tsv] w]
puts $cf "role	clock	period_ns	waveform	master	targets"
foreach {role period} {holly 10.0 ref50 20.0} {
    set c $clock_roles($role)
    if {[get_collection_size $c] != 1 || abs([get_clock_info -period $c]-$period)>0.002} {
        error "unexpected $role clock collection or period"
    }
    set clock_names($role) [get_clock_info -name $c]
    puts $cf [join [list $role $clock_names($role) [get_clock_info -period $c] \
        [get_clock_info -waveform $c] [get_clock_info -master_clock $c] [names [get_clock_info -targets $c]]] "	"]
}
if {$clock_names(holly) ne $holistic || $clock_names(ref50) eq "DRAM_CLK"} { error "incorrect clock roles" }
close $cf
set pf [open [file join $output paths.tsv] w]
puts $pf "corner	kind	role	source	sink	from_clock	to_clock	slack_ns"
set corners [get_available_operating_conditions]
set models {}
set rr [open [file join $output reply-reports.tsv] w]
puts $rr "corner	kind	file"
set reply_src {dreamcast_guest|console|wave_service|bridge|reply_sync[0]}
set reply_base {dreamcast_guest|console|wave_service|bridge|reply_sync[1]}
set reply_duplicate "${reply_base}~DUPLICATE"
set reply_expected {}
foreach n [names [get_registers -nowarn {dreamcast_guest|console|wave_service|bridge|reply_sync*}]] {
    if {[string first $reply_base $n]==0} {lappend reply_expected $n}
}
if {$reply_expected ne [list $reply_base] && $reply_expected ne [list $reply_base $reply_duplicate]} {
    error "unexpected exact fitted reply D register inventory: $reply_expected"
}
set reply_sc [endpoint reg $reply_src]
set reply_direct [names [get_fanouts -no_logic $reply_sc]]
if {$reply_direct ne $reply_expected} {error "reply stage-0 direct fanout differs from its fitted D register inventory"}
set rt [open [file join $output reply-topology.tsv] w]
foreach n [list $reply_src {*}$reply_expected] {puts $rt [join [list REG $n] "\t"]}
foreach n $reply_direct {puts $rt [join [list DIRECT_FANOUT $n] "\t"]}
foreach n $reply_expected {
    set pin [literal_pin "$n|d"]
    if {[names [get_fanouts -through $pin $reply_sc]] ne [list $n]} {error "reply source does not reach exact $n D"}
    puts $rt [join [list D_CONNECTION $n "$n|d" $n] "\t"]
}
close $rt
set sf [open [file join $output skew-reports.tsv] w]
puts $sf "corner\tfile"
set bulk_src {dreamcast_guest|console|wave_service|bulk_completion_sync[1]}
set bulk_base {dreamcast_guest|console|wave_service|bulk_completion_sync[2]}
set bulk_copy "${bulk_base}~DUPLICATE"
set bulk_sc [endpoint reg $bulk_src]
set bulk_regs {}
foreach n [names [get_registers -nowarn {dreamcast_guest|console|wave_service|bulk_completion_sync*}]] {
    if {[string first $bulk_base $n]==0} {lappend bulk_regs $n}
}
if {$bulk_regs ne [list $bulk_base] && $bulk_regs ne [list $bulk_base $bulk_copy]} {
    error "unexpected exact fitted stage-2 bulk register inventory: $bulk_regs"
}
if {[names [get_fanouts -no_logic $bulk_sc]] ne $bulk_regs} {
    error "bulk stage-1 direct fanout differs from exact stage-2 inventory"
}
if {$road || $opb || $combined} {
    # One physical output crosses to Holly. The joint fit also feeds local
    # feedback on that same FF. Require the exact register inventory.
    set launch {dreamcast_guest|console|wave_service|bulk_completion}
    set first_sync {dreamcast_guest|console|wave_service|bulk_completion_sync[0]}
    set completion_regs [lsort [list $launch "$launch~DUPLICATE" $first_sync $bulk_src {*}$bulk_regs]]
    if {$combined} {set completion_regs [lsort [list $launch $first_sync $bulk_src {*}$bulk_regs]]}
    set members {}
    foreach_in_collection n [get_registers -nowarn "$launch*"] {
        set name [get_node_info -name $n]
        lappend members $name
        dict set request_regs $name $n
    }
    if {[lsort $members] ne $completion_regs} {error "wrong road completion register family $members"}

    set source [dict get $request_regs $launch]
    set pin [literal_pin "$first_sync|d"]
    set completion_sinks [list $first_sync]
    if {$combined} {set completion_sinks [lsort [list $launch $first_sync]]}
    if {[names [get_fanouts $source]] ne $completion_sinks ||
        [names [get_fanins -no_logic $pin]] ne [list $launch] ||
        [names [get_fanouts -no_logic -through $pin $source]] ne [list $first_sync]} {
        error "wrong road completion source at stage zero"
    }
    dict set req_pins $first_sync $pin
}

if {$combined} {
    set reply_origin {dreamcast_guest|console|wave_service|bridge|reply_level}
    set reply_pair [lsort [list $reply_origin "$reply_origin~DUPLICATE"]]
    set members {}
    foreach_in_collection n [get_registers -nowarn "$reply_origin*"] {
        set name [get_node_info -name $n]
        lappend members $name
        dict set request_regs $name $n
    }
    if {[lsort $members] ne $reply_pair} {error "wrong reply pair $members"}
    set stage {dreamcast_guest|console|wave_service|bridge|reply_sync[0]}
    if {[names [get_fanins -no_logic [literal_pin "$stage|d"]]] ne [list $reply_origin]} {error "wrong reply launch"}
}
set bf [open [file join $output bulk-topology.tsv] w]
puts $bf "role\tregister\tpin\tpeer"
foreach n $bulk_regs {
    foreach suffix {d sclr clk} {
        set pin [literal_pin "$n|$suffix"]
        if {$suffix eq "d"} {
            set bulk_pins($n) $pin
            if {[names [get_fanouts -no_logic -through $pin $bulk_sc]] ne [list $n]} {
                error "bulk stage-1 is not direct to $n D"
            }
        }
        foreach peer [names [get_fanins $pin]] {
            puts $bf [join [list root $n "$n|$suffix" $peer] "\t"]
        }
    }
}
close $bf
set br [open [file join $output bulk-reports.tsv] w]
puts $br "corner\tkind\tsink\tfile"
set ir [open [file join $output initialized-reports.tsv] w]
puts $ir "corner\tkind\tfile"
set mr 0
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach arc $live_arcs {
        lassign $arc role src sink fc tc
        set sc [endpoint reg $src]
        if {$role eq "bridge_control_release" && $src eq $reply_src && $sink eq $reply_base} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from $sc -npaths 256 -nworst 1]
                if {[get_collection_size $paths] != [llength $reply_expected]} {
                    error "$model $kind reply path count differs from exact fitted D destinations"
                }
                set seen {}
                foreach_in_collection path $paths {
                    set a [get_node_info -name [get_path_info -from $path]]
                    set b [get_node_info -name [get_path_info -to $path]]
                    # TimeQuest may print the register or literal D. Do not
                    # normalize arbitrary hierarchy, replica or pin suffixes.
                    if {$b eq "$reply_base|d"} { set b $reply_base }
                    if {$b eq "$reply_duplicate|d"} { set b $reply_duplicate }
                    set x [get_clock_info -name [get_path_info -from_clock $path]]
                    set y [get_clock_info -name [get_path_info -to_clock $path]]
                    set slack [get_path_info -slack $path]
                    if {$a ne $reply_src || $b ni $reply_expected || $x ne $clock_names(holly) ||
                        $y ne $clock_names(holly) || ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                        error "$model $kind unexpected reply replica path $a -> $b / $x -> $y ($slack)"
                    }
                    lappend seen $b
                    puts $pf [join [list $model $kind $role $a $b $x $y $slack] "	"]
                }
                if {[lsort $seen] ne $reply_expected} { error "$model $kind duplicate/incomplete reply replica set" }
                set name "reply-$mr-$kind.rpt"
                report_timing -$kind -from $sc -npaths 256 -nworst 1 -detail full_path -file [file join $output $name]
                puts $rr [join [list $model $kind $name] "	"]
            }
            continue
        }
        if {$role eq "bulk_complete" && $src eq $bulk_src && $sink eq $bulk_base} {
            foreach kind {setup hold} {
                set i 0
                foreach n $bulk_regs {
                    set pin $bulk_pins($n)
                    set paths [get_timing_paths -$kind -from $sc -to $pin -npaths 1]
                    if {[get_collection_size $paths]!=1} {error "$model $kind missing exact bulk D path $n"}
                    foreach_in_collection path $paths {
                        set a [get_node_info -name [get_path_info -from $path]]
                        set b [get_node_info -name [get_path_info -to $path]]
                        set x [get_clock_info -name [get_path_info -from_clock $path]]
                        set y [get_clock_info -name [get_path_info -to_clock $path]]
                        set slack [get_path_info -slack $path]
                        if {$a ne $src || ($b ne $n && $b ne "$n|d") || $x ne $holistic || $y ne $holistic ||
                            ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                            error "$model $kind invalid exact bulk D path $a -> $b"
                        }
                        puts $pf [join [list $model $kind $role $a $b $x $y $slack] "\t"]
                    }
                    set file "bulk-$mr-$kind-$i.rpt"
                    incr i
                    report_timing -$kind -from $sc -to $pin -npaths 1 -detail full_path -file [file join $output $file]
                    puts $br [join [list $model $kind $n $file] "\t"]
                }
            }
            continue
        }
        if {$role eq "bridge_initialized_release"} {
            foreach kind {setup hold} {
                foreach n $init_sinks {
                    set paths [get_timing_paths -$kind -from $init_src -to [dict get $init_pins $n] -npaths 1]
                    if {[get_collection_size $paths]!=1} {error "$model $kind missing initialized D path $n"}
                    foreach_in_collection path $paths {
                        set a [get_node_info -name [get_path_info -from $path]]
                        set b [get_node_info -name [get_path_info -to $path]]
                        set x [get_clock_info -name [get_path_info -from_clock $path]]
                        set y [get_clock_info -name [get_path_info -to_clock $path]]
                        set slack [get_path_info -slack $path]
                        if {$a ne $init_zero || ($b ne $n && $b ne "$n|d") || $x ne $holistic || $y ne $holistic ||
                            ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                            error "$model $kind invalid exact initialized D path $a -> $b ($slack)"
                        }
                        puts $pf [join [list $model $kind $role $a $b $x $y $slack] "\t"]
                    }
                }
                set opts [list -$kind -from $init_src -npaths 256 -nworst 1]
                if {[get_collection_size [get_timing_paths {*}$opts]] != [llength $init_sinks]} {
                    error "$model $kind initialized timed Q fanout differs from its fitted D destinations"
                }
                set file "initialized-$mr-$kind.rpt"
                report_timing {*}$opts -detail full_path -file [file join $output $file]
                puts $ir [join [list $model $kind $file] "\t"]
            }
            continue
        }
        if {[dict exists $req_pins $sink]} {
            set dc [dict get $req_pins $sink]
        } elseif {[dict exists $fab_pins $sink]} {
            set dc [dict get $fab_pins $sink]
        } else {
            set dc [endpoint pin "$sink|d"]
        }
        foreach kind {setup hold} {
            set paths [get_timing_paths -$kind -from $sc -to $dc -npaths 1]
            if {[get_collection_size $paths] != 1} { error "$model $kind missing path $src -> $sink" }
            foreach_in_collection path $paths {
                set a [get_node_info -name [get_path_info -from $path]]
                set b [get_node_info -name [get_path_info -to $path]]
                set x [get_clock_info -name [get_path_info -from_clock $path]]
                set y [get_clock_info -name [get_path_info -to_clock $path]]
                set slack [get_path_info -slack $path]
                puts $pf [join [list $model $kind $role $a $b $x $y $slack] "	"]
                if {$a ne $src || ($b ne $sink && $b ne "$sink|d") || $x ne $clock_names($fc) ||
                    $y ne $clock_names($tc) || ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                    error "$model $kind invalid path identity/slack $a -> $b / $x -> $y ($slack)"
                }
            }
        }
    }
    set skew_file "skew-$mr.rpt"
    report_max_skew -detail summary -file [file join $output $skew_file]
    puts $sf [join [list $model $skew_file] "\t"]
    incr mr
}
close $ir
close $br
close $sf
close $rr
close $pf
if {[lsort $models] ne [lsort $expected_corners]} { error "unexpected timing corner inventory" }
report_exceptions -file [file join $output exceptions.rpt]
report_sdc -ignored -file [file join $output ignored.rpt]
delete_timing_netlist
if {$combined} {
    set raw [open [file join $output reply-launch-cmp.tsv] w]
    replica_cmp_ports $raw $reply_pair {*|wave_service|bridge|reply_level*} 1
    close $raw
}
set cmp [open [file join $output bulk-cmp.tsv] w]
replica_cmp_ports $cmp $bulk_regs {*|wave_service|bulk_completion_sync*}
close $cmp
if {$road || $opb || $combined} {
    set cmp [open [file join $output bulk-launch-cmp.tsv] w]
    replica_cmp_ports $cmp $completion_regs {*|wave_service|bulk_completion*} 1
    close $cmp
}
set cmp [open [file join $output fab-cmp.tsv] w]
replica_cmp_ports $cmp $fab_names {*|wave_service|fab_rst*}
close $cmp
set cmp [open [file join $output request-cmp.tsv] w]
replica_cmp_ports $cmp $req_names {*|wave_service|bridge|request_level*} 1
close $cmp
if {$req_launch eq $req_copy} {
    set cmp [open [file join $output request-release-cmp.tsv] w]
    replica_cmp_ports $cmp $stage_names {*|wave_service|bridge|request_sync*} 1
    close $cmp
    set cmp [open [file join $output bulk-live-cmp.tsv] w]
    replica_cmp_ports $cmp $bulk_live_names {*|wave_service|bulk_writes|wlive*} 1
    close $cmp
}
set cmp [open [file join $output initialized-cmp.tsv] w]
replica_cmp_ports $cmp $init_names {*|wave_service|bridge|initialized_sync*} 1
close $cmp
project_close
