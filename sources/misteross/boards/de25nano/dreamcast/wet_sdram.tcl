# Exact already-fitted wet wave SDRAM audit. Read-only time model.
set bridge {dreamcast_guest|console|wave_service|bridge}
set phy {dreamcast_guest|wave_phy|}
set bus {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set ref {fes_video_inst|video_clock|iopll_0_refclk}
set pin_clock DRAM_CLK

proc emit {fh args} {
    foreach x $args {if {[regexp {[\t\n]} $x]} {error "unsafe field in SDRAM evidence"}}
    puts $fh [join $args "\t"]
}
proc names {collection} {
    set n [list]
    foreach_in_collection x $collection {lappend n [get_node_info -name $x]}
    return [lsort -unique $n]
}
proc need_clock {fh name period} {
    set c [get_clocks -nowarn $name]
    if {[get_collection_size $c]!=1 || [get_clock_info -name $c] ne $name ||
        abs([get_clock_info -period $c]-$period)>0.002} {error "changed clock $name"}
    emit $fh CLK $name [get_clock_info -period $c] [get_clock_info -type $c] [get_clock_info -waveform $c]
    return $c
}
proc show_paths {fh counts model phase kind query anchor paths limit} {
    set n [get_collection_size $paths]
    emit $counts $model $phase $kind $query $anchor $n $limit
    foreach_in_collection path $paths {
        emit $fh $model $phase $kind \
            [get_node_info -name [get_path_info -from $path]] \
            [get_node_info -name [get_path_info -to $path]] [get_path_info -slack $path] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]]
    }
}
proc bounded {fh counts model phase kind src dst} {
    set paths [get_timing_paths -$kind -from $src -to $dst -npaths 2048 -nworst 1]
    show_paths $fh $counts $model $phase $kind collection both $paths 2048
}
proc run {out} {
    global bridge phy bus ref pin_clock
    set clocks [open [file join $out clocks.tsv] {WRONLY CREAT EXCL}]
    set inv [open [file join $out inventory.tsv] {WRONLY CREAT EXCL}]
    set obs [open [file join $out sdram-paths.tsv] {WRONLY CREAT EXCL}]
    set counts [open [file join $out path-counts.tsv] {WRONLY CREAT EXCL}]
    try {
        set refc [need_clock $clocks $ref 20.0]
        need_clock $clocks $bus 10.0
        set dc [need_clock $clocks $pin_clock 20.0]
        emit $clocks DRAM_LINEAGE [get_clock_info -is_inverted $dc] [get_clock_info -master_clock_pin $dc] \
            [get_clock_info -master_clock $dc] [names [get_clock_info -targets $dc]]
        lassign [get_clock_info -waveform $refc] rr rf
        lassign [get_clock_info -waveform $dc] dr df
        if {![get_clock_info -is_inverted $dc] || [get_clock_info -master_clock $dc] ne $ref ||
            [names [get_clock_info -targets $dc]] ne {DRAM_CLK} || abs($rr)>0.002 || abs($rf-10.0)>0.002 ||
            abs($dr-10.0)>0.002 || abs($df-20.0)>0.002} {error "original positive reference/inverted SDRAM waveform changed"}
        set reset_scope {dreamcast_guest|wave_reset|sync_regs*}
        set reset_pins [get_pins -compatibility_mode -nocase -nowarn "$reset_scope|clrn"]
        if {[get_collection_size $reset_pins]==0} {
            set reset_pins [get_pins -compatibility_mode -nocase -nowarn "$reset_scope|aclr"]
        }
        if {[get_collection_size $reset_pins]!=2} {error "expected exactly two SDRAM reset-release async pins"}
        foreach n [names $reset_pins] {emit $clocks RESET_RELEASE_PIN $n}
        set inputs [get_ports {DRAM_DQ[*]}]
        set oe [get_ports {DRAM_DQ[*] DRAM_ADDR[*] DRAM_BA[*] DRAM_CS_n[*] DRAM_CKE DRAM_RAS_n DRAM_CAS_n DRAM_WE_n DRAM_LDQM DRAM_UDQM}]
        if {[get_collection_size $inputs]!=16 || [get_collection_size $oe]!=39} {error "SDRAM pinset changed"}
        set req_s [get_registers -nowarn [list "$bridge|saved_word*" "$bridge|saved_write*" "$bridge|saved_mask*" "$bridge|saved_data*"]]
        set req_d [get_registers -nowarn [list "$bridge|active_line*" "$bridge|active_write*" "$bridge|active_be*" "$bridge|active_wdata*"]]
        set rep_s [get_registers -nowarn "$bridge|reply_packet*"]
        set rep_d [get_registers -nowarn "$bridge|rdata*"]
        set mem_pins [get_pins -compatibility_mode -nocase -nowarn "$bridge|lines_rtl*"]
        set mem_d [list]
        foreach_in_collection p $mem_pins {
            set n [get_node_info -name $p]
            if {[regexp -nocase {\|port[ab]datain(?:\[[0-9]+\])?$} $n]} {lappend mem_d $p}
            emit $inv cache_pin $n
        }
        foreach {role c} [list input $inputs output $oe req_src $req_s req_dst $req_d reply_src $rep_s reply_dst $rep_d] {
            foreach n [names $c] {emit $inv $role $n}
        }
        foreach p $mem_d {emit $inv cache_d [get_node_info -name $p]}
        set corners [get_available_operating_conditions]
        if {[get_collection_size $corners]!=4} {error "unexpected timing corner count"}
        foreach_in_collection corner $corners {
            set_operating_conditions $corner
            update_timing_netlist
            set model [get_operating_conditions_info -display_name $corner]
            foreach kind {setup hold} {
                foreach_in_collection p $inputs {
                    set name [get_node_info -name $p]
                    show_paths $obs $counts $model sdram_input $kind pin $name \
                        [get_timing_paths -$kind -from $p -npaths 1 -nworst 1] 2
                }
                foreach_in_collection p $oe {
                    set name [get_node_info -name $p]
                    if {$name in {{DRAM_ADDR[11]} {DRAM_ADDR[12]}}} {continue}
                    show_paths $obs $counts $model sdram_output $kind pin $name \
                        [get_timing_paths -$kind -to $p -npaths 1 -nworst 1] 2
                }
                foreach {role src dst} [list sdram_request $req_s $req_d sdram_reply $rep_s $rep_d] {
                    if {[get_collection_size $src] && [get_collection_size $dst]} {
                        bounded $obs $counts $model $role $kind $src $dst
                        # Independently observe at least one path sourced by each live payload register.
                        foreach_in_collection p $src {
                            set n [get_node_info -name $p]
                            show_paths $obs $counts $model $role $kind source $n \
                                [get_timing_paths -$kind -from $p -to $dst -npaths 1 -nworst 1] 2
                        }
                    } else {emit $counts $model $role $kind collection both 0 2048}
                }
                # Cache D is optional when recognizable. Do not query arbitrary RAM
                # pins as substitutes for missing D nodes, and don't impose
                # all-lane timing completeness on this supplemental readout.
                foreach p $mem_d {
                    set name [get_node_info -name $p]
                    show_paths $obs $counts $model sdram_cache_d $kind pin $name \
                        [get_timing_paths -$kind -from $rep_s -to $p -npaths 1 -nworst 1] 2
                }
            }
        }
        report_clocks -file [file join $out clock-detail.rpt]
        report_exceptions -file [file join $out exceptions.rpt]
        report_sdc -ignored -file [file join $out ignored.rpt]
    } finally {foreach f [list $clocks $inv $obs $counts] {close $f}}
}
proc main {project out} {
    set project [file normalize $project]
    set out [file normalize $out]
    if {![file isdirectory $out] || $out eq $project || [string first "${project}/" "${out}/"]==0} {
        error "output must be an existing private evidence directory outside project"
    }
    load_package sta
    cd $project
    project_open golden_top -revision golden_top
    try {
        create_timing_netlist
        try {
            read_sdc
            update_timing_netlist
            run $out
        } finally {delete_timing_netlist}
    } finally {project_close}
}
if {[info exists quartus(args)]} {
    if {[llength $quartus(args)]!=2} {error "expected private project and evidence directory"}
    main {*}$quartus(args)
}
