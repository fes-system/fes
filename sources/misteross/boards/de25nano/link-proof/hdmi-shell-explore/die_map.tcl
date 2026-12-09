# Read-only post-fit atom die map & static-shell bounding-box extractor.
set project_dir  [lindex $quartus(args) 0]
set project_name [lindex $quartus(args) 1]
set revision     [lindex $quartus(args) 2]
set out_json     [lindex $quartus(args) 3]

cd $project_dir
project_open -preserve_revision_order -revision $revision $project_name
load_package atoms
read_atom_netlist

set buckets [dict create]
set io_locs [dict create]
set kinds   [dict create]
set lab_cols  [dict create]
set lab_ys    [dict create]
set m20k_cols [dict create]
set m20k_ys   [dict create]
set dsp_cols  [dict create]
set dsp_ys    [dict create]
set all_x0 999999
set all_x1 -1
set all_y0 999999
set all_y1 -1

foreach_in_collection node [get_atom_nodes] {
    set loc ""
    if {[catch {set loc [get_atom_node_info -node $node -key LOCATION]}] || $loc eq ""} { continue }
    if {![regexp {^([A-Z0-9]+)_X(\d+)_Y(\d+)} $loc -> kind x y]} { continue }
    set xi [expr {int($x)}]
    set yi [expr {int($y)}]
    dict incr kinds $kind
    if {$xi < $all_x0} { set all_x0 $xi }
    if {$xi > $all_x1} { set all_x1 $xi }
    if {$yi < $all_y0} { set all_y0 $yi }
    if {$yi > $all_y1} { set all_y1 $yi }

    if {$kind eq "LABCELL" || $kind eq "MLABCELL" || $kind eq "FF" || $kind eq "LAB" || $kind eq "MLAB"} {
        dict set lab_cols $xi 1
        dict set lab_ys   $yi 1
    } elseif {$kind eq "M20K"} {
        dict set m20k_cols $xi 1
        dict set m20k_ys   $yi 1
    } elseif {$kind eq "DSP" || $kind eq "MPDSP"} {
        dict set dsp_cols $xi 1
        dict set dsp_ys   $yi 1
    }

    set name ""
    catch {set name [get_atom_node_info -node $node -key NAME]}
    set grp ""
    if {[string match "slot_inst*" $name]} {
        set grp "SLOT_INST"
    } elseif {[string match "pr_bus_inst*" $name]} {
        set grp "PR_BUS"
    } elseif {[string match "*fes_pr_control*" $name]} {
        set grp "PR_CONTROL"
    } elseif {[string match "HDMI_TX*" $name] || [string match "*hdmi_config*" $name] || [string match "*fes_video_inst*" $name]} {
        set grp "HDMI_VIDEO"
    } elseif {[string match "*fes_scanout*" $name]} {
        set grp "SCANOUT_SUBSYS"
    } elseif {[string match "soc_inst|subsys_hps*" $name]} {
        set grp "HPS_EMIF"
    } elseif {[string match "soc_inst|mm_interconnect_*" $name]} {
        set grp "MM_INTERCONNECT"
    } elseif {[string match "pll_inst*" $name]} {
        set grp "SYS_PLL"
    } elseif {[string match "LPDDR*" $name]} {
        set grp "LPDDR_PINS"
    } elseif {[string match "CLOCK*" $name]} {
        set grp "CLOCK_PINS"
    } elseif {[string match "*rst_controller*" $name] || [string match "fes_top_reset*" $name]} {
        set grp "RESETS"
    } elseif {[string match "auto_fab*" $name]} {
        set grp "AUTO_FAB"
    } else {
        set grp "OTHER_STATIC"
    }

    if {![dict exists $buckets $grp]} {
        dict set buckets $grp [list $xi $xi $yi $yi 1 [list $kind]]
    } else {
        lassign [dict get $buckets $grp] x0 x1 y0 y1 cnt klist
        if {$xi < $x0} { set x0 $xi }
        if {$xi > $x1} { set x1 $xi }
        if {$yi < $y0} { set y0 $yi }
        if {$yi > $y1} { set y1 $yi }
        if {[lsearch -exact $klist $kind] < 0} { lappend klist $kind }
        dict set buckets $grp [list $x0 $x1 $y0 $y1 [expr {$cnt + 1}] $klist]
    }
}

set fh [open $out_json w]
puts $fh "{"
puts $fh [format {  "die_bounds": {"x0": %d, "x1": %d, "y0": %d, "y1": %d},} $all_x0 $all_x1 $all_y0 $all_y1]
puts $fh [format {  "observed_lab_cols": [%s],} [join [lsort -integer [dict keys $lab_cols]] ", "]]
puts $fh [format {  "observed_lab_ys": [%s],} [join [lsort -integer [dict keys $lab_ys]] ", "]]
puts $fh [format {  "observed_m20k_cols": [%s],} [join [lsort -integer [dict keys $m20k_cols]] ", "]]
puts $fh [format {  "observed_m20k_ys": [%s],} [join [lsort -integer [dict keys $m20k_ys]] ", "]]
puts $fh [format {  "observed_dsp_cols": [%s],} [join [lsort -integer [dict keys $dsp_cols]] ", "]]
puts $fh [format {  "observed_dsp_ys": [%s],} [join [lsort -integer [dict keys $dsp_ys]] ", "]]

puts $fh "  \"kinds\": \{"
set kkeys [lsort [dict keys $kinds]]
for {set i 0} {$i < [llength $kkeys]} {incr i} {
    set k [lindex $kkeys $i]
    set comma [expr {$i + 1 < [llength $kkeys] ? "," : ""}]
    puts $fh [format {    "%s": %d%s} $k [dict get $kinds $k] $comma]
}
puts $fh "  \},"

puts $fh "  \"groups\": \{"
set gkeys [lsort [dict keys $buckets]]
for {set i 0} {$i < [llength $gkeys]} {incr i} {
    set g [lindex $gkeys $i]
    lassign [dict get $buckets $g] x0 x1 y0 y1 cnt klist
    set comma [expr {$i + 1 < [llength $gkeys] ? "," : ""}]
    set kjson ""
    for {set j 0} {$j < [llength $klist]} {incr j} {
        if {$j > 0} { append kjson ", " }
        append kjson "\"[lindex $klist $j]\""
    }
    puts $fh [format {    "%s": {"x0": %d, "x1": %d, "y0": %d, "y1": %d, "nodes": %d, "kinds": [%s]}%s} $g $x0 $x1 $y0 $y1 $cnt $kjson $comma]
}
puts $fh "  \}"
puts $fh "}"
close $fh
project_close
