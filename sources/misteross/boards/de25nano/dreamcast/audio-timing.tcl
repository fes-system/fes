# In a private clone of the exact fitted project (no fitting or netlist write):
# quartus_sta -t audit.tcl PROJECT_DIRECTORY OUTPUT_DIRECTORY
load_package sta
if {[llength $quartus(args)] != 2} {error "need project directory and new output directory"}
lassign $quartus(args) project output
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
set output_clock dreamcast_i2s_bclk_output
proc names {coll} {
    set n {}
    foreach_in_collection node $coll {lappend n [get_node_info -name $node]}
    return [lsort $n]
}
proc endpoint {kind name} {
    switch $kind {
        reg {set coll [get_registers -nowarn $name]}
        pin {set coll [get_pins -compatibility_mode -nocase -nowarn $name]}
        port {set coll [get_ports $name]}
        default {error "unknown endpoint kind $kind"}
    }
    if {[names $coll] ne [list $name]} {error "missing/ambiguous $kind $name"}
    return $coll
}
proc exactly {actual expected message} {
    if {$actual ne $expected} {error "$message: got <$actual>, expected <$expected>"}
}
set lock [endpoint pin "$base|audio_clock|iopll_0|tennm_ph2_iopll|lock"]
set lock_regs [list "$base|lock_meta" "$base|lock_sync" [format {%s|lock_source[0]} $base] [format {%s|lock_source[1]} $base]]
set locks_tsv [open [file join $output lock-topology.tsv] w]
foreach r $lock_regs {
    set cp [endpoint pin "$r|clrn"]
    exactly [names [get_fanouts -no_logic -through $cp $lock]] [list $r] "raw lock is not sole exact direct clear through $r"
    puts $locks_tsv "raw_clear	$r|clrn"
}
exactly [names [get_fanouts $lock]] [lsort $lock_regs] "unexpected raw lock terminal (including port/data/enable/copy)"
foreach {first last} {{lock_source[0]} {lock_source[1]} lock_meta lock_sync} {
    set sr [endpoint reg "$base|$first"]
    set dp [endpoint pin "$base|$last|d"]
    exactly [names [get_fanouts $sr]] [list "$base|$last"] "first-stage fanout must be one receiver"
    exactly [names [get_fanouts -no_logic -through $dp $sr]] [list "$base|$last"] "first-stage recipient is not direct D"
    set downstream [names [get_fanouts [endpoint reg "$base|$last"]]]
    if {![llength $downstream]} {error "empty release fanout for $base|$last"}
    puts $locks_tsv [join [list local_release "$base|$first" "$base|$last|d" $downstream] "\t"]
}
close $locks_tsv

set clk_tsv [open [file join $output clocks.tsv] w]
foreach c [list $mclk $holly dreamcast_i2s_bclk $output_clock] {
    set clock [get_clocks $c]
    if {[get_collection_size $clock] != 1 || [get_clock_info -name $clock] ne $c} {error "missing exact clock $c"}
    set audio_period($c) [get_clock_info -period $clock]
    puts $clk_tsv [join [list $c $audio_period($c) [get_clock_info -waveform $clock] [get_clock_info -edges $clock]         [get_clock_info -master_clock $clock] [names [get_clock_info -targets $clock]]] "\t"]
}
close $clk_tsv
if {abs($audio_period($mclk)-81.380208333)>0.015 || abs($audio_period($holly)-10.0)>0.002} {error "wrong MCLK/Holly period"}
foreach c [list dreamcast_i2s_bclk $output_clock] {
    if {abs($audio_period($c)-4*$audio_period($mclk))>0.015} {error "wrong generated output clock period"}
}
exactly [names [get_clock_info -targets [get_clocks $output_clock]]] {HDMI_SCLK} "wrong forwarded clock target"

set corners [get_available_operating_conditions]
if {[get_collection_size $corners] != 4} {error "need all four operating corners"}
set trace [open [file join $output paths.tsv] w]
puts $trace "corner\trole\tkind\tsource\tsink\tfrom_clock\tto_clock\tslack"
proc positive_path {role kind src dst sn dn fc tc reportfile} {
    global model trace
    set paths [get_timing_paths -$kind -from $src -to $dst -npaths 1]
    if {[get_collection_size $paths] != 1} {error "$model missing $role $kind $sn -> $dn"}
    foreach_in_collection path $paths {
        set a [get_node_info -name [get_path_info -from $path]]
        set b [get_node_info -name [get_path_info -to $path]]
        set c [get_clock_info -name [get_path_info -from_clock $path]]
        set d [get_clock_info -name [get_path_info -to_clock $path]]
        set slack [get_path_info -slack $path]
        puts $trace [join [list $model $role $kind $a $b $c $d $slack] "\t"]
        if {$a ne $sn || ($b ne $dn && $b ne "$dn|d" && $b ne "$dn|clrn") || $c ne $fc || $d ne $tc} {
            error "$model unexpected $role $kind path identity: $a -> $b / $c -> $d"
        }
        if {![string is double -strict $slack] || ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
            error "$model negative/invalid $role $kind slack: $slack"
        }
    }
    if {$reportfile ne ""} {
        report_timing -$kind -from $src -to $dst -npaths 1 -detail full_path -file $reportfile
    }
}
set controls [list [list request request_meta $mclk $holly] [list acknowledge ack_meta $holly $mclk] [list source_hold hold_meta $holly $mclk]]
set bundles {}
for {set bit 0} {$bit < 32} {incr bit} {
    lappend bundles [list [format {held_sample[%d]} $bit] [format {pcm[%d]} $bit] $holly $mclk]
}
set cnum 0
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    incr cnum
    foreach pair [concat $controls $bundles] {
        lassign $pair a b fc tc
        set sn "$base|$a"; set dn "$base|$b"
        foreach kind {setup hold} {
            positive_path cdc $kind [endpoint reg $sn] [endpoint pin "$dn|d"] $sn $dn $fc $tc ""
        }
    }
    foreach {a b c} [list {lock_source[0]} {lock_source[1]} $holly lock_meta lock_sync $mclk \
                          request_meta request_sync $holly ack_meta ack_sync $mclk hold_meta hold_sync $mclk] {
        set sn "$base|$a"; set dn "$base|$b"
        foreach kind {setup hold} {
            positive_path release $kind [endpoint reg $sn] [endpoint pin "$dn|d"] $sn $dn $c $c ""
        }
    }
    foreach {flop port} {pin_i2s HDMI_I2S pin_lrclk HDMI_LRCLK} {
        set stage "$base|$flop"
        foreach kind {recovery removal} {
            positive_path local_reset $kind [endpoint reg "$base|lock_sync"] [endpoint pin "$stage|clrn"] \
                "$base|lock_sync" $stage $mclk $mclk [file join $output "$cnum-$flop-$kind.rpt"]
        }
        foreach kind {setup hold} {
            positive_path hdmi $kind [endpoint reg $stage] [endpoint port $port] $stage $port $mclk $output_clock \
                [file join $output "$cnum-$flop-$kind.rpt"]
        }
    }
    foreach r $lock_regs {
        foreach kind {recovery removal} {
            set remaining [get_timing_paths -$kind -through $lock -to [endpoint pin "$r|clrn"] -npaths 1]
            if {[get_collection_size $remaining] != 0} {error "$model raw $kind is not cut: $r"}
        }
    }
}
close $trace
report_exceptions -file [file join $output exceptions.rpt]
puts "AUDIO AUDIT RAW QUERIES COMPLETE; validate exception application and clock edges before admission"
delete_timing_netlist
project_close
