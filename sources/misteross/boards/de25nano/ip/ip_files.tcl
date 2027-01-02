# SPDX-License-Identifier: GPL-3.0-or-later
#
# Creates single IP files for the DE25-Nano from the IP of the installed Quartus.
#
#   qsys-script --quartus-project=none --cmd="set folder DIR; set files {sys_pll av_pll}" --script=ip_files.tcl
#
# `folder` is a full path. `files` names what to make, each as folder/NAME.ip:
#   sys_pll               50 MHz in, 74.25 MHz out: the pixel clock of 720p60
#   sys_pll_1080p         50 MHz in, 148.5 MHz out (0 ps fabric + 6019 ps DDR pad clock)
#   av_pll                50 MHz in, 12.288 MHz out: the audio clock
#   agilex_reset_release  tells the design that configuration has finished
#   reset_release         the same, from the older IP of the first DE25 builds
#
# Only settings that differ from the IP's own defaults are given. The commands of
# qsys-script print an error and carry on, so every step here is read back.
package require -exact qsys 26.3

# Values as Platform Designer reads them back: true is 1, 100000000 is 100000000.0,
# and a list may come back with commas.
proc same {a b} {
    set a [split [string map {, " " true 1 false 0} $a]]
    set b [split [string map {, " " true 1 false 0} $b]]
    if {[llength $a] != [llength $b]} { return 0 }
    foreach x $a y $b {
        if {[string compare $x $y] == 0} { continue }
        if {![string is double -strict $x] || ![string is double -strict $y] || $x != $y} { return 0 }
    }
    return 1
}

proc load_checked {name type version} {
    if {[string compare [load_component $name] 1] != 0 ||
        [string compare [get_component_property CLASS_NAME] $type] != 0 ||
        [string compare [get_component_property VERSION] $version] != 0} {
        error "component $name is not $type $version"
    }
}

# Make folder/NAME.ip with one IP. `inner` names the IP inside the file. `results`
# are values that the IP works out itself and that must come out as given.
proc ip_file {name type version inner {settings {}} {results {}}} {
    global folder
    set file $folder/$name.ip
    if {[file exists $file]} { error "$file exists already" }
    create_system
    set_project_property DEVICE_FAMILY "Agilex 5"
    set_project_property DEVICE A5EB013BB23BE4SCS
    add_component $name $file $type $inner $version
    load_checked $name $type $version
    foreach {key value} $settings { set_component_parameter_value $key $value }
    save_component
    load_checked $name $type $version
    foreach {key value} [concat $settings $results] {
        set got [get_component_parameter_value $key]
        if {![same $got $value]} { error "$name: $key is $got, not $value" }
    }
    if {![file exists $file]} { error "$file was not written" }
}

# A PLL on the 50 MHz board clock with one output, given in MHz, and its lock signal.
# The IP keeps each frequency also as a period in picoseconds and doesn't match the two.
proc board_pll {name mhz} {
    ip_file $name altera_iopll 21.1.0 iopll_0 [list \
        gui_reference_clock_frequency    50.0 \
        gui_reference_clock_frequency_ps 20000.0 \
        gui_output_clock_frequency0      $mhz \
        gui_output_clock_frequency_ps0   [format %.3f [expr {1000000.0 / $mhz}]]] {gui_number_of_clocks 1 gui_use_locked true}
}

proc board_pll_1080p {name phase_ps} {
    set ps [format %.3f [expr {1000000.0 / 148.5}]]
    ip_file $name altera_iopll 21.1.0 iopll_0 [list \
        gui_reference_clock_frequency    50.0 \
        gui_reference_clock_frequency_ps 20000.0 \
        gui_number_of_clocks             2 \
        gui_output_clock_frequency0      148.5 \
        gui_output_clock_frequency_ps0   $ps \
        gui_output_clock_frequency1      148.5 \
        gui_output_clock_frequency_ps1   $ps \
        gui_phase_shift1                 [format %.1f $phase_ps]] {gui_use_locked true}
}

foreach name $files {
    switch -exact -- $name {
        sys_pll              { board_pll sys_pll 74.25 }
        sys_pll_1080p        { board_pll_1080p sys_pll_1080p 6019.0 }
        av_pll               { board_pll av_pll 12.288 }
        agilex_reset_release { ip_file $name intel_user_rst_clkgate 1.0.1 intel_user_rst_clkgate_0 }
        reset_release        { ip_file $name altera_s10_user_rst_clkgate 19.4.9 s10_user_rst_clkgate_0 }
        default              { error "no IP file named $name" }
    }
    puts "made $folder/$name.ip"
}
