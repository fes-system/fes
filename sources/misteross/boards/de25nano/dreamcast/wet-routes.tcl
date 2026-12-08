# Read the live wet route epoch bus from the fitted project.
# This collector neither changes constraints nor decides release eligibility.
load_package sta
if {[llength $quartus(args)] != 2} {error "need project and new output"}
lassign $quartus(args) project output
set output [file normalize $output]
if {[file exists $output]} {error "output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist

proc nodename {x} { return [get_node_info -name $x] }
proc graph {stream role reg} {
    foreach {key dir} {from get_fanins to get_fanouts} {
        foreach_in_collection n [$dir $reg] {
            puts $stream [join [list $role [nodename $reg] $key [nodename $n]] "\t"]
        }
    }
}
proc record_paths {stream model role kind paths cap} {
    set count [get_collection_size $paths]
    if {$count == 0 || $count >= $cap} {error "empty or truncated $role $kind paths at $model ($count / $cap)"}
    foreach_in_collection path $paths {
        puts $stream [join [list $model $role $kind \
            [nodename [get_path_info -from $path]] [nodename [get_path_info -to $path]] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] \
            [get_path_info -slack $path]] "\t"]
    }
}
set root {dreamcast_guest|console|aica|wet_audio.}
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set buses {wet_routes frame_routes accepted_routes}
set geom [open [file join $output register-cones.tsv] w]
set inv [open [file join $output register-inventory.tsv] w]
puts $geom "role\tregister\tdirection\tpeer"
puts $inv "role\tregister\tclocks"
foreach bus $buses {
    set before "$root$bus"
    set regs($bus) [get_registers -nowarn "$before*"]
    set size [get_collection_size $regs($bus)]
    if {$size != 144} {error "unexpected fitted $bus inventory: $size"}
    foreach_in_collection reg $regs($bus) {
        set name [nodename $reg]
        if {[string first $before $name] != 0} {error "unrelated register selected for $bus"}
        set names {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $reg] {
            lappend names [get_clock_info -name $c]
        }
        puts $inv [join [list $bus $name [lsort -unique $names]] "\t"]
        graph $geom $bus $reg
    }
}
close $geom
close $inv
set f [open [file join $output paths.tsv] w]
puts $f "corner\trole\tkind\tsource\tsink\tfrom_clock\tto_clock\tslack_ns"
set models {}
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach kind {setup hold} {
        foreach {role a b} {mmio_to_frame wet_routes frame_routes frame_to_accepted frame_routes accepted_routes} {
            record_paths $f $model $role $kind \
                [get_timing_paths -$kind -from $regs($a) -to $regs($b) -npaths 1024 -nworst 1] 1024
        }
    }
}
close $f
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected fitted corners"
}
delete_timing_netlist
project_close
