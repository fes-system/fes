# Exact physical witness for one fitted wave fabric-reset replica.
# quartus_sta -t this-file PRIVATE_PROJECT NEW_OR_EMPTY_REPORT_DIR
load_package sta
load_package atoms
if {[llength $quartus(args)] != 2} {error "need private fitted project and output directory"}
lassign $quartus(args) project out
if {![catch {file lstat $out state}] && $state(type) ne "directory"} {
    error "bad report directory"
}
set out [file normalize $out]
file mkdir $out
foreach item [glob -nocomplain -tails -directory $out * .*] {
    if {$item ni {. ..}} {error "report directory must be empty"}
}
set owner {dreamcast_guest|console|wave_service}
set stem "$owner|fab_rst"
set stage "$stem\[0\]"
set base "$stem\[1\]"
set copy "$base~DUPLICATE"
set members [list $stage $base $copy]
set fab {dreamcast_guest|fabric_reset|sync_regs[1]}
set wave {dreamcast_guest|wave_reset|sync_regs[1]}
set h {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set r {fes_video_inst|video_clock|iopll_0_refclk}
set related [list "$owner|bulk_writes|wlive1" "$owner|look|requests|wlive1" "$owner|look|results|rlive1"]

proc row {args} {
    global f
    foreach a $args {if {[regexp {[\t\r\n]} $a]} {error "unsafe report field"}}
    puts $f [join $args \t]
}
proc name {x} {get_node_info -name $x}
proc an {x} {get_atom_node_info -node $x -key NAME}
proc at {x} {get_atom_node_info -node $x -key TYPE}
proc pp {x i t k} {get_atom_port_info -node $x -port_id $i -type $t -key $k}
proc exact {kind needle} {
    if {$kind eq "reg"} {set objs [get_registers -nowarn $needle]
    } else {set objs [get_pins -compatibility_mode -nocase -nowarn $needle]}
    set matches {}
    foreach_in_collection x $objs {if {[name $x] eq $needle} {lappend matches $x}}
    if {[llength $matches] != 1} {error "missing or ambiguous exact $kind $needle"}
    return [lindex $matches 0]
}
proc family {actual expected} {
    if {[lsort $actual] ne [lsort $expected]} {error "changed fitted wave-reset inventory: $actual"}
}

cd $project
project_open golden_top -revision golden_top
set f [open [file join $out native.tsv] {WRONLY CREAT EXCL}]
read_atom_netlist -type cmp
set found {}
foreach_in_collection n [get_atom_nodes -matching "${stem}*"] {
    set reg [an $n]
    lappend found $reg
    row CMP $reg $n [at $n] [get_atom_node_info -node $n -key LOCATION]
    foreach i [get_atom_iports -node $n] {
        set pair [pp $n $i iport fanin]
        set x {}; set xo {}; set xn {}; set signal {}
        if {[llength $pair] == 2} {
            lassign $pair x xo
            set xn [an $x]
            set signal [pp $x $xo oport name]
        } elseif {[llength $pair]} {error "invalid physical pin fanin"}
        row CMPIN $reg $i [pp $n $i iport type] [pp $n $i iport literal_index] \
            [pp $n $i iport is_logical_gnd] [pp $n $i iport is_logical_vcc] \
            [pp $n $i iport is_inverted] $x $xo $xn $signal
    }
    foreach o [get_atom_oports -node $n] {
        set sinks [pp $n $o oport fanout]
        row QCNT $reg $o [pp $n $o oport type] [llength $sinks]
        foreach pair $sinks {
            if {[llength $pair] != 2} {error "invalid physical Q load"}
            lassign $pair x i
            row CMPQ $reg $o $x $i [an $x] [at $x] [pp $x $i iport type]
        }
    }
}
family $found $members
unload_atom_netlist

create_timing_netlist
read_sdc
update_timing_netlist
set found {}
set async_pins [get_pins -compatibility_mode -nocase -nowarn {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
if {![get_collection_size $async_pins]} {error "empty TimeQuest async pin inventory"}
foreach_in_collection reg [get_registers -nowarn "${stem}*"] {
    set n [name $reg]
    lappend found $n
    set cell [get_node_info -cell $reg]
    row TQ $n [get_cell_info -wysiwyg_type $cell]
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        row PIN $n [name $pin] [get_pin_info -suffix $pin]
        foreach_in_collection x [get_fanins $pin] {row ROOT $n [name $pin] [name $x]}
    }
    foreach_in_collection c [get_clocks -nowarn -of_objects $reg] {
        row CLOCK $n [get_clock_info -name $c] [get_clock_info -period $c]
    }
    foreach_in_collection x [get_fanins $reg] {row IN $n [name $x]}
    set sinks [get_fanouts $reg]
    row OUTCOUNT $n [get_collection_size $sinks]
    foreach_in_collection x $sinks {
        set clocks {}
        foreach_in_collection c [get_clocks -nowarn -of_objects $x] {lappend clocks [get_clock_info -name $c]}
        row OUT $n [name $x] [lsort -unique $clocks]
    }
    set async [get_fanouts -through $async_pins $reg]
    row ASYNC $n [get_collection_size $async]
    foreach_in_collection x $async {row ASYNC_TERM $n [name $x]}
}
family $found $members
close $f

set f [open [file join $out paths.tsv] {WRONLY CREAT EXCL}]
row corner kind source pin from_clock to_clock slack full_report
set arcs {}
foreach target [list $base $copy] {lappend arcs [list {setup hold} $stage "$target|d" $h $h]}
lappend arcs [list {recovery removal} $fab "$copy|clrn" $h $h]
lappend arcs [list {recovery removal} $wave "$copy|clrn" $r $h]
foreach sink $related {lappend arcs [list {setup hold} $copy "$sink|d" $h $r]}
set models {}
set i 0
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach arc $arcs {
        lassign $arc kinds source pin fc tc
        set src [exact reg $source]
        set dst [exact pin $pin]
        set target [string range $pin 0 [expr {[string last | $pin]-1}]]
        foreach kind $kinds {
            set paths [get_timing_paths -$kind -from $src -to $dst -npaths 1]
            if {[get_collection_size $paths] != 1} {error "missing $model $kind $source -> $pin"}
            foreach_in_collection path $paths {
                set a [name [get_path_info -from $path]]
                set b [name [get_path_info -to $path]]
                set x [get_clock_info -name [get_path_info -from_clock $path]]
                set y [get_clock_info -name [get_path_info -to_clock $path]]
                set slack [get_path_info -slack $path]
                if {$a ne $source || ($b ne $target && $b ne $pin) || $x ne $fc || $y ne $tc ||
                    ![regexp {^[+]?[0-9]+(\.[0-9]+)?$} $slack]} {
                    error "unexpected $model $kind path: $a -> $b / $x -> $y ($slack)"
                }
                set rpt [format {arc-%03d.rpt} $i]
                incr i
                report_timing -$kind -from $src -to $dst -npaths 1 -detail full_path -file [file join $out $rpt]
                row $model $kind $source $pin $x $y $slack $rpt
                flush $f
            }
        }
    }
}
family $models {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}
if {$i != 56} {error "wrong exact wave-reset arc count"}
close $f
delete_timing_netlist
project_close
