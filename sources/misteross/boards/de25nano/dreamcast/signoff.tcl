# Supplemental audits only for the immutable retained 31bba footprint.
if {[lindex $quartus(args) 2] eq "retained-pairs"} {
load_package sta
cd [lindex $quartus(args) 0]
set out [lindex $quartus(args) 1]
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set wanted {
{dreamcast_guest|calibration_sync[0]}
{dreamcast_guest|calibration_sync[1]}
{dreamcast_guest|console|boot_loader|running}
{dreamcast_guest|console|gdrom|aica_trace|event_count[3]}
{dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}
{dreamcast_guest|console|gdrom|fb_pending_sof[24]}
{dreamcast_guest|console|gdrom|fb_sof1[24]}
{dreamcast_guest|console|gdrom|retired_raster[1][31]}
{dreamcast_guest|console|gdrom|started[0]}
{dreamcast_guest|console|gdrom|started[31]}
{dreamcast_guest|console|gdrom|ticks[31]}
{dreamcast_guest|console|machine|c2dma|destination[17]}
{dreamcast_guest|console|machine|c2dma|state.IDLE}
{dreamcast_guest|console|machine|c2dma|state.IDLE~DUPLICATE}
{dreamcast_guest|console|machine|c2dma|state.TRANSFER}
{dreamcast_guest|console|machine|channel0_owner.PVR_DEVICE}
{dreamcast_guest|console|machine|pvr_bus|pending}
{dreamcast_guest|console|machine|pvr_bus|pio_write}
{dreamcast_guest|console|machine|pvr_config|render_pending}
{dreamcast_guest|console|machine|pvr_config|write_data[24]}
{dreamcast_guest|console|machine|pvr_config|write_slot[5]}
{dreamcast_guest|console|machine|pvr_config|write_slot[5]~BLOCK_INPUT_MUX_PASSTHROUGH_X75_Y24_N0_I34_dff}
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]}
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[14]}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[14]~C4_X80_Y16_N0_I22_dff}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[6]}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[6]~C4_X79_Y16_N0_I26_dff}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[9]}
{dreamcast_guest|console|machine|pvr_dma|pvr_current[9]~C4_X80_Y14_N0_I6_dff}
{dreamcast_guest|console|machine|pvr_dma|state.TRANSFER}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[12]}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[17]}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[19]}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[19]~BLOCK_INPUT_MUX_PASSTHROUGH_X80_Y20_N0_I51_dff}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[21]}
{dreamcast_guest|console|machine|renderer.framebuffer|write_address[9]}
{dreamcast_guest|console|machine|renderer.framebuffer|write_valid}
{dreamcast_guest|console|machine|renderer.frame|start_pending}
{dreamcast_guest|console|machine|renderer.port_bank[2]}
{dreamcast_guest|console|machine|renderer.select_direct}
{dreamcast_guest|console|machine|renderer.select_writer}
{dreamcast_guest|console|machine|renderer.snoop_armed}
{dreamcast_guest|console|vram|captured_address[12]}
{dreamcast_guest|console|vram|captured_address[17]}
{dreamcast_guest|console|vram|captured_address[19]}
{dreamcast_guest|console|vram|captured_address[21]}
{dreamcast_guest|console|vram|captured_address[9]}
{dreamcast_guest|console|vram|ram_line[4][24]}
{dreamcast_guest|console|vram|row_group[12]}
{dreamcast_guest|console|vram|row_group[17]}
{dreamcast_guest|console|vram|row_group[19]}
{dreamcast_guest|console|vram|row_group[21]}
{dreamcast_guest|console|vram|row_group[9]}
{dreamcast_guest|console|vram|state.DONE}
{dreamcast_guest|controller_sync[0]}
{dreamcast_guest|controller_sync[1]}
{dreamcast_guest|controller_sync[1]~DUPLICATE}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}
{dreamcast_guest|fabric_reset|sync_regs[1]}
{dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|din_s1}
{dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[0]}
{dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]}
}
set survey {
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]}
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}
{dreamcast_guest|controller_sync[1]}
{dreamcast_guest|controller_sync[1]~DUPLICATE}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}
}
set pairs {
{{dreamcast_guest|calibration_sync[0]} {dreamcast_guest|calibration_sync[1]}}
{{dreamcast_guest|calibration_sync[1]} {dreamcast_guest|console|machine|pvr_dma|pvr_current[14]~C4_X80_Y16_N0_I22_dff}}
{{dreamcast_guest|calibration_sync[1]} {dreamcast_guest|console|machine|pvr_dma|pvr_current[6]~C4_X79_Y16_N0_I26_dff}}
{{dreamcast_guest|calibration_sync[1]} {dreamcast_guest|console|machine|pvr_dma|pvr_current[9]~C4_X80_Y14_N0_I6_dff}}
{{dreamcast_guest|console|boot_loader|running} {dreamcast_guest|console|machine|renderer.snoop_armed}}
{{dreamcast_guest|console|machine|c2dma|destination[17]} {dreamcast_guest|console|vram|row_group[17]}}
{{dreamcast_guest|console|machine|c2dma|state.IDLE~DUPLICATE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|c2dma|state.IDLE~DUPLICATE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|c2dma|state.TRANSFER} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|c2dma|state.TRANSFER} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|channel0_owner.PVR_DEVICE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|channel0_owner.PVR_DEVICE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|pvr_bus|pending} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|pvr_bus|pending} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|pvr_bus|pio_write} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|pvr_bus|pio_write} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|pvr_config|write_slot[5]~BLOCK_INPUT_MUX_PASSTHROUGH_X75_Y24_N0_I34_dff} {dreamcast_guest|console|gdrom|fb_sof1[24]}}
{{dreamcast_guest|console|machine|pvr_dma|pvr_current[14]~C4_X80_Y16_N0_I22_dff} {dreamcast_guest|console|vram|row_group[19]}}
{{dreamcast_guest|console|machine|pvr_dma|state.TRANSFER} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|pvr_dma|state.TRANSFER} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_address[12]} {dreamcast_guest|console|vram|row_group[12]}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_address[17]} {dreamcast_guest|console|vram|row_group[17]}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_address[19]~BLOCK_INPUT_MUX_PASSTHROUGH_X80_Y20_N0_I51_dff} {dreamcast_guest|console|vram|row_group[19]}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_address[21]} {dreamcast_guest|console|vram|row_group[21]}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_address[9]} {dreamcast_guest|console|vram|row_group[9]}}
{{dreamcast_guest|console|machine|renderer.framebuffer|write_valid} {dreamcast_guest|console|vram|ram_line[4][24]}}
{{dreamcast_guest|console|machine|renderer.frame|start_pending} {dreamcast_guest|console|gdrom|started[0]}}
{{dreamcast_guest|console|machine|renderer.frame|start_pending} {dreamcast_guest|console|gdrom|started[31]}}
{{dreamcast_guest|console|machine|renderer.port_bank[2]} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|renderer.port_bank[2]} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|machine|renderer.snoop_armed} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|machine|renderer.snoop_armed} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|console|vram|state.DONE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]}}
{{dreamcast_guest|console|vram|state.DONE} {dreamcast_guest|console|gdrom|aica_trace|event_count[3]~DUPLICATE}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[0]}}
{{dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[0]} {dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]}}
{{dreamcast_guest|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|lock_sync_inst|dreg[1]} {dreamcast_guest|controller_sync[0]}}
}
proc emit {fd args} {puts $fd [join $args "\t"]}
set nd [open [file join $out registers.tsv] w]
set cones [open [file join $out cones.tsv] w]
set timed [open [file join $out footprint-pairs.tsv] w]
set worst [open [file join $out worst.tsv] w]
set seen [dict create]
foreach name $wanted {
    set regs {}
    foreach_in_collection r [get_registers -nowarn $name] {
        if {[get_node_info -name $r] eq $name} {lappend regs $r}
    }
    emit $nd $name [llength $regs]
    if {[llength $regs] > 1} {error "ambiguous exact node $name"}
    if {![llength $regs]} {continue}
    set r [lindex $regs 0]
    dict set seen $name $r
    foreach dir {IN OUT} {
        if {$dir eq "IN"} {set nbrs [get_fanins $r]} else {set nbrs [get_fanouts $r]}
        foreach_in_collection other $nbrs {emit $cones $name $dir [get_node_info -name $other]}
    }
}
close $nd
close $cones
# A route-assigned soft-reset register and the controller-ready fanout must be reviewed as implemented.
set census [open [file join $out census.tsv] w]
foreach pattern {{dreamcast_guest|controller_sync*} {dreamcast_guest|console|machine|pvr_display|soft_reset*} {dreamcast_guest|console|gdrom|aica_trace|event_count*}} {
    foreach_in_collection reg [get_registers -nowarn $pattern] {
        emit $census $pattern [get_node_info -name $reg]
    }
}
close $census
set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "unexpected number of corners"}
proc metric {path} {
    return [list [get_node_info -name [get_path_info -from $path]] [get_node_info -name [get_path_info -to $path]] [get_path_info -slack $path] [get_clock_info -name [get_path_info -from_clock $path]] [get_clock_info -name [get_path_info -to_clock $path]]]
}
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    foreach pair $pairs {
        lassign $pair src dst
        foreach kind {setup hold} {
            if {![dict exists $seen $src] || ![dict exists $seen $dst]} {emit $timed $model $kind $src $dst MISSING_REGISTER; continue}
            set paths [get_timing_paths -$kind -from [dict get $seen $src] -to [dict get $seen $dst] -npaths 1 -nworst 1]
            if {[get_collection_size $paths] != 1} {emit $timed $model $kind $src $dst MISSING_PATH; continue}
            foreach_in_collection path $paths {emit $timed $model $kind {*}[metric $path]}
        }
    }
    foreach name $survey {
        if {![dict exists $seen $name]} {continue}
        foreach dir {-to -from} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind $dir [dict get $seen $name] -npaths 1 -nworst 1]
                if {[get_collection_size $paths] != 1} {emit $worst $model $name $dir $kind MISSING_PATH; continue}
                foreach_in_collection path $paths {emit $worst $model $name $dir $kind {*}[metric $path]}
            }
        }
    }
    flush $timed
    flush $worst
}
close $timed
close $worst
delete_timing_netlist
project_close
exit 0
}
if {[lindex $quartus(args) 2] eq "retained-controls"} {
# Additional routed proof of each emitted control edge at each operating corner.
load_package sta
cd [lindex $quartus(args) 0]
set out [lindex $quartus(args) 1]
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set control {
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}
{dreamcast_guest|controller_sync[1]}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}
}
set ingress {
{dreamcast_guest|calibration_sync[1]}
{dreamcast_guest|console|boot_loader|running}
{dreamcast_guest|console|machine|pvr_display|write_data[1]}
{dreamcast_guest|console|machine|pvr_display|write_pending}
{dreamcast_guest|console|machine|pvr_display|write_slot[0]}
{dreamcast_guest|console|machine|pvr_display|write_slot[1]}
{dreamcast_guest|console|machine|pvr_display|write_slot[2]}
{dreamcast_guest|console|machine|pvr_display|write_slot[3]}
{dreamcast_guest|console|machine|pvr_display|write_slot[4]}
{dreamcast_guest|console|machine|pvr_display|write_slot[5]}
{dreamcast_guest|console|machine|pvr_display|write_slot[6]}
{dreamcast_guest|console|machine|pvr_display|write_slot[7]}
{dreamcast_guest|controller_sync[0]}
{dreamcast_guest|fabric_reset|sync_regs[1]}
}
set pairs {
{{dreamcast_guest|calibration_sync[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|boot_loader|running} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_data[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_pending} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[0]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[2]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[3]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[4]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[5]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[6]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[7]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}}
{{dreamcast_guest|controller_sync[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}}
}
proc name {node} {return [get_node_info -name $node]}
proc emit {fd args} {puts $fd [join $args "\t"]}
set regs [dict create]
set co [open [file join $out subsets.tsv] w]
array set size {}
foreach n [concat $control $ingress] {
    set matches {}
    foreach_in_collection r [get_registers -nowarn $n] {
        if {[name $r] eq $n} {lappend matches $r}
    }
    if {[llength $matches] != 1} {error "missing or ambiguous control $n"}
    set r [lindex $matches 0]
    dict set regs $n $r
    if {$n ni $control} {continue}
    foreach edgekind {synch asynch clock} {
        foreach_in_collection e [get_fanins -$edgekind $r] {emit $co $n IN $edgekind [name $e]}
        foreach_in_collection e [get_fanouts -$edgekind $r] {emit $co $n OUT $edgekind [name $e]}
    }
    set size($n) [get_collection_size [get_fanouts $r]]
}
close $co
set timing [open [file join $out coverage.tsv] w]
set directed [open [file join $out incoming.tsv] w]
set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "unexpected operating corner count"}
foreach_in_collection c $corners {
    set_operating_conditions $c
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $c]
    foreach n $control {
        set r [dict get $regs $n]
        # One path per actual endpoint; a full duplicated path budget hides nothing.
        set cap [expr {$size($n)+16}]
        foreach kind {setup hold recovery removal} {
            set paths [get_timing_paths -$kind -from $r -npaths $cap -nworst 1]
            if {[get_collection_size $paths] >= $cap} {error "clipped control coverage $n $kind"}
            foreach_in_collection path $paths {
                set src [name [get_path_info -from $path]]
                set dst [name [get_path_info -to $path]]
                set launch [get_clock_info -name [get_path_info -from_clock $path]]
                set latch [get_clock_info -name [get_path_info -to_clock $path]]
                emit $timing $model $kind $n $src $dst [get_path_info -slack $path] $launch $latch
            }
        }
    }
    foreach pair $pairs {
        lassign $pair src dst
        foreach k {setup hold} {
            set paths [get_timing_paths -$k -from [dict get $regs $src] -to [dict get $regs $dst] -npaths 1 -nworst 1]
            if {[get_collection_size $paths] != 1} {emit $directed $model $k $src $dst MISSING;continue}
            foreach_in_collection q $paths {
                emit $directed $model $k [name [get_path_info -from $q]] [name [get_path_info -to $q]] [get_path_info -slack $q] [get_clock_info -name [get_path_info -from_clock $q]] [get_clock_info -name [get_path_info -to_clock $q]]
            }
        }
    }
    flush $timing
    flush $directed
}
close $directed
close $timing
delete_timing_netlist
project_close
exit 0
}
if {[lindex $quartus(args) 2] eq "retained-pins"} {
# Enumerate raw TimeQuest edges independently of its get_fanouts filters.
load_package sta
cd [lindex $quartus(args) 0]
set out [lindex $quartus(args) 1]
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
set control {
{dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}
{dreamcast_guest|controller_sync[1]}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}
{dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}
}
set ingress {
{dreamcast_guest|calibration_sync[1]}
{dreamcast_guest|console|boot_loader|running}
{dreamcast_guest|console|machine|pvr_display|write_data[1]}
{dreamcast_guest|console|machine|pvr_display|write_pending}
{dreamcast_guest|console|machine|pvr_display|write_slot[0]}
{dreamcast_guest|console|machine|pvr_display|write_slot[1]}
{dreamcast_guest|console|machine|pvr_display|write_slot[2]}
{dreamcast_guest|console|machine|pvr_display|write_slot[3]}
{dreamcast_guest|console|machine|pvr_display|write_slot[4]}
{dreamcast_guest|console|machine|pvr_display|write_slot[5]}
{dreamcast_guest|console|machine|pvr_display|write_slot[6]}
{dreamcast_guest|console|machine|pvr_display|write_slot[7]}
{dreamcast_guest|controller_sync[0]}
{dreamcast_guest|fabric_reset|sync_regs[1]}
}
set pairs {
{{dreamcast_guest|calibration_sync[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|boot_loader|running} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_data[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_pending} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[0]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[2]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[3]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[4]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[5]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[6]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|console|machine|pvr_display|write_slot[7]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}}
{{dreamcast_guest|controller_sync[0]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}}
{{dreamcast_guest|controller_sync[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|console|machine|pvr_display|soft_reset[1]~R6_X61_Y24_N0_I3_dff}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_1}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_2}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_3}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_4}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_5}}
{{dreamcast_guest|fabric_reset|sync_regs[1]} {dreamcast_guest|controller_sync[1]~DUPLICATE_Duplicate_6}}
}
proc nn {id} {get_node_info -name $id}
proc emit {fd args} {puts $fd [join $args "\t"]}
set fd [open [file join $out graph.tsv] w]
set out_fd [open [file join $out out.tsv] w]
foreach n $control {
    set hits {}
    foreach_in_collection r [get_registers -nowarn $n] {
        if {[nn $r] eq $n} {lappend hits $r}
    }
    if {[llength $hits] != 1} {error "missing or ambiguous control $n"}
    set r [lindex $hits 0]
    foreach_in_collection x [get_fanouts $r] {
        emit $out_fd $n [nn $x]
    }
    set pending [list $r]
    set seen [dict create]
    for {set i 0} {$i < [llength $pending]} {incr i} {
        set p [lindex $pending $i]
        if {[dict exists $seen $p]} {continue}
        dict set seen $p 1
        foreach edge [get_node_info -fanout_edges $p] {
            set q [get_edge_info -dst $edge]
            set kind [get_edge_info -type $edge]
            set qkind [get_node_info -type $q]
            set disabled [get_edge_info -is_disabled $edge]
            emit $fd $n [nn $p] [nn $q] $kind $qkind $disabled
            if {$qkind ni {reg port}} {lappend pending $q}
        }
    }
    if {[dict size $seen] <= 1} {error "empty raw fanout graph $n"}
    flush $fd
    flush $out_fd
}
close $fd
close $out_fd
delete_timing_netlist
project_close
exit 0
}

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
# Five PVR connections and seventeen trace connections can be nominated. The
# query adds evidence only for a directed pair observed in the bus reports.
if {![string is integer -strict $connection_count] || $connection_count < 0 || $connection_count > 22} {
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
