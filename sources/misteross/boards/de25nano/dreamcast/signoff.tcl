# Query the fitted reset releases and the one Bank B hard-IP timing exception.
load_package sta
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
# Collect evidence only for nominated directed pairs observed in the bus reports.
if {![string is integer -strict $connection_count] || $connection_count < 0 || $connection_count > 48} {
    error "invalid exact PVR connection count"
}
set trace_start [expr {5 + 4 * $connection_count}]
set requested_connections [dict create]
set requested_captures [dict create]
foreach {target source sink stages} [lrange $quartus(args) 5 [expr {$trace_start - 1}]] {
    if {$stages eq "capture"} {
        dict set requested_captures [list $source $sink] 1
        set stages {}
    }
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

set timing [open [file join $output paths.tsv] w]
set c2_paths [dict create]
set mode_prefix [format {%sc2dma|lmmode[} $pvr_machine]
set mirror_prefix [format {%sc2dma|destination[23]} $pvr_machine]
set boot_running "$guest|console|boot_loader|running"
set vram_scope "$guest|console|vram|"
set wave_enabled [file exists dreamcast/aica-sdram.sdc]
if {$wave_enabled} {
    set wave_timing [open [file join $output sdram-paths.tsv] w]
    set wave_dq [get_ports {DRAM_DQ[*]}]
    set wave_ports [get_ports {DRAM_DQ[*] DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n
        DRAM_WE_n DRAM_LDQM DRAM_UDQM}]
    set wave_scope {dreamcast_guest|console|wave_memory|}
    set wave_request_src [get_registers "${wave_scope}saved_* ${wave_scope}request_level"]
    set wave_request_dst [get_registers "${wave_scope}active_* ${wave_scope}request_sync* ${wave_scope}second_half"]
    set wave_reply_src [get_registers "${wave_scope}reply_packet* ${wave_scope}reply_level"]
    # Some tools preserve the line RAM's hierarchical name and some keep
    # only the registered read output. The guest rdata and handshake remain.
    set wave_reply_dst [get_registers "${wave_scope}rdata* ${wave_scope}reply_sync*"]
}
# Only a partial started advisory requests the additional bit evidence.
# The usual bus collection above still requires all 32 fitted registers.
proc timestamp_arrival_pin {path sink} {
    set pins {}
    foreach_in_collection point [get_path_info -arrival_points $path] {
        set node [get_point_info -node $point]
        if {$node eq ""} {continue}
        set name [get_node_info -name $node]
        if {[string first "$sink|" $name] == 0} {lappend pins [lindex [split $name |] end]}
    }
    if {[llength $pins] != 1} {error "ambiguous timestamp arrival pin for $sink"}
    return [lindex $pins 0]
}
proc pvr_capture_arrival_pin {path sink} {
    set trace {dreamcast_guest|console|gdrom|aica_trace|}
    set ram "${trace}samples_rtl_0|auto_generated|altera_syncram_impl1|ram_block2a0"
    if {$sink ne "${ram}~reg0"} {return [timestamp_arrival_pin $path $sink]}
    set event 0
    set enable 0
    foreach_in_collection point [get_path_info -arrival_points $path] {
        set node [get_point_info -node $point]
        if {$node eq ""} {continue}
        set name [get_node_info -name $node]
        if {$name eq "${trace}capture_event~0xsyn|combout"} {set event 1}
        if {$name eq "${ram}|portawe"} {set enable 1}
    }
    if {!$event || !$enable} {error "AICA sample write path lacks the fitted event and write-enable pins"}
    return portawe
}
set started_chains [dict create]
set started_file [file join $output started-bits.tsv]
if {[file exists $started_file]} {
    set started_timing [open $started_file w]
    set started_peers [open [file join $output started-peers.tsv] w]
    set timestamp_scope {dreamcast_guest|console|gdrom|}
    set timestamp_decoder {dreamcast_guest|console|machine|renderer.frame|decoder|state[3]}
    for {set bit 0} {$bit < 32} {incr bit} {
        set counter [format {%sticks[%d]} $timestamp_scope $bit]
        set stage [exact_register [format {%sstarted[%d]} $timestamp_scope $bit]]
        set retired [exact_register [format {%sretired_raster[1][%d]} $timestamp_scope $bit]]
        set tick_inputs {}
        foreach_in_collection peer [get_fanins $stage] {
            set name [get_node_info -name $peer]
            if {[string first "${timestamp_scope}ticks" $name] == 0} {lappend tick_inputs $name}
            if {$name eq $timestamp_decoder} {
                puts $started_peers [join [list decoder [get_node_info -name $stage] $name] "\t"]
            }
        }
        if {[llength $tick_inputs] != 1} {error "ambiguous fitted timestamp data for bit $bit"}
        set fitted [lindex $tick_inputs 0]
        puts $started_peers [join [list data $counter $fitted] "\t"]
        foreach {role options} {original {-no_duplicates} family {}} {
            foreach_in_collection reg [get_registers -nowarn {*}$options $counter] {
                puts $started_peers [join [list $role $counter [get_node_info -name $reg]] "\t"]
            }
        }
        dict set started_chains $bit [list [exact_register $fitted] $stage $retired]
    }
    close $started_peers
}
set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "unexpected timing corners"}
set selector {dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    dict for {bit nodes} $started_chains {
        lassign $nodes counter stage retired
        foreach {role bit_selector} [list data-in [list -from $counter -to $stage] \
                data-out [list -from $stage -to $retired] worst-in [list -to $stage] worst-out [list -from $stage]] {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind {*}$bit_selector -npaths 1]
                if {[get_collection_size $paths] != 1} {error "missing $kind $role timestamp bit $bit at $model"}
                foreach_in_collection path $paths {
                    set source [get_node_info -name [get_path_info -from $path]]
                    set sink [get_node_info -name [get_path_info -to $path]]
                    set bit_pin -
                    if {$role in {data-in worst-in}} {set bit_pin [timestamp_arrival_pin $path $sink]}
                    puts $started_timing [join [list $model $bit $role $kind $source $sink $bit_pin \
                        [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] \
                        [get_clock_info -name [get_path_info -to_clock $path]]] "\t"]
                }
            }
        }
    }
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
            paths_to_tsv $timing $model $name $kind [get_timing_paths -$kind -from $reg -npaths 4096 -nworst 1] 4096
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
if {[info exists started_timing]} {close $started_timing}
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
set capture_pins [open [file join $output pvr-capture-pins.tsv] w]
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
                    if {[dict exists $requested_captures $pair]} {
                        puts $capture_pins [join [list $model $kind $source $sink \
                            [pvr_capture_arrival_pin $path $sink]] "\t"]
                    }
                }
            }
        }
    }
}
close $connection_timing
close $capture_pins
proc trace_witness_report {file kind args} {
    puts $file [join [list $kind {*}$args] "\t"]
}

proc trace_witness_roots {file node check_loads} {
    set reg [exact_register $node]
    set cell [get_node_info -cell $reg]
    trace_witness_report $file cell $node [get_cell_info -wysiwyg_type $cell]
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        set role [get_pin_info -suffix $pin]
        foreach_in_collection driver [get_fanins $pin] {
            set peer [get_node_info -name $driver]
            trace_witness_report $file root $node $role $peer
        }
    }
    if {$check_loads} {
        foreach_in_collection load [get_fanouts $reg] {
            trace_witness_report $file load $node [get_node_info -name $load]
        }
    }
}

proc trace_witness_timing {file corner kind requested_source requested_sink} {
    set source [exact_register $requested_source]
    set sink [exact_register $requested_sink]
    set paths [get_timing_paths -$kind -from $source -to $sink -npaths 1]
    if {[get_collection_size $paths] != 1} {
        error "missing $kind trace witness from $requested_source to $requested_sink at $corner"
    }
    foreach_in_collection path $paths {
        set launch [get_node_info -name [get_path_info -from $path]]
        set capture [get_node_info -name [get_path_info -to $path]]
        set pins {}
        set arrival {}
        foreach_in_collection point [get_path_info -arrival_points $path] {
            set ref [get_point_info -node $point]
            if {$ref eq ""} {continue}
            set name [get_node_info -name $ref]
            lappend arrival $name
            if {[string first "$capture|" $name] == 0} {
                lappend pins [lindex [split $name |] end]
            }
        }
        trace_witness_report $file path $corner $kind $launch $capture [join $pins ,] \
            [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] [join $arrival ";"]
    }
}

# Nominate only paths already reported as an exact aggregate worst
# endpoint. The original bus report, including every other path, is retained.
set capture_scope {dreamcast_guest|console|gdrom|}
set machine_scope {dreamcast_guest|console|machine|}
set witness_idle "${machine_scope}renderer.frame|decoder|state\[2\]~DUPLICATE"
set witness_pending "${machine_scope}renderer.frame|start_pending~DUPLICATE"
set witness_slot5 "${machine_scope}pvr_config|write_slot\[5\]~C4_X76_Y21_N0_I28_dff"
set witness_slot0 "${machine_scope}pvr_config|write_slot\[0\]~C4_X77_Y22_N0_I26_dff"
set trace_witness_table [dict create \
    [list $witness_idle "${capture_scope}started\[4\]"] 1 \
    [list $witness_idle "${capture_scope}started\[14\]"] 1 \
    [list $witness_pending "${capture_scope}started\[4\]"] 1 \
    [list $witness_slot5 "${capture_scope}fb_sof1\[24\]"] 1 \
    [list $witness_slot0 "${capture_scope}ta_region\[0\]"] 1 \
    [list $witness_slot0 "${capture_scope}ta_region\[20\]"] 1]
set witness_bus_report [open [file join $output trace-snapshot-timing.tsv] r]
set witness_pairs [dict create]
set witness_sources [dict create]
set witness_sinks [dict create]
while {[gets $witness_bus_report row] >= 0} {
    lassign [split $row "\t"] _ _ direction _ source sink
    set pair [list $source $sink]
    if {$direction eq "-to" && [dict exists $trace_witness_table $pair]} {
        dict set witness_pairs $pair 1
        dict set witness_sources $source 1
        dict set witness_sinks $sink 1
    }
}
close $witness_bus_report
set alias_file [open [file join $output trace-alias-witness.tsv] w]
proc witness_lineage {file original} {
    foreach {kind options} {original {-no_duplicates} family {}} {
        foreach_in_collection id [get_registers -nowarn {*}$options $original] {
            trace_witness_report $file lineage $kind $original [get_node_info -name $id]
        }
    }
}
dict for {node _} $witness_sources {
    trace_witness_roots $alias_file $node 0
    if {$node in [list $witness_idle $witness_pending]} {
        set original [lindex [split $node ~] 0]
        witness_lineage $alias_file $original
        trace_witness_roots $alias_file $original 0
    } else {
        set address_bit [expr {$node eq $witness_slot5 ? 7 : 2}]
        dict set witness_pairs [list "${machine_scope}addr\[$address_bit\]~DUPLICATE" $node] 1
    }
}
dict for {node _} $witness_sinks {
    trace_witness_roots $alias_file $node 1
    set bit [lindex [split $node "\[\]"] end-1]
    if {[string first "${capture_scope}started" $node] == 0} {
        set logical_data "${capture_scope}ticks\[$bit\]"
        set physical_data "$logical_data~DUPLICATE"
        set pending "${capture_scope}retired_raster\[1\]\[$bit\]"
    } else {
        set logical_data "${machine_scope}pvr_config|write_data\[$bit\]"
        set physical_data $logical_data
        set pending_field [expr {[string first "${capture_scope}fb_sof1" $node] == 0 ?
                                    "fb_pending_sof" : "ta_pending_region"}]
        set pending "${capture_scope}${pending_field}\[$bit\]"
    }
    witness_lineage $alias_file $logical_data
    dict set witness_pairs [list $physical_data $node] 1
    dict set witness_pairs [list $node $pending] 1
}
if {[dict size $witness_pairs]} {
    foreach_in_collection corner $corners {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach pair [dict keys $witness_pairs] {
            foreach kind {setup hold} {
                trace_witness_timing $alias_file $model $kind {*}$pair
            }
        }
    }
}
close $alias_file
proc isp_reset_row {out role args} {
    puts $out [join [list $role {*}$args] "\t"]
}
proc isp_reset_timing {out model purpose kind selector} {
    set paths [get_timing_paths -$kind {*}$selector -npaths 1]
    if {[get_collection_size $paths] != 1} {error "missing $purpose $kind ISP-reset path at $model"}
    foreach_in_collection path $paths {
        set source [get_node_info -name [get_path_info -from $path]]
        set sink [get_node_info -name [get_path_info -to $path]]
        set arrival_pins {}
        set arrival {}
        foreach_in_collection point [get_path_info -arrival_points $path] {
            set ref [get_point_info -node $point]
            if {$ref eq ""} {continue}
            set name [get_node_info -name $ref]
            lappend arrival $name
            if {[string first "$sink|" $name] == 0} {
                lappend arrival_pins [lindex [split $name |] end]
            }
        }
        isp_reset_row $out path $model $purpose $kind $source $sink [join $arrival_pins ,] \
            [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] [join $arrival ";"]
    }
}
# The soft-reset pin census is separate from the timing races. A launch
# reaches many control registers, but none may be on an asynchronous pin.
set isp_witness_alias {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~C4_X99_Y22_N0_I0_dff}
set isp_witness_out [open [file join $output pvr-soft-reset-witness.tsv] w]
if {[dict exists $pvr_tension $isp_witness_alias]} {
    set isp_witness_reg [exact_register $isp_witness_alias]
    set isp_witness_cell [get_node_info -cell $isp_witness_reg]
    isp_reset_row $isp_witness_out cell $isp_witness_alias [get_cell_info -wysiwyg_type $isp_witness_cell]
    foreach_in_collection pin [get_cell_info -in_pins $isp_witness_cell] {
        foreach_in_collection driver [get_fanins $pin] {
            isp_reset_row $isp_witness_out root $isp_witness_alias [get_pin_info -suffix $pin] [get_node_info -name $driver]
        }
    }
    foreach_in_collection peer [get_fanouts $isp_witness_reg] {
        isp_reset_row $isp_witness_out load $isp_witness_alias [get_node_info -name $peer]
    }
    set isp_witness_async_pins [get_pins -compatibility_mode -nocase {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
    set isp_witness_async_loads [get_fanouts -through $isp_witness_async_pins $isp_witness_reg]
    isp_reset_row $isp_witness_out async $isp_witness_alias [get_collection_size $isp_witness_async_pins] [get_collection_size $isp_witness_async_loads]
    foreach_in_collection peer $isp_witness_async_loads {
        isp_reset_row $isp_witness_out async-load $isp_witness_alias [get_node_info -name $peer]
    }
    set isp_witness_data [exact_register {dreamcast_guest|console|machine|pvr_display|write_data[1]}]
    foreach_in_collection corner $corners {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach kind {setup hold} {
            foreach direction {-from -to} {
                isp_reset_timing $isp_witness_out $model $direction $kind [list $direction $isp_witness_reg]
            }
            isp_reset_timing $isp_witness_out $model data-in $kind [list -from $isp_witness_data -to $isp_witness_reg]
        }
    }
}
close $isp_witness_out
delete_timing_netlist
project_close
