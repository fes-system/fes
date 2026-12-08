# Wet wave CDC readout from a private fitted database; no SDC changes.
load_package sta
if {[llength $quartus(args)] != 3} { error "need fitted project, new output, literal endpoint inventory" }
lassign $quartus(args) project output inventory
set output [file normalize $output]
set inventory [file normalize $inventory]
if {[file exists $output] || [string first "[file normalize $project]/" "$output/"]==0} { error "output already exists or is within project" }
set expected_arcs {}
set f [open $inventory r]
try {
    while {[gets $f line] >= 0} {
        set row [split $line "\t"]
        if {[llength $row]!=5} {error "bad expected CDC arc row"}
        lappend expected_arcs $row
    }
} finally {close $f}
if {[llength $expected_arcs]!=70} {error "wrong expected arc count"}
set expected_corners {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist

proc names {coll} {
    set n {}
    foreach_in_collection item $coll { lappend n [get_node_info -name $item] }
    return [lsort $n]
}
proc endpoint {kind name} {
    if {$kind eq "reg"} {
        set coll [get_registers -nowarn $name]
    } else {
        set coll [get_pins -compatibility_mode -nocase -nowarn $name]
    }
    if {[names $coll] ne [list $name]} { error "missing or ambiguous exact $kind $name" }
    return $coll
}
set holistic {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set clock_roles(holly) [get_clocks $holistic]
set refport [get_ports CLOCK0_50]
if {[names $refport] ne {CLOCK0_50}} { error "wrong reference port" }
set clock_roles(ref50) [get_clocks -nowarn -of_objects $refport]
set cf [open [file join $output clocks.tsv] w]
puts $cf "role	clock	period_ns	waveform	master	targets"
foreach {role period} {holly 10.0 ref50 20.0} {
    set c $clock_roles($role)
    if {[get_collection_size $c] != 1 || abs([get_clock_info -period $c]-$period)>0.002} {
        error "unexpected $role clock collection or period"
    }
    set clock_names($role) [get_clock_info -name $c]
    puts $cf [join [list $role $clock_names($role) [get_clock_info -period $c] \
        [get_clock_info -waveform $c] [get_clock_info -master_clock $c] [names [get_clock_info -targets $c]]] "	"]
}
if {$clock_names(holly) ne $holistic || $clock_names(ref50) eq "DRAM_CLK"} { error "incorrect clock roles" }
close $cf
set pf [open [file join $output paths.tsv] w]
puts $pf "corner	kind	role	source	sink	from_clock	to_clock	slack_ns"
set corners [get_available_operating_conditions]
set models {}
set rr [open [file join $output reply-reports.tsv] w]
puts $rr "corner	kind	file"
set reply_src {dreamcast_guest|console|wave_service|bridge|reply_sync[0]}
set reply_base {dreamcast_guest|console|wave_service|bridge|reply_sync[1]}
set reply_duplicate "${reply_base}~DUPLICATE"
set reply_expected [lsort [list $reply_base $reply_duplicate]]
set sf [open [file join $output skew-reports.tsv] w]
puts $sf "corner\tfile"
set mr 0
foreach_in_collection corner $corners {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach arc $expected_arcs {
        lassign $arc role src sink fc tc
        set sc [endpoint reg $src]
        if {$role eq "bridge_control_release" && $src eq $reply_src && $sink eq $reply_base} {
            foreach kind {setup hold} {
                set paths [get_timing_paths -$kind -from $sc -npaths 256 -nworst 1]
                if {[get_collection_size $paths] != 2} {
                    error "$model $kind expected exactly two 7e80 replicated reply D destinations"
                }
                set seen {}
                foreach_in_collection path $paths {
                    set a [get_node_info -name [get_path_info -from $path]]
                    set b [get_node_info -name [get_path_info -to $path]]
                    # TimeQuest may print the register or literal D. Do not
                    # normalize arbitrary hierarchy, replica or pin suffixes.
                    if {$b eq "$reply_base|d"} { set b $reply_base }
                    if {$b eq "$reply_duplicate|d"} { set b $reply_duplicate }
                    set x [get_clock_info -name [get_path_info -from_clock $path]]
                    set y [get_clock_info -name [get_path_info -to_clock $path]]
                    set slack [get_path_info -slack $path]
                    if {$a ne $reply_src || $b ni $reply_expected || $x ne $clock_names(holly) ||
                        $y ne $clock_names(holly) || ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                        error "$model $kind unexpected reply replica path $a -> $b / $x -> $y ($slack)"
                    }
                    lappend seen $b
                    puts $pf [join [list $model $kind $role $a $b $x $y $slack] "	"]
                }
                if {[lsort $seen] ne $reply_expected} { error "$model $kind duplicate/incomplete reply replica set" }
                set name "reply-$mr-$kind.rpt"
                report_timing -$kind -from $sc -npaths 256 -nworst 1 -detail full_path -file [file join $output $name]
                puts $rr [join [list $model $kind $name] "	"]
            }
            continue
        }
        set dc [endpoint pin "$sink|d"]
        foreach kind {setup hold} {
            set paths [get_timing_paths -$kind -from $sc -to $dc -npaths 1]
            if {[get_collection_size $paths] != 1} { error "$model $kind missing path $src -> $sink" }
            foreach_in_collection path $paths {
                set a [get_node_info -name [get_path_info -from $path]]
                set b [get_node_info -name [get_path_info -to $path]]
                set x [get_clock_info -name [get_path_info -from_clock $path]]
                set y [get_clock_info -name [get_path_info -to_clock $path]]
                set slack [get_path_info -slack $path]
                puts $pf [join [list $model $kind $role $a $b $x $y $slack] "	"]
                if {$a ne $src || ($b ne $sink && $b ne "$sink|d") || $x ne $clock_names($fc) ||
                    $y ne $clock_names($tc) || ![regexp {^[+-]?[0-9]+(\.[0-9]+)?$} $slack] || $slack < 0} {
                    error "$model $kind invalid path identity/slack $a -> $b / $x -> $y ($slack)"
                }
            }
        }
    }
    set skew_file "skew-$mr.rpt"
    report_max_skew -detail summary -file [file join $output $skew_file]
    puts $sf [join [list $model $skew_file] "\t"]
    incr mr
}
close $sf
close $rr
close $pf
if {[lsort $models] ne [lsort $expected_corners]} { error "unexpected timing corner inventory" }
report_exceptions -file [file join $output exceptions.rpt]
report_sdc -ignored -file [file join $output ignored.rpt]
delete_timing_netlist
project_close
