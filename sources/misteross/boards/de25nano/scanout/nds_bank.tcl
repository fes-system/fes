# DS Bank B. Read the fitted copy using the existing SDC, without adding exceptions.
load_package sta
proc nds_fitted {pattern} {
    set regs [get_registers -nowarn $pattern]
    if {[get_collection_size $regs] != 1} {error "missing or ambiguous DS register $pattern"}
    return $regs
}
proc nds_edges {stream role node collection} {
    foreach_in_collection n $collection {
        puts $stream [join [list $role $node [get_node_info -name $n]] "\t"]
    }
}
proc nds_paths {stream model role kind args} {
    set found [get_timing_paths -$kind {*}$args -npaths 65536 -nworst 1]
    if {[get_collection_size $found] >= 65536} {error "truncated $role $kind evidence"}
    foreach_in_collection p $found {
        puts $stream [join [list $model $role $kind \
            [get_node_info -name [get_path_info -from $p]] [get_node_info -name [get_path_info -to $p]] \
            [get_path_info -slack $p] [get_clock_info -name [get_path_info -from_clock $p]] \
            [get_clock_info -name [get_path_info -to_clock $p]]] "\t"]
    }
}

# read_sdc can create variables in its caller (including a pins array).
# Run the fitted queries in a fresh scope after all board SDC has loaded.
proc nds_review {output} {
    set resets {nds_cal_reset fpga_ddr|bank|port_reset fes_video_inst|config_reset}
    set level {fpga_ddr|bank|calibration|calibrated}
    set meta {fpga_ddr|calibrated_sync[0]}
    set second {fpga_ddr|calibrated_sync[1]}
    set ready {fpga_ddr|ready_q}
    set qualified {fes_video_inst|qualified_sync[0]}
    set sink {fpga_ddr|bank|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}

    set inventory [open [file join $output topology.tsv] w]
    set clear_nodes {}
    set links [list $meta $second $qualified]
    foreach inst $resets {
        set first [format {%s|sync_regs[0]} $inst]
        set last  [format {%s|sync_regs[1]} $inst]
        lappend clear_nodes $first $last
        lappend links $first
        nds_edges $inventory out $last [get_fanouts [nds_fitted $last]]
    }
    foreach node $clear_nodes {
        set clear_pins [get_pins -compatibility_mode -nocase -nowarn [list "$node|clrn" "$node|aclr"]]
        if {[get_collection_size $clear_pins] != 1} {error "expected one asynchronous clear for $node"}
        nds_edges $inventory clear $node [get_fanins $clear_pins]
    }
    foreach node [concat $links [list $level]] {
        nds_edges $inventory out $node [get_fanouts [nds_fitted $node]]
    }
    foreach node [list $meta $second $ready] {
        nds_edges $inventory in $node [get_fanins [nds_fitted $node] -synch]
    }
    set port_release [nds_fitted {fpga_ddr|bank|port_reset|sync_regs[1]}]
    foreach_in_collection n [get_fanouts $port_release] {
        set name [get_node_info -name $n]
        if {[regexp {^soc_inst\|subsys_periph\|pb_cpu_0\|altera_avalon_mm_bridge_inst\|wr_reg_writedata\[[0-9]+\]~ENA_dff$} $name]} {
            nds_edges $inventory enable $name [get_fanouts $n]
        }
    }
    close $inventory

    set timing [open [file join $output paths.tsv] w]
    set corners [get_available_operating_conditions]
    if {[get_collection_size $corners] != 4} {error "unexpected timing corner count"}
    set index 0
    foreach_in_collection corner $corners {
        set_operating_conditions $corner
        update_timing_netlist
        set model [get_operating_conditions_info -display_name $corner]
        foreach inst $resets {
            set last [nds_fitted [format {%s|sync_regs[1]} $inst]]
            foreach kind {recovery removal setup hold} {
                nds_paths $timing $model release $kind -from $last
            }
        }
        foreach kind {setup hold} {
            foreach node $links {
                nds_paths $timing $model link $kind -from [nds_fitted $node]
            }
            foreach_in_collection src [get_fanins [nds_fitted $ready] -synch] {
                if {[get_node_info -name $src] ni [list $second {fpga_ddr|bank|port_reset|sync_regs[1]}]} {
                    nds_paths $timing $model controller $kind -from [nds_fitted [get_node_info -name $src]] -to [nds_fitted $ready]
                }
            }
            nds_paths $timing $model hard_ip $kind -to [nds_fitted $sink]
        }
        # The single asynchronous bit has a datapath bound. A single-path
        # max-skew assignment cannot establish it.
        set file [file join $output calibration-$index.rpt]
        set result [report_timing -setup -data_delay -from [nds_fitted $level] -to [nds_fitted $meta] -npaths 1 -file $file]
        if {[lindex $result 0] != 1} {error "missing calibration transfer for $model"}
        # These registers are also reset consumers on the port clock.
        # Keep a complete path summary for each bit in every delay family.
        set held [get_registers -nowarn {fes_audio_inst|audio|held_sample[*]}]
        set pcm [get_registers -nowarn {fes_audio_inst|audio|pcm[*]}]
        set width [get_collection_size $held]
        if {$width ni {20 32} || [get_collection_size $pcm] != $width} {
            error "unexpected DS stereo register count"
        }
        foreach {role options} {setup {-setup} hold {-hold} data {-setup -data_delay}} {
            set file [file join $output pcm-$index-$role.rpt]
            set result [report_timing {*}$options -from $held -to $pcm -npaths 33 -nworst 1 \
                -detail path_only -file $file]
            if {[lindex $result 0] != $width} {error "incomplete DS stereo $role paths for $model"}
        }
        incr index
    }
    close $timing
}

# Physical duplicates can acquire a different ordinal on each fit. Record
# the actual connected input pins so the receipt checks their source.
proc nds_mode_copies {output} {
    load_package atoms
    read_atom_netlist -type cmp
    set stream [open [file join $output mode-copies.tsv] w]
    set base {soc_inst|subsys_periph|fes_scanout|fes_scanout|session|loader|dsi_memory}
    foreach_in_collection atom [get_atom_nodes -matching "${base}~*Duplicate*"] {
        set name [get_atom_node_info -node $atom -key NAME]
        set suffix [string range $name [string length $base] end]
        if {![regexp {^~(DUPLICATE)?_Duplicate(_[1-9][0-9]*)?$} $suffix]} continue
        if {[get_atom_node_info -node $atom -key TYPE] ne "FF"} {error "unexpected type for $name"}
        foreach i [get_atom_iports -node $atom] {
            set driver [get_atom_port_info -node $atom -port_id $i -type iport -key fanin]
            if {![llength $driver]} continue
            if {[llength $driver] != 2} {error "ambiguous input at $name"}
            set pin [get_atom_port_info -node $atom -port_id $i -type iport -key type]
            set from [get_atom_node_info -node [lindex $driver 0] -key NAME]
            puts $stream [join [list $name $pin $from] "\t"]
        }
    }
    close $stream
}

cd [lindex $quartus(args) 0]
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
nds_review [lindex $quartus(args) 1]
delete_timing_netlist
nds_mode_copies [lindex $quartus(args) 1]
project_close
