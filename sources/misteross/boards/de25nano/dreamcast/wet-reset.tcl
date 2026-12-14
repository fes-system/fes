# In a private clone of the exact fitted project (no fitting or netlist write):
# quartus_sta -t wet-reset.tcl PROJECT_DIRECTORY OUTPUT_DIRECTORY
load_package sta
if {[llength $quartus(args)] ni {2 3 4}} {error "need project directory, new output directory and optional wide mode"}
lassign $quartus(args) project output pending_mode loader_mode
if {[llength $quartus(args)] == 4 && $loader_mode ne "hps-only"} {error "unknown loader mode"}
if {$pending_mode ni {{} wide-pending single-pending}} {error "unknown wet reset pending mode"}
set output [file normalize $output]
if {[file exists $output]} {error "audit output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist

set base {dreamcast_guest|guest_audio}
set mclk "$base|audio_clock|iopll_0_outclk0"
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
proc names {coll} {
    set n {}
    foreach_in_collection node $coll {lappend n [get_node_info -name $node]}
    return [lsort $n]
}
proc endpoint {kind name} {
    switch $kind {
        reg {
            # Same literal-name filter as the vetted signoff.tcl.
            set exact {}
            foreach_in_collection reg [get_registers -nowarn $name] {
                if {[get_node_info -name $reg] eq $name} {lappend exact $reg}
            }
            if {[llength $exact] != 1} {error "missing/ambiguous literal reg $name"}
            return [lindex $exact 0]
        }
        pin {
            set exact {}
            foreach_in_collection pin [get_pins -compatibility_mode -nocase -nowarn $name] {
                if {[get_node_info -name $pin] eq $name} {lappend exact $pin}
            }
            if {[llength $exact] != 1} {error "missing/ambiguous literal pin $name"}
            return [lindex $exact 0]
        }
        port {set coll [get_ports $name]}
        default {error "unknown endpoint kind $kind"}
    }
    if {[names $coll] ne [list $name]} {error "missing/ambiguous $kind $name"}
    return $coll
}
proc exactly {actual expected message} {
    if {$actual ne $expected} {error "$message: got <$actual>, expected <$expected>"}
}
proc clear_pin {r} {
    set hits {}
    foreach s {clrn aclr} {
        set p "$r|$s"
        set c [get_pins -compatibility_mode -nocase -nowarn $p]
        foreach_in_collection pin $c {
            if {[get_node_info -name $pin] eq $p} {lappend hits $p}
        }
    }
    if {[llength $hits] != 1} {error "expected exactly one physical clear pin for $r, got $hits"}
    return [lindex $hits 0]
}
set ref {fes_video_inst|video_clock|iopll_0_refclk}
set wave {dreamcast_guest|wave_reset|sync_regs}
set w0 "${wave}\[0\]"
set w1 "${wave}\[1\]"
set a0 "$base|lock_source\[0\]"
set a1 "$base|lock_source\[1\]"
set lock_name "$base|audio_clock|iopll_0|tennm_ph2_iopll|lock"
set lock [endpoint pin $lock_name]
set mpll_name {dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll|lock}
set mpll [endpoint pin $mpll_name]
set regs [list $a0 $a1 "$base|lock_meta" "$base|lock_sync"]
set topo [open [file join $output topology.tsv] w]
puts $topo "role\tfrom\tto\tdetail"
exactly [names [get_fanouts $lock]] [lsort $regs] "unexpected audio PLL terminal"
set raw_cuts {}
foreach r $regs {
    set p [clear_pin $r]
    exactly [names [get_fanouts -no_logic -through [endpoint pin $p] $lock]] [list $r] "audio PLL not direct physical clear"
    puts $topo [join [list audio_pll $lock_name $p $r] "\t"]
    lappend raw_cuts [list $lock_name $p]
}
set sdm {auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|configresetfabric|conf_reset_src|ag.sdm_gpo_out_user_reset~internal_ctrl_clock.reg}
if {$loader_mode eq "hps-only"} {
    set sdm {auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|sdm_gpo_out_user_reset~internal_ctrl_clock.reg}
}
foreach r [list $w0 $w1] {
    set p [clear_pin $r]
    set c [endpoint pin $p]
    exactly [names [get_fanouts -through $c $mpll]] [list $r] "machine PLL is not physical wave clear peer"
    set peers [names [get_fanins $c]]
    puts $topo [join [list wave_clear $mpll_name $p $peers] "\t"]
    flush $topo
    if {[llength $peers] != 2 || $sdm ni $peers ||
        ($mpll_name ni $peers && {dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll~pll_ctrl_reg} ni $peers)} {
        error "unexpected exact wave raw-clear cone for $p: $peers"
    }
    # Wave SDC cuts the two exact assertion pins, not local release D.
    lappend raw_cuts [list {} $p]
}
set timed {}
foreach {s d c} [list $a0 $a1 $holly "$base|lock_meta" "$base|lock_sync" $mclk $w0 $w1 $ref] {
    set r [endpoint reg $s]
    set dp [endpoint pin "$d|d"]
    exactly [names [get_fanouts $r]] [list $d] "first-stage fanout must be one receiver"
    exactly [names [get_fanouts -no_logic -through $dp $r]] [list $d] "first-stage receiver not direct D"
    set loads [names [get_fanouts [endpoint reg $d]]]
    if {![llength $loads] || [llength [lsort -unique $loads]] != [llength $loads]} {error "empty/ambiguous release fanout for $d"}
    foreach l $loads {puts $topo [join [list release_fanout $d $l {}] "\t"]}
    puts $topo [join [list direct_D $s "$d|d" $c] "\t"]
    foreach k {setup hold} {lappend timed [list $k $s "$d|d" $c $c]}
}
# Known fitted asynchronous sinks of the new wave release, exactly named.
set svc {dreamcast_guest|console|wave_service}
set rr [endpoint reg $w1]
foreach {leaf c} {{fab_rst[0]} HOLLY {fab_rst[1]} HOLLY {sd_rst[0]} REF {sd_rst[1]} REF} {
    set r "$svc|$leaf"
    set p [clear_pin $r]
    exactly [names [get_fanouts -through [endpoint pin $p] $rr]] [list $r] "wave release not connected to physical $p"
    set dst [expr {$c eq "HOLLY" ? $holly : $ref}]
    puts $topo [join [list downstream_clear $w1 $p $dst] "\t"]
    foreach k {recovery removal} {lappend timed [list $k $w1 $p $ref $dst]}
}
# Existing audio serializer release is a separate local MCLK recovery arc.
foreach leaf {pin_i2s pin_lrclk} {
    set r "$base|$leaf"
    set p [clear_pin $r]
    exactly [names [get_fanouts -through [endpoint pin $p] [endpoint reg "$base|lock_sync"]]] [list $r] "serializer reset pin disconnected"
    puts $topo [join [list downstream_clear "$base|lock_sync" $p $mclk] "\t"]
    foreach k {recovery removal} {lappend timed [list $k "$base|lock_sync" $p $mclk $mclk]}
}
close $topo
set cf [open [file join $output clocks.tsv] w]
foreach {c target} [list $holly 10.000 $ref 20.000 $mclk 81.380208333] {
    set cc [get_clocks $c]
    if {[get_collection_size $cc]!=1 || [get_clock_info -name $cc] ne $c ||
        abs([get_clock_info -period $cc]-$target)>0.015} {error "wrong exact reset clock $c"}
    puts $cf [join [list $c [get_clock_info -period $cc] [get_clock_info -waveform $cc] [get_clock_info -master_clock $cc]] "\t"]
}
close $cf
set pf [open [file join $output paths.tsv] w]
puts $pf "corner\tkind\tsource\tpin\tfrom_clock\tto_clock\tslack\tfull_report"
set xf [open [file join $output assertion-cuts.tsv] w]
puts $xf "corner\tkind\tthrough\tpin\ttimed_count"
set corners [get_available_operating_conditions]
set tf [open [file join $output endpoint-tension.tsv] w]
puts $tf "corner\trole\tdirection\tkind\tsource\tsink\tfrom_clock\tto_clock\tslack"
set pending "$svc|reset_pending"
set pending_copy "${pending}~DUPLICATE"
set fab1 "$svc|fab_rst\[1\]"
set fab_copy "${fab1}~DUPLICATE"
set fab_family [list $fab1]
if {$fab_copy in [names [get_registers -nowarn "${fab1}*"]]} {lappend fab_family $fab_copy}
# Do not infer identity from the suffix. This report inventories the exact
# family and its directional timing; the separate CMP role proves the copy.
set pending_family [list $pending]
if {$pending_mode ne "single-pending"} {lappend pending_family $pending_copy}
set tension [list {*}$pending_family $w1 $fab1]
if {$fab_copy in $fab_family} {lappend tension $fab_copy}
set pending_source_pairs {}
foreach leaf {{bridge|host_state.IDLE} {look|outstanding[3]} {storeq|occupancy[3]}} {
    set role "$svc|$leaf"
    dict set pending_source_pairs $role $role
    dict set pending_source_pairs "$role~DUPLICATE" $role
}
set pending_source_uses {}
set aliases [open [file join $output endpoint-aliases.tsv] w]
puts $aliases "role\tregister\tdirection\tterminal"
foreach {base wanted} [list $pending $pending_family $w1 [list $w1] $fab1 $fab_family] {
    # Audit the entire prefix collection separately; exact lookup is not
    # permission to drop a fitted replica from the timing or cone review.
    set members [names [get_registers -nowarn "${base}*"]]
    exactly $members [lsort $wanted] "unexpected exact fitted TMC replica inventory for $base"
    foreach name $members {
        set obj [endpoint reg $name]
        set inputs [names [get_fanins $obj]]
        set outputs [names [get_fanouts $obj]]
        if {![llength $inputs] || ![llength $outputs]} {error "missing full terminal topology for $name"}
        foreach leaf $inputs {
            if {$pending_mode eq "" && $base eq $pending && [dict exists $pending_source_pairs $leaf] &&
                [dict get $pending_source_pairs $leaf] ne $leaf} {
                dict set pending_source_uses [list $name $leaf] 1
            }
            puts $aliases [join [list $base $name in $leaf] "\t"]
        }
        foreach leaf $outputs {puts $aliases [join [list $base $name out $leaf] "\t"]}
    }
    flush $aliases
}
close $aliases
set models {}
set i 0
set tcount 0
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach cut $raw_cuts {
        lassign $cut source p
        set dst [endpoint pin $p]
        set via {}
        if {$source ne ""} {set via [list -through [endpoint pin $source]]}
        foreach kind {recovery removal} {
            set n [get_collection_size [get_timing_paths -$kind {*}$via -to $dst -npaths 1]]
            if {$n != 0} {error "$model raw $kind not cut at $p"}
            puts $xf [join [list $model $kind $source $p $n] "\t"]
        }
    }
    foreach target $tension {
        set obj [endpoint reg $target]
        foreach direction {-from -to} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind $direction $obj -npaths 1]
                if {[get_collection_size $paths]!=1} {error "missing $model $kind $direction $target"}
                foreach_in_collection path $paths {
                    set a [get_node_info -name [get_path_info -from $path]]
                    set b [get_node_info -name [get_path_info -to $path]]
                    set x [get_clock_info -name [get_path_info -from_clock $path]]
                    set y [get_clock_info -name [get_path_info -to_clock $path]]
                    set slack [get_path_info -slack $path]
                    if {($direction eq "-from" && $a ne $target) ||
                        ($direction eq "-to" && $b ne $target && $b ne "$target|d") ||
                        $x ni [list $holly $ref] || $y ni [list $holly $ref] ||
                        ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                        error "unexpected $model tension path $kind $direction $target: $a -> $b / $x -> $y ($slack)"
                    }
                    incr tcount
                    puts $tf [join [list $model $target $direction $kind $a $b $x $y $slack] "\t"]
                }
            }
        }
        flush $tf
    }
    foreach arc $timed {
        lassign $arc kind source p fc tc
        set src [endpoint reg $source]
        set dst [endpoint pin $p]
        set paths [get_timing_paths -$kind -from $src -to $dst -npaths 1]
        set logical [string range $p 0 [expr {[string last | $p]-1}]]
        if {[get_collection_size $paths]!=1} {error "missing $model $kind $source -> $p"}
        foreach_in_collection path $paths {
            set a [get_node_info -name [get_path_info -from $path]]
            set b [get_node_info -name [get_path_info -to $path]]
            set x [get_clock_info -name [get_path_info -from_clock $path]]
            set y [get_clock_info -name [get_path_info -to_clock $path]]
            set slack [get_path_info -slack $path]
            if {$a ne $source || ($b ne $logical && $b ne $p) || $x ne $fc || $y ne $tc ||
                ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                error "unexpected $model $kind $a -> $b / $x -> $y ($slack)"
            }
            set report [format {arc-%03d.rpt} $i]
            incr i
            report_timing -$kind -from $src -to $dst -npaths 1 -detail full_path -file [file join $output $report]
            puts $pf [join [list $model $kind $a $p $x $y $slack $report] "\t"]
            flush $pf
        }
    }
}
exactly [lsort $models] [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}] "wrong operating conditions"
exactly $tcount [expr {16 * [llength $tension]}] "wrong TMC directional row count"
exactly $i 72 "wrong full-detail arc count"
close $pf
close $xf
close $tf
report_exceptions -file [file join $output exceptions.rpt]
report_sdc -ignored -file [file join $output ignored.rpt]
delete_timing_netlist

# The TimeQuest terminal census establishes where a replica is used. Do not
# infer equivalence from its spelling. Read every immediate pin on the six
# literal ordinary FFs so the verifier can compare drivers and polarity.
proc pending_atom {atom key} {get_atom_node_info -node $atom -key $key}
proc pending_pin {atom port dir key} {get_atom_port_info -node $atom -port_id $port -type $dir -key $key}
proc pending_cmp {output svc pairs} {
    load_package atoms
    read_atom_netlist -type cmp
    set f [open [file join $output pending-source-cmp.tsv] {WRONLY CREAT EXCL}]
    set seen {}
    foreach_in_collection atom [get_atom_nodes -matching "$svc|*"] {
        set name [pending_atom $atom NAME]
        if {![dict exists $pairs $name]} {continue}
        if {[dict exists $seen $name]} {error "duplicate pending source $name"}
        dict set seen $name 1
        set role [dict get $pairs $name]
        foreach key {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF} {
            if {[pending_atom $atom $key] ne "0"} {error "pending source is not an ordinary active FF: $name"}
        }
        puts $f [join [list REG $role $name $atom [pending_atom $atom TYPE] [pending_atom $atom LOCATION]] "\t"]
        foreach port [get_atom_iports -node $atom] {
            set pair [pending_pin $atom $port iport fanin]
            set driver {}; set driver_port {}; set driver_name {}; set signal {}
            if {[llength $pair] == 2} {
                lassign $pair driver driver_port
                set driver_name [pending_atom $driver NAME]
                set signal [pending_pin $driver $driver_port oport name]
            } elseif {[llength $pair]} {error "malformed physical pending register driver"}
            puts $f [join [list IN $role $name $port [pending_pin $atom $port iport type] \
                [pending_pin $atom $port iport literal_index] [pending_pin $atom $port iport is_logical_gnd] \
                [pending_pin $atom $port iport is_logical_vcc] [pending_pin $atom $port iport is_inverted] \
                $driver $driver_port $driver_name $signal] "\t"]
        }
    }
    exactly [lsort [dict keys $seen]] [lsort [dict keys $pairs]] "incomplete pending source physical scope"
    close $f
    unload_atom_netlist
}
if {[dict size $pending_source_uses]} {
    exactly [dict size $pending_source_uses] 6 "missing literal replicated input at a pending register"
    pending_cmp $output $svc $pending_source_pairs
}
project_close

if {$pending_mode in {wide-pending single-pending}} {
    source [file join [file dirname [info script]] wet-pending-reset.tcl]
    main $project $output $pending_family
}
