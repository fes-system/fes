# Read the live wet route epoch bus from the fitted project.
# This collector neither changes constraints nor decides release eligibility.
load_package sta
load_package atoms
if {[llength $quartus(args)] ni {2 3}} {error "need project and new output"}
lassign $quartus(args) project output layout
if {$layout ni {{} city road opb disc combined}} {error "unknown mixer layout"}
set output [file normalize $output]
if {[file exists $output]} {error "output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist

proc nodename {x} { return [get_node_info -name $x] }
set ap {dreamcast_guest|console|aica|}
set eligible_copies {}
foreach {role leaves} {
    wet_routes {{data[1]} {data[2]} {data[3]} {data[4]} {data[8]} {data[9]} {data[10]} {data[11]} {lanes[0]} {lanes[1]} write_access}
    frame_routes {{dry_audio.with_dsp_voice.mixer|state.IDLE}}
    accepted_routes {{dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM}}
} {
    foreach leaf $leaves {
        dict set eligible_copies "$ap$leaf~DUPLICATE" [list $role "$ap$leaf"]
    }
}
if {$layout eq "road"} {
    set data0 [format {%sdata[0]} $ap]
    dict set eligible_copies "$data0~DUPLICATE" [list wet_routes $data0]
}
if {$layout eq "combined"} {
    foreach {role leaves} {
        wet_routes {{access_address[7]} {access_address[9]} {access_address[11]} {access_address[14]}}
        frame_routes {{control|phase[16]} {control|phase[25]}}
        accepted_routes {{wet_audio.effect|regs|program_words[1]} {wet_audio.effect|regs|program_words[3]} {wet_audio.effect|regs|program_words[5]} {wet_audio.effect|regs|program_words[6]} {wet_audio.effect|regs|program_words[8]} wet_audio.deferred_begin}
    } {
        foreach leaf $leaves {dict set eligible_copies "$ap$leaf~DUPLICATE" [list $role "$ap$leaf"]}
    }
}
set required_copies {}
proc graph {stream role reg} {
    global required_copies eligible_copies
    foreach {key dir} {from get_fanins to get_fanouts} {
        foreach_in_collection n [$dir $reg] {
            set name [nodename $n]
            if {$key eq "from" && [dict exists $eligible_copies $name]} {
                lassign [dict get $eligible_copies $name] selected root
                if {$role eq $selected} {dict set required_copies $root 1}
            }
            puts $stream [join [list $role [nodename $reg] $key $name] "\t"]
        }
    }
}
proc record_paths {stream model role kind paths cap} {
    set count [get_collection_size $paths]
    if {$count == 0 || $count >= $cap} {error "empty or truncated $role $kind paths at $model ($count / $cap)"}
    foreach_in_collection path $paths {
        puts $stream [join [list $model $role $kind \
            [nodename [get_path_info -from $path]] [nodename [get_path_info -to $path]] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] \
            [get_path_info -slack $path]] "\t"]
    }
}
set root {dreamcast_guest|console|aica|wet_audio.}
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set buses {wet_routes frame_routes accepted_routes}
set geom [open [file join $output register-cones.tsv] w]
set inv [open [file join $output register-inventory.tsv] w]
puts $geom "role\tregister\tdirection\tpeer"
puts $inv "role\tregister\tclocks"
foreach bus $buses {
    set before "$root$bus"
    set regs($bus) [get_registers -nowarn "$before*"]
    set size [get_collection_size $regs($bus)]
    if {$size != 144} {error "unexpected fitted $bus inventory: $size"}
    foreach_in_collection reg $regs($bus) {
        set name [nodename $reg]
        if {[string first $before $name] != 0} {error "unrelated register selected for $bus"}
        set names {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $reg] {
            lappend names [get_clock_info -name $c]
        }
        puts $inv [join [list $bus $name [lsort -unique $names]] "\t"]
        graph $geom $bus $reg
    }
}
close $geom
close $inv
if {$layout in {city road opb disc combined}} {
    set regs(controls) [get_registers -nowarn "${root}output_mix|controls*"]
    if {[get_collection_size $regs(controls)] != ($layout eq "city" ? 146 : 144)} {error "unexpected City control register inventory"}
}
set f [open [file join $output paths.tsv] w]
puts $f "corner\trole\tkind\tsource\tsink\tfrom_clock\tto_clock\tslack_ns"
set models {}
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach kind {setup hold} {
        if {$layout in {city road opb disc combined}} {
            record_paths $f $model accepted_to_mix $kind \
                [get_timing_paths -$kind -from $regs(accepted_routes) -to $regs(controls) -npaths 1024 -nworst 1] 1024
        }
        foreach {role a b} {mmio_to_frame wet_routes frame_routes frame_to_accepted frame_routes accepted_routes} {
            record_paths $f $model $role $kind \
                [get_timing_paths -$kind -from $regs($a) -to $regs($b) -npaths 1024 -nworst 1] 1024
        }
    }
}
close $f
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected fitted corners"
}
delete_timing_netlist

# TimeQuest roots establish the role, not physical equivalence. For every
# used candidate read both actual CMP FFs and all their immediate drivers.
proc atom_name {atom} {get_atom_node_info -node $atom -key NAME}
proc atom_pin {atom port dir key} {get_atom_port_info -node $atom -port_id $port -type $dir -key $key}
proc cmp_row {stream args} {
    foreach field $args {
        if {[regexp {[\t\n]} $field]} {error "invalid physical mixer field"}
    }
    puts $stream [join $args "\t"]
}
set f [open [file join $output mixer-cmp.tsv] w]
if {[dict size $required_copies]} {
    read_atom_netlist -type cmp
    set atom_by_name {}
    # CMP's wildcard matcher treats the brackets of a bus bit as character
    # classes. Enumerate the AICA scope once and use literal dictionary keys.
    foreach_in_collection atom [get_atom_nodes -matching "$ap*"] {
        set name [atom_name $atom]
        if {[dict exists $eligible_copies $name] ||
            [dict exists $required_copies $name]} {
            if {[dict exists $atom_by_name $name]} {error "ambiguous physical mixer register: $name"}
            dict set atom_by_name $name $atom
        }
    }
    foreach role [lsort [dict keys $required_copies]] {
        foreach name [list $role "$role~DUPLICATE"] {
            if {![dict exists $atom_by_name $name]} {error "missing physical mixer original or replica: $name"}
            set atom [dict get $atom_by_name $name]
            if {$layout in {city road opb disc combined} || $role in [list [format {%sdata[1]} $ap] [format {%sdata[4]} $ap] [format {%sdata[9]} $ap] [format {%slanes[0]} $ap]]} {
                foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
                    if {[get_atom_node_info -node $atom -key $key] ne "0"} {
                        error "physical mixer source is not an ordinary active FF: $name"
                    }
                }
            }
            cmp_row $f REG $role $name $atom [get_atom_node_info -node $atom -key TYPE] \
                [get_atom_node_info -node $atom -key LOCATION]
            foreach port [get_atom_iports -node $atom] {
                set pair [atom_pin $atom $port iport fanin]
                set driver {}; set driver_port {}; set driver_name {}; set signal {}
                if {[llength $pair] == 2} {
                    lassign $pair driver driver_port
                    set driver_name [atom_name $driver]
                    set signal [atom_pin $driver $driver_port oport name]
                } elseif {[llength $pair]} {error "malformed physical mixer register driver"}
                cmp_row $f IN $role $name $port [atom_pin $atom $port iport type] \
                    [atom_pin $atom $port iport literal_index] [atom_pin $atom $port iport is_logical_gnd] \
                    [atom_pin $atom $port iport is_logical_vcc] [atom_pin $atom $port iport is_inverted] \
                    $driver $driver_port $driver_name $signal
            }
        }
    }
    if {$layout in {city road opb disc combined}} {
        # Read the complete downstream bank. A bypass LUT and its active
        # routing FF must still implement the same enable as other lanes.
        set control [open [file join $output controls.tsv] {WRONLY CREAT EXCL}]
        foreach_in_collection n [get_atom_nodes -matching "${root}output_mix|controls*"] {
            if {[atom_name $n] eq "" || [get_atom_node_info -node $n -key TYPE] ne "FF"} continue
            set name [atom_name $n]
            cmp_row $control REG $name [get_atom_node_info -node $n -key LOCATION] \
                [get_atom_node_info -node $n -key ENUM_PHYS_MODE] [get_atom_node_info -node $n -key BOOL_FF_IS_BYPASSED]
            foreach key {BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
                if {[get_atom_node_info -node $n -key $key] ne "0"} {error "wrong mixer control mode $name"}
            }
            foreach i [get_atom_iports -node $n] {
                set pair [atom_pin $n $i iport fanin]
                if {[llength $pair] != 2} {error "missing mixer control input $name"}
                lassign $pair driver port
                cmp_row $control PIN $name [atom_pin $n $i iport type] [atom_name $driver] \
                    [atom_pin $driver $port oport name] [atom_pin $n $i iport is_inverted] \
                    [atom_pin $n $i iport is_logical_gnd] [atom_pin $n $i iport is_logical_vcc]
            }
            if {[get_atom_node_info -node $n -key BOOL_FF_IS_BYPASSED]} {
                foreach o [get_atom_oports -node $n] {
                    foreach load [atom_pin $n $o oport fanout] {
                        lassign $load peer pin
                        cmp_row $control SINK $name [atom_pin $n $o oport type] [atom_name $peer] [atom_pin $peer $pin iport type]
                    }
                }
            }
        }
        close $control
    }
    unload_atom_netlist
}
close $f
project_close
