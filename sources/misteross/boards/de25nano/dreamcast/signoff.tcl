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
# Twelve PVR and nine trace links.
if {![string is integer -strict $connection_count] || $connection_count < 0 || $connection_count > 21} {
    error "invalid exact PVR connection count"
}
set trace_start [expr {5 + 4 * $connection_count}]
set requested_connections [dict create]
foreach {target source sink stages} [lrange $quartus(args) 5 [expr {$trace_start - 1}]] {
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
# The Python collector provisions this extra report only for a 31-wide
# advisory on the 32-bit timestamp. The signed receipt requires its contents.
set bit_file [file join $output started-bits.tsv]
# With an exact filter, the default query includes registers that Quartus
# duplicated from that original. -no_duplicates gives just the original.
proc timestamp_register_family {output original} {
    foreach {kind options} {original {-no_duplicates} family {}} {
        foreach_in_collection reg [get_registers -nowarn {*}$options $original] {
            puts $output [join [list $kind $original [get_node_info -name $reg]] "\t"]
        }
    }
}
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
set bit_chains [dict create]
if {[file exists $bit_file]} {
    set bit_timing [open $bit_file w]
    set bit_peers [open [file join $output started-peers.tsv] w]
    set scope {dreamcast_guest|console|gdrom|}
    set frame_scope {dreamcast_guest|console|machine|renderer.frame|}
    set context_guards {}
    foreach guard {init_pending {active_context[0]} {submit_context[0]} {pending.isp_base[20]}} {
        lappend context_guards "$frame_scope$guard"
    }
    set context_source [format {%spending.isp_base[20]} $frame_scope]
    set context_register [exact_register $context_source]
    for {set bit 0} {$bit < 32} {incr bit} {
        set counter [format {%sticks[%d]} $scope $bit]
        set stage [exact_register [format {%sstarted[%d]} $scope $bit]]
        set retired [exact_register [format {%sretired_raster[1][%d]} $scope $bit]]
        set tick_inputs {}
        foreach_in_collection peer [get_fanins $stage] {
            set name [get_node_info -name $peer]
            if {[string first "${scope}ticks" $name] == 0} {lappend tick_inputs $name}
            if {$name in $context_guards} {
                puts $bit_peers [join [list guard [get_node_info -name $stage] $name] "\t"]
            }
        }
        if {[llength $tick_inputs] != 1} {error "ambiguous fitted timestamp data for bit $bit"}
        set fitted [lindex $tick_inputs 0]
        puts $bit_peers [join [list data $counter $fitted] "\t"]
        timestamp_register_family $bit_peers $counter
        dict set bit_chains $bit [list [exact_register $fitted] $stage $retired]
    }
    close $bit_peers
}
set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "unexpected timing corners"}
set selector {dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    dict for {bit nodes} $bit_chains {
        lassign $nodes counter stage retired
        foreach {role bit_selector} [list data-in [list -from $counter -to $stage] \
                data-out [list -from $stage -to $retired] context-in [list -from $context_register -to $stage] \
                worst-in [list -to $stage] worst-out [list -from $stage]] {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind {*}$bit_selector -npaths 1]
                if {[get_collection_size $paths] != 1} {error "missing $kind $role timestamp bit $bit at $model"}
                foreach_in_collection path $paths {
                    set source [get_node_info -name [get_path_info -from $path]]
                    set sink [get_node_info -name [get_path_info -to $path]]
                    set bit_pin -
                    if {$role in {data-in context-in worst-in}} {set bit_pin [timestamp_arrival_pin $path $sink]}
                    puts $bit_timing [join [list $model $bit $role $kind $source $sink $bit_pin \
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
if {[info exists bit_timing]} {close $bit_timing}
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
set connection_cones [open [file join $output pvr-connection-cones.tsv] w]
set connection_timing [open [file join $output pvr-connection-timing.tsv] w]
set connection_regs [dict create]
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
# Collect the guard/data pin roles only for the two physical shadow bits seen
# in the worst paths. The Python verifier checks the complete directed matrix.
set shadow_file [open [file join $output trace-address.tsv] w]
set shadow_cfg "${pvr_machine}pvr_config|"
set slot6 [format {%swrite_slot[6]} $shadow_cfg]
set upstream [format {%saddr[8]~DUPLICATE} $pvr_machine]
set cal {dreamcast_guest|calibration_sync[1]}
set controller {dreamcast_guest|controller_sync[1]~DUPLICATE}
set shadow_pairs [dict create]
set pin_cells [dict create]
foreach {field bit pending} {fb_sof1 11 fb_pending_sof ta_region 13 ta_pending_region} {
    set node [format {%s|console|gdrom|%s[%d]} $guest $field $bit]
    set enabled 0
    foreach guard [list $cal $controller] {
        if {[dict exists $observed_connections [list $guard $node]]} {
            dict set shadow_pairs [list $guard $node] 1
            set enabled 1
        }
    }
    if {!$enabled} {continue}
    set id [exact_register $node]
    dict set pin_cells $node $id
    foreach_in_collection peer [get_fanins $id] {
        set name [get_node_info -name $peer]
        if {[string first $slot6 $name] == 0} {
            dict set pin_cells $name $peer
            dict set shadow_pairs [list $upstream $name] 1
            dict set shadow_pairs [list $name $node] 1
        }
    }
    dict set shadow_pairs [list [format {%swrite_data[%d]} $shadow_cfg $bit] $node] 1
    dict set shadow_pairs [list $node [format {%s|console|gdrom|%s[%d]} $guest $pending $bit]] 1
}
dict for {name id} $pin_cells {
    set cell [get_node_info -cell $id]
    puts $shadow_file [join [list cell $name [get_cell_info -wysiwyg_type $cell]] "\t"]
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        foreach_in_collection driver [get_fanins $pin] {
            puts $shadow_file [join [list root $name [get_pin_info -suffix $pin] [get_node_info -name $driver]] "\t"]
        }
    }
}
set shadow_regs [dict create]
foreach name [lsort -unique [concat {*}[dict keys $shadow_pairs]]] {
    dict set shadow_regs $name [exact_register $name]
}
if {[dict size $shadow_pairs]} {
    foreach_in_collection cond $corners {
        set_operating_conditions $cond
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $cond]
        foreach pair [dict keys $shadow_pairs] {
            lassign $pair source sink
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from [dict get $shadow_regs $source] -to [dict get $shadow_regs $sink] -npaths 1]
                if {[get_collection_size $paths] != 1} {error "missing directed trace address path"}
                foreach_in_collection path $paths {
                    set points {}
                    foreach_in_collection point [get_path_info -arrival_points $path] {
                        set ref [get_point_info -node $point]
                        if {$ref ne ""} {lappend points [get_node_info -name $ref]}
                    }
                    puts $shadow_file [join [list path $model $kind [get_node_info -name [get_path_info -from $path]] \
                        [get_node_info -name [get_path_info -to $path]] [get_path_info -slack $path] \
                        [get_clock_info -name [get_path_info -from_clock $path]] \
                        [get_clock_info -name [get_path_info -to_clock $path]] [join $points ";"]] "\t"]
                }
            }
        }
    }
}
close $shadow_file
delete_timing_netlist
project_close
