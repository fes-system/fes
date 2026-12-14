# Only the caller-authenticated fitted copy is read. Each placement has a fixed inventory.
load_package atoms
# Road adds 47 routes, 23 bus pairs, four read pairs and five reply launches.
set road [expr {[llength $quartus(args)]==109 && [lindex $quartus(args) 2] eq "road"}]
set opb [expr {[llength $quartus(args)]==126 && [lindex $quartus(args) 2] eq "opb"}]
# The disc profile has 55 routes, 35 bus pairs, three read pairs and five launches.
set disc [expr {[llength $quartus(args)]==139 && [lindex $quartus(args) 2] eq "disc"}]
set combined [expr {[llength $quartus(args)]==125 && [lindex $quartus(args) 2] eq "combined"}]
set city [expr {$combined || $disc || $opb || $road || ([llength $quartus(args)]==63 && [lindex $quartus(args) 2] eq "city")}]
if {!$city && [llength $quartus(args)] != 2} {error "need project and new reports directory"}
lassign $quartus(args) project output
set output [file normalize $output]
if {[file exists $output]} {error "output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
read_atom_netlist -type cmp
set base {dreamcast_guest|console|machine|pvr_display|soft_reset[1]}
set prefix {dreamcast_guest|console|machine|pvr_display|soft_reset*}
set bypass "${base}~.comb"
set isp "${base}~BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y27_N0_I9_dff"
if {$disc} {set isp "${base}~BLOCK_INPUT_MUX_PASSTHROUGH_X60_Y26_N0_I67_dff"}
if {$road || $opb} {
    set bypass "${base}~DUPLICATE.comb"
    set isp $base
}
set groups [list {dreamcast_guest|console|machine|pvr_display|soft_reset[0]} $isp]
if {$combined} {
    set groups [list {dreamcast_guest|console|machine|pvr_display|soft_reset[0]} \
        "${base}~RTM_Duplicate_3" "${base}~RTM_Duplicate" "${base}~RTMDUPLICATE_Duplicate_5" $base]
}
if {$opb} {lappend groups "${base}~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y28_N0_I73_dff"}
set f [open [file join $output physical.tsv] {WRONLY CREAT EXCL}]
proc atom_info {atom key} {get_atom_node_info -node $atom -key $key}
proc pin {atom port dir key} {get_atom_port_info -node $atom -port_id $port -type $dir -key $key}
proc row {args} {
    global f
    puts $f [join $args \t]
}
foreach_in_collection atom [get_atom_nodes -matching $prefix] {
    set name [atom_info $atom NAME]
    if {$city} {
        if {![regexp {\|pvr_display\|soft_reset\[[012]\]} $name]} {error "unexpected City SOFTRESET atom $name"}
    } elseif {[string first $base $name] != 0} {continue}
    set type [atom_info $atom TYPE]
    row ATOM $atom $name $type [atom_info $atom LOCATION]
    if {$type eq "FF"} {
        foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
            row FFKEY $atom $key [atom_info $atom $key]
        }
    }
    foreach port [get_atom_iports -node $atom] {
        set pair [pin $atom $port iport fanin]
        set driver {}; set driver_port {}; set driver_name {}; set signal {}
        if {[llength $pair]==2} {
            lassign $pair driver driver_port
            set driver_name [atom_info $driver NAME]
            set signal [pin $driver $driver_port oport name]
        } elseif {[llength $pair]} {error "malformed physical source driver"}
        row INPUT $atom $port [pin $atom $port iport type] [pin $atom $port iport literal_index] \
            [pin $atom $port iport is_logical_gnd] [pin $atom $port iport is_logical_vcc] \
            [pin $atom $port iport is_inverted] $driver $driver_port $driver_name $signal
    }
    foreach port [get_atom_oports -node $atom] {
        set loads [pin $atom $port oport fanout]
        row OUTPUT $atom $port [pin $atom $port oport type] [pin $atom $port oport name] [llength $loads]
        foreach pair $loads {
            if {[llength $pair]!=2} {error "malformed physical source load"}
            lassign $pair that ip
            row SINK $atom $port $that $ip [atom_info $that NAME] [atom_info $that TYPE] [pin $that $ip iport type]
        }
    }
}
close $f
unload_atom_netlist
project_close
project_open golden_top -revision golden_top
set data {dreamcast_guest|console|machine|pvr_display|write_data[1]}
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}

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
set stream [open [file join $output proof.tsv] {WRONLY CREAT EXCL}]
set seen {}
if {$city} {
    foreach_in_collection r [get_registers -nowarn $prefix] {
        if {[regexp {\|pvr_display\|soft_reset\[[012]\]} [node $r]]} {lappend seen [node $r]}
    }
    foreach_in_collection x [get_registers -nowarn {dreamcast_guest|console|machine|renderer.frame|aborting*}] {
        if {[regexp {\|renderer\.frame\|aborting~.*_dff$} [node $x]]} {lappend seen [node $x]}
    }
    set regs_seen [lsort $seen]
    if {[llength $regs_seen]!=($combined ? 13 : ($disc ? 28 : ($opb ? 16 : ($road ? 21 : 25)))) || [llength [lsort -unique $regs_seen]] != [llength $regs_seen]} {error "missing or repeated City SOFTRESET register"}
} else {
    foreach_in_collection r [get_registers -nowarn "${base}*"] {lappend seen [node $r]}
    set regs_seen [lsort $seen]
    set suffixes {.comb _BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I0_dff
        _BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I12_dff _BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I21_dff
        _BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y29_N0_I29_dff _BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y32_N0_I38_dff
        _BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I10_dff _BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y31_N0_I24_dff
        _BLOCK_INPUT_MUX_PASSTHROUGH_X66_Y35_N0_I72_dff _C4_X63_Y25_N0_I11_dff _C4_X63_Y27_N0_I11_dff _C4_X65_Y31_N0_I31_dff}
    set expected [list $base]
    foreach suffix $suffixes {lappend expected "${base}~DUPLICATE$suffix"}
    if {$regs_seen ne [lsort $expected]} {error "unexpected exact folded SOFTRESET register set: $seen"}
}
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
    set cell [get_node_info -cell $r]
    if {$city} {
        set pins {}
        foreach_in_collection dp [get_cell_info -in_pins $cell] {
            if {[node $dp] eq "$name|d"} {lappend pins $dp}
        }
        if {[llength $pins]!=1} {error "missing/ambiguous physical D pin $name: $pins"}
        set d_pins($name) [lindex $pins 0]
        emit $stream capture $name [node $d_pins($name)]
    } else {
        set d_pin [get_pins -compatibility_mode -nocase -nowarn "$name|d"]
        set pins {}
        foreach_in_collection dp $d_pin {lappend pins [node $dp]}
        if {$pins ne [list "$name|d"]} {error "missing/ambiguous physical D pin $name: $pins"}
        set d_pins($name) $d_pin
    }
    emit $stream cell $name [get_cell_info -wysiwyg_type $cell]
    set clocks {}
    foreach_in_collection c [get_clocks -nowarn -of_objects $r] {lappend clocks [get_clock_info -name $c]}
    if {$city} {emit $stream clocks $name {*}$clocks}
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
    if {$::city && $role eq "from" && ($name eq $::bypass ||
        ($::disc && $name eq {dreamcast_guest|console|machine|renderer.texture_write_word[17]~.comb}))} {
        if {[get_collection_size $paths]!=0} {error "bypassed carrier became a launch"}
        emit $stream no_path $corner $role $name $kind
        return
    }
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
if {!$city} {set src [exact_reg $data]}
set models {}
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach name $regs_seen {
        if {$city} {
            if {[string first "|renderer.frame|aborting~" $name]>=0} {set bit 1} elseif {![regexp {soft_reset\[([012])\]} $name -> bit]} {error "ambiguous data source $name"}
            set data_node [format {dreamcast_guest|console|machine|g2|write_data[%d]} $bit]
            if {$combined && $bit==0} {append data_node ~DUPLICATE}
            set src [exact_reg $data_node]
            set r $regs($name)
            if {[llength $models]==1 && $name in $groups} {
                set ps [get_timing_paths -setup -from $r -npaths 24000 -nworst 1]
                if {[get_collection_size $ps]>=24000} {error "truncated reset endpoint census"}
                foreach_in_collection p $ps {
                    emit $stream endpoint $name [node [get_path_info -to $p]] [get_path_info -slack $p]
                }
            }
        } else {
            if {$name eq "${base}~DUPLICATE.comb"} {continue}
            set r $regs($name)
        }
        foreach kind {setup hold} {
            if {$combined && $name in [list "${base}~RTM.comb" "${base}~RTMDUPLICATE.comb"]} {
                foreach dir {from to} {
                    if {[get_collection_size [get_timing_paths -$kind -$dir $r -npaths 1]]!=0} {error "bypass became a timing boundary $name"}
                    emit $stream no_path $model $dir $name $kind
                }
                set group [string range $name 0 end-5]
                set tails [expr {$group eq "${base}~RTM" ? [list "" _1 _2 _3] : [list "" _4 _5 _6]}]
                foreach tail $tails {
                    set dst "${group}_Duplicate$tail"
                    timing $stream $model through $dst $kind -from $src -through $d_pins($name) -to $d_pins($dst)
                }
            } else {
                timing $stream $model from $name $kind -from $r
                timing $stream $model to $name $kind -to $r
                timing $stream $model data $name $kind -from $src -to $d_pins($name)
            }
        }
    }
    flush $stream
}
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected fitted corner inventory"
}
close $stream

# Reuse this timing netlist for the two City host paths and the physical
# endpoints of the four Holly bus pairs in the common sidecar.
proc city_emit_paths {n model role kind paths} {
    foreach_in_collection path $paths {
        set points {}
        foreach_in_collection point [get_path_info -arrival_points $path] {
            set ref [get_point_info -node $point]
            if {$ref ne ""} {lappend points [node $ref]}
        }
        emit $n path $model $role $kind [node [get_path_info -from $path]] [node [get_path_info -to $path]] \
            [get_clock_info -name [get_path_info -from_clock $path]] [get_clock_info -name [get_path_info -to_clock $path]] \
            [get_path_info -slack $path] [join $points ";"]
    }
}
proc city_receivers {dir gates} {
    set n [open [file join $dir links.tsv] {WRONLY CREAT EXCL}]
    set owner {dreamcast_guest|console|vram|vram_owner}
    set rel {dreamcast_guest|fabric_reset|sync_regs[1]}
    set cmd {soc_inst|subsys_periph|fes_gdrom_port|fes_gdrom_port|host_read~0_BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I24_dff}
    set gd {dreamcast_guest|console|gdrom|}
    set sample "${gd}aica_trace|live_sample\[107\]"
    set readmux "${gd}i14327~43_BLOCK_INPUT_MUX_PASSTHROUGH_X89_Y34_N0_I38_dff"
    set machine {dreamcast_guest|console|machine|}
    set bank "${machine}i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y24_N0_I26_dff"
    set snoop "${machine}i2072~0_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y24_N0_I54_dff"
    set chan "${machine}system_cpu|dmac|channel\[1\]"
    set arm "${machine}renderer.snoop_armed"
    set ready {dreamcast_guest|controller_sync[1]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X64_Y27_N0_I6_dff}
    set send "${machine}system_cpu|cpu|bus_state.BUS_SEND~RTM_2"
    set cpu {dreamcast_guest|fabric_pll|machine_pll_outclk0}
    set clock [get_clocks $cpu]
    if {[get_collection_size $clock]!=1 || [get_clock_info -name $clock] ne $cpu ||
        abs([get_clock_info -period $clock]-5.0)>0.002} {error "wrong SH-4 issue clock"}
    set roles [list send $send cmd $cmd sample $sample readmux $readmux bank $bank snoop $snoop arm $arm owner $owner]
    foreach {role name} $roles {
        set r [exact_reg $name]
        set cell [get_node_info -cell $r]
        set clocks {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $r] {lappend clocks [get_clock_info -name $c]}
        emit $n clock $role $name [get_cell_info -wysiwyg_type $cell] {*}$clocks
        foreach_in_collection pin [get_cell_info -in_pins $cell] {
            foreach_in_collection driver [get_fanins $pin] {
                emit $n root $role [get_pin_info -suffix $pin] [node $driver]
            }
        }
        foreach_in_collection peer [get_fanouts $r] {emit $n out $role [node $peer]}
        set async [get_fanouts -through $gates $r]
        emit $n async $role [get_collection_size $gates] [get_collection_size $async]
    }
    set links [list release $rel $cmd live $sample $readmux bank $chan $bank snoop $chan $snoop arm $snoop $arm owner $ready $owner]
    foreach {role dst} {idle c2dma|state.IDLE transfer c2dma|state.TRANSFER channel channel0_owner.PVR_DEVICE dma pvr_dma|state.TRANSFER} {
        lappend links $role $send "$machine$dst"
    }
    foreach_in_collection corner [get_available_operating_conditions] {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach {role src dst} $links {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from [exact_reg $src] -to [exact_reg $dst] -npaths 1]
                if {[get_collection_size $paths]!=1} {error "missing City connection $role"}
                city_emit_paths $n $model $role $kind $paths
            }
        }
        foreach {role name} [list read $cmd response $readmux] {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from [exact_reg $name] -nworst 1 -npaths 64]
                city_emit_paths $n $model $role $kind $paths
            }
        }
        flush $n
    }
    close $n
}
proc city_cones {stream selected aps} {
    upvar 1 regs regs
    foreach name $selected {
        set r [exact_reg $name]
        set regs($name) $r
        set cell [get_node_info -cell $r]
        emit $stream cell $name [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
        set cc {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $r] {lappend cc [get_clock_info -name $c]}
        emit $stream clocks $name {*}$cc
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
}
proc city_routes {directory selected aps} {
    if {[llength [lsort -unique $selected]]!=($::combined ? 72 : ($::disc ? 55 : ($::opb ? 48 : ($::road ? 47 : 60))))} {error "missing or duplicate City route group"}
    set stream [open [file join $directory routes.tsv] {WRONLY CREAT EXCL}]
    city_cones $stream $selected $aps
    foreach_in_collection corner [get_available_operating_conditions] {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach name $selected {
            foreach kind {setup hold} {
                timing $stream $model from $name $kind -from $regs($name)
                timing $stream $model to $name $kind -to $regs($name)
            }
        }
        flush $stream
    }
    close $stream
}
proc road_pairs {directory report flat launches aps} {
    set stream [open [file join $directory $report] {WRONLY CREAT EXCL}]
    if {[llength $launches]} {
        set reply [open [file join $directory reply.tsv] {WRONLY CREAT EXCL}]
    }
    foreach name {dreamcast_guest|fabric_pll|machine_pll_outclk0 dreamcast_guest|fabric_pll|machine_pll_outclk1} {
        set clk [get_clocks $name]
        if {[get_collection_size $clk]!=1 || [get_clock_info -name $clk] ne $name} {error "wrong clock"}
        emit $stream clock $name [get_clock_info -period $clk] [string trim [get_clock_info -waveform $clk]]
    }
    set selected [lsort -unique [concat $flat $launches]]
    city_cones $stream $selected $aps
    foreach_in_collection corner [get_available_operating_conditions] {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach name $selected {
            foreach kind {setup hold} {
                timing $stream $model from $name $kind -from $regs($name)
                timing $stream $model to $name $kind -to $regs($name)
            }
        }
        set index 0
        foreach name $launches {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from $regs($name) -nworst 1 -npaths 128]
                city_emit_paths $reply $model $index $kind $paths
            }
            incr index
        }
        set index 0
        foreach {a z} $flat {
            foreach kind {setup hold} {
                timing $stream $model paired $index $kind -from $regs($a) -to $regs($z)
            }
            incr index
        }
        flush $stream
    }
    if {[llength $launches]} {close $reply}
    close $stream
}

proc road_pins {output} {
    set prefix {soc_inst|subsys_periph|fes_gdrom_cdc|fes_gdrom_cdc|rsp_fifo|my_altera_avalon_dc_fifo_rsp_fifo|altera_syncram_component|auto_generated|altera_syncram_impl1|ram_block2a}
    set source [exact_reg {dreamcast_guest|console|hps_boot|rvalid}]

    set stream [open [file join $output pins.tsv] {WRONLY CREAT EXCL}]
    set filter [format {%s*|porta*} $prefix]
    foreach_in_collection p [get_pins -compatibility_mode -nocase -nowarn $filter] {
        set name [node $p]
        for {set i 0} {$i<32} {incr i} {
            foreach tag {portadatain[0] portawe} {
                if {$name eq "$prefix$i|$tag"} {
                    if {[info exists pin($i,$tag)]} {error "duplicate pin $name"}
                    set pin($i,$tag) $p
                    emit $stream pin $i $tag $name
                }
            }
        }
    }
    flush $stream
    if {[array size pin]!=64} {error "unexpected reply pin count [array size pin]"}
    foreach_in_collection corner [get_available_operating_conditions] {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach tag {portadatain[0] portawe} {
            for {set i 0} {$i<32} {incr i} {
                foreach kind {setup hold} {
                    timing $stream $model $tag $i $kind -from $source -to $pin($i,$tag)
                }
            }
        }
        flush $stream
    }
    close $stream
}
if {$combined} {
    city_routes $output [lrange $quartus(args) 3 74] $aps
    road_pairs $output pairs.tsv [lrange $quartus(args) 75 end] {} $aps
} elseif {$disc} {
    city_routes $output [lrange $quartus(args) 3 57] $aps
    road_pairs $output pairs.tsv [lrange $quartus(args) 58 127] {} $aps
    road_pairs $output readback.tsv [lrange $quartus(args) 128 133] [lrange $quartus(args) 134 end] $aps
    road_pins $output
} elseif {$opb} {
    city_routes $output [lrange $quartus(args) 3 50] $aps
    road_pairs $output pairs.tsv [lrange $quartus(args) 51 112] {} $aps
    road_pairs $output readback.tsv [lrange $quartus(args) 113 120] [lrange $quartus(args) 121 end] $aps
    road_pins $output
} elseif {$road} {
    city_routes $output [lrange $quartus(args) 3 49] $aps
    road_pairs $output pairs.tsv [lrange $quartus(args) 50 95] {} $aps
    road_pairs $output readback.tsv [lrange $quartus(args) 96 103] [lrange $quartus(args) 104 end] $aps
    road_pins $output
} elseif {$city} {
    city_receivers $output $aps
    city_routes $output [lrange $quartus(args) 3 end] $aps
}
delete_timing_netlist
project_close
