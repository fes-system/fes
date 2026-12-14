# SPDX-License-Identifier: GPL-3.0-or-later
# fes.mister-shell 1.2: one timing analysis of the compiled design with a
# retuned core PLL at another of its settings. build.py time_settings runs it
# in the project directory with FES_CORE_PLL_SETTING naming the setting, which
# mister-shell-clocks.sdc reads, and FES_SETTING_TIMING the file it writes:
# one line per clock and check kind, its worst slack over every corner,
# and beside it each corner's minimum pulse width report and its failing
# clocks' worst paths. Setting 0 is the start, as the compile timed it.
project_open golden_top
create_timing_netlist
read_sdc
update_timing_netlist
report_clocks -file "$::env(FES_SETTING_TIMING).clocks"
set out [open $::env(FES_SETTING_TIMING) w]
puts $out "FES-TIMING-SETTING $::env(FES_CORE_PLL_SETTING)"
set worst [dict create]
set corners 0
foreach corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    foreach {kind option} {setup -setup hold -hold recovery -recovery removal -removal} {
        foreach_in_collection clock [get_clocks *] {
            set name [get_clock_info -name $clock]
            set paths [get_timing_paths $option -to_clock $clock -npaths 1]
            foreach_in_collection path $paths {
                set slack [get_path_info -slack $path]
                set key [list $kind $name]
                if {![dict exists $worst $key] || $slack < [dict get $worst $key]} {dict set worst $key $slack}
            }
        }
    }
    incr corners
    report_min_pulse_width -nworst 1 -file "$::env(FES_SETTING_TIMING).pulse$corners"
    # Each failing clock's worst paths, for the build log.
    set report "$::env(FES_SETTING_TIMING).paths$corners"
    close [open $report w]
    foreach {kind option} {setup -setup hold -hold recovery -recovery removal -removal} {
        foreach_in_collection clock [get_clocks *] {
            set paths [get_timing_paths $option -to_clock $clock -npaths 1]
            if {[get_collection_size $paths] == 0} continue
            foreach_in_collection path $paths {set slack [get_path_info -slack $path]}
            if {$slack >= 0} continue
            report_timing $option -to_clock $clock -npaths 8 -detail summary -append -file $report
        }
    }
}
dict for {key slack} $worst {
    puts $out "FES-TIMING [lindex $key 0] [string map {{ } _} [lindex $key 1]] $slack"
}
puts $out "FES-TIMING-CORNERS $corners"
puts $out "FES-TIMING-DONE"
close $out
delete_timing_netlist
project_close
