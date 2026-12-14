load_package sta
load_package atoms
if {[llength $quartus(args)] != 2} {error "expected project and new reports directory"}
lassign $quartus(args) project directory
set directory [file normalize $directory]
if {[file exists $directory]} {error "area route output already exists"}
file mkdir $directory
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set ap {dreamcast_guest|console|aica|}
set wet ${ap}wet_audio.
set wetbit [format {%swet_routes[1][0]} $wet]
set tap ${wetbit}~BLOCK_INPUT_MUX_PASSTHROUGH_X102_Y12_N0_I13_dff
set frame [format {%sframe_routes[1][0]} $wet]
set bypass ${frame}~.comb
set enable ${frame}~ENA_dff
set clear ${wet}effect|dsp|unsupported~DUPLICATESCLR_dff
set accepted [format {%saccepted_routes[1][0]} $wet]
set mixer [format {%soutput_mix|controls[1][0]} $wet]
set pcm ${ap}dry_audio.with_dsp_voice.mixer|pcm_valid
set requested [list $wetbit $tap $bypass $enable $clear $accepted $mixer $pcm]
set native {}
foreach_in_collection n [get_registers -nowarn "$ap*"] {
    set name [get_node_info -name $n]
    if {$name in $requested} {
        if {[dict exists $native $name]} {error "duplicate register $name"}
        dict set native $name $n
    }
}
if {[dict size $native] != [llength $requested]} {error "missing physical register"}
foreach bank {wet_routes frame_routes accepted_routes output_mix|controls} {
    set bank_nodes($bank) [get_registers -nowarn "$wet$bank*"]
}
set expected_counts {145 145 144 144}
foreach bank {wet_routes frame_routes accepted_routes output_mix|controls} count $expected_counts {
    if {[get_collection_size $bank_nodes($bank)] != $count} {error "wrong $bank bank"}
}
set inventory [open [file join $directory inventory.tsv] w]
foreach bank {wet_routes frame_routes accepted_routes output_mix|controls} {
    foreach_in_collection n $bank_nodes($bank) {
        set clocks {}
        foreach_in_collection c [get_clocks -of_objects $n] {lappend clocks [get_clock_info -name $c]}
        puts $inventory [join [list $bank [get_node_info -name $n] $clocks] "\t"]
    }
}
close $inventory
set svc {dreamcast_guest|console|wave_service|}
set pending "${svc}reset_pending~DUPLICATE"
set sealed "${svc}group|sealed"
set reset_targets [list $pending $sealed "$sealed~DUPLICATE"]
foreach_in_collection n [get_registers -nowarn "$svc*"] {
    set name [get_node_info -name $n]
    if {$name ni $reset_targets} {continue}
    if {[dict exists $native $name]} {error "duplicate reset FF"}
    dict set native $name $n
}
# These two TMC-20602 endpoints are outside the already-reviewed PVR and
# reset inventories. Record their entire first-register cones and the worst
# path in each direction without filtering its peer or launch clock.
set machine {dreamcast_guest|console|machine|}
set tension [dict create half_offset "${machine}renderer.texture_half_offset~_Duplicate_1" \
                         g2_word [format {%sg2|write_word[2]} $machine]]
set cones [open [file join $directory tension-cones.tsv] w]
dict for {role name} $tension {
    set hits {}
    foreach_in_collection n [get_registers -nowarn $name] {
        if {[get_node_info -name $n] eq $name} {lappend hits $n}
    }
    if {[llength $hits] != 1} {error "ambiguous tension endpoint $name"}
    set n [lindex $hits 0]
    dict set native $name $n
    foreach {direction query} {in get_fanins out get_fanouts} {
        foreach_in_collection peer [$query $n] {
            puts $cones [join [list $role $direction [get_node_info -name $peer]] "\t"]
        }
    }
}
close $cones
proc rows {f label kind mode paths cap} {
    set count [get_collection_size $paths]
    if {$count==0 || $count >= $cap} {error "empty or truncated $label $kind at $mode"}
    foreach_in_collection path $paths {
        set fields [list $mode $label $kind]
        foreach key {-from -to} {lappend fields [get_node_info -name [get_path_info $key $path]]}
        foreach key {-from_clock -to_clock} {lappend fields [get_clock_info -name [get_path_info $key $path]]}
        lappend fields [get_path_info -slack $path]
        puts $f [join $fields "\t"]
    }
}
set out [open [file join $directory native-paths.tsv] w]
puts $out "corner\trole\tkind\tsource\tsink\tfrom_clock\tto_clock\tslack_ns"
set tension_paths [open [file join $directory tension-paths.tsv] w]
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set mode [get_operating_conditions_info -display_name $corner]
    foreach kind {setup hold} {
        dict for {role name} $tension {
            foreach direction {-from -to} {
                rows $tension_paths "$role/$direction" $kind $mode \
                    [get_timing_paths -$kind $direction [dict get $native $name] -npaths 1] 2
            }
        }
        foreach {role src dst} {wet_frame wet_routes frame_routes frame_accept frame_routes accepted_routes accept_mix accepted_routes output_mix|controls} {
            rows $out $role $kind $mode [get_timing_paths -$kind -from $bank_nodes($src) -to $bank_nodes($dst) -npaths 1024 -nworst 1] 1024
        }
        foreach sink [list $sealed "$sealed~DUPLICATE"] {
            rows $out pending_seal $kind $mode [get_timing_paths -$kind -from [dict get $native $pending] \
                -to [dict get $native $sink] -npaths 4 -nworst 1] 4
        }
        foreach {src dst} [list $wetbit $tap $tap $bypass $enable $bypass $clear $bypass $tap $accepted $enable $accepted $clear $accepted $accepted $mixer] {
            rows $out special $kind $mode [get_timing_paths -$kind -from [dict get $native $src] -to [dict get $native $dst] -npaths 4 -nworst 1] 4
        }
    }
}
close $out
close $tension_paths
delete_timing_netlist
read_atom_netlist -type cmp
set f [open [file join $directory native-ffs.tsv] w]
foreach_in_collection n [get_atom_nodes -matching "$ap*"] {
    set name [get_atom_node_info -node $n -key NAME]
    if {$name ni $requested} continue
    puts $f [join [list FF $name [get_atom_node_info -node $n -key TYPE] [get_atom_node_info -node $n -key LOCATION]] "\t"]
    foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
        puts $f [join [list MODE $name $key [get_atom_node_info -node $n -key $key]] "\t"]
    }
    foreach p [get_atom_iports -node $n] {
        set fields [list PIN $name]
        foreach key {type is_logical_gnd is_logical_vcc is_inverted} {lappend fields [get_atom_port_info -node $n -port_id $p -type iport -key $key]}
        set source [get_atom_port_info -node $n -port_id $p -type iport -key fanin]
        if {[llength $source] == 2} {lassign $source a po; lappend fields [get_atom_node_info -node $a -key NAME] [get_atom_port_info -node $a -port_id $po -type oport -key name]}
        puts $f [join $fields "\t"]
    }
}
close $f
unload_atom_netlist
project_close
