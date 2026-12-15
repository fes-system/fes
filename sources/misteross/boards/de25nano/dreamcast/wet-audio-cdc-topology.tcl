# Native discovery on a caller-authenticated fitted project copy.
load_package atoms
if {[llength $quartus(args)] != 2} {error "need project directory and new report directory"}
lassign $quartus(args) project out
set out [file normalize $out]
if {[file exists $out]} {error "output already exists"}
file mkdir $out
cd $project
set dir $out
proc ac_name {n} {get_node_info -name $n}
proc ac_row {args} {global ac_file; puts $ac_file [join $args \t]}
proc ac_exact {name} {
    set hits {}
    foreach_in_collection n [get_registers -nowarn $name] {
        if {[ac_name $n] eq $name} {lappend hits $n}
    }
    if {[llength $hits] != 1} {error "missing/ambiguous audio register $name"}
    lindex $hits 0
}
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
# Establish local names after the staged SDC's global commands.
set dir [file normalize $dir]
set ac_base {dreamcast_guest|guest_audio}
set ac_controls {{request request_meta request_sync} {acknowledge ack_meta ack_sync} {source_hold hold_meta hold_sync}}
set ac_local {pcm_current}
set ac_bundle {}
for {set bit 0} {$bit < 32} {incr bit} {
    lappend ac_bundle [format {held_sample[%d]} $bit] [format {pcm[%d]} $bit]
}
set ac_names [concat {*}$ac_controls $ac_local $ac_bundle]
set ac_file [open [file join $dir timing.tsv] {WRONLY CREAT EXCL}]
foreach leaf $ac_names {
    set name "$ac_base|$leaf"
    # pcm_current is an implementation guard, but need not itself be present as a FF.
    if {$leaf eq "pcm_current" && [catch {ac_exact $name} node]} {
        ac_row guard_register_absent $name
        continue
    }
    set node [ac_exact $name]
    set cell [get_node_info -cell $node]
    ac_row reg $name [get_cell_info -wysiwyg_type $cell]
    foreach_in_collection c [get_clocks -nowarn -of_objects $node] {
        ac_row clock $name [get_clock_info -name $c] [get_clock_info -period $c]
    }
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        set pin_name [ac_name $pin]
        ac_row pin $name $pin_name [get_pin_info -suffix $pin]
        foreach_in_collection driver [get_fanins $pin] {ac_row pin_root $name $pin_name [ac_name $driver]}
        foreach_in_collection driver [get_fanins -no_logic $pin] {ac_row pin_immediate $name $pin_name [ac_name $driver]}
    }
    foreach_in_collection peer [get_fanins $node] {ac_row root $name [ac_name $peer]}
    foreach_in_collection peer [get_fanouts $node] {ac_row load $name [ac_name $peer]}
    foreach_in_collection peer [get_fanouts -no_logic $node] {ac_row immediate $name [ac_name $peer]}
}
foreach trio $ac_controls {
    lassign $trio source meta sync
    set name "$ac_base|$meta"
    set loads {}
    foreach_in_collection peer [get_fanouts -no_logic [ac_exact $name]] {lappend loads [ac_name $peer]}
    ac_row meta_check $name "$ac_base|$sync" [lsort $loads]
}
close $ac_file
delete_timing_netlist
project_close

project_open golden_top -revision golden_top
read_atom_netlist -type cmp
proc ac_atom {a k} {get_atom_node_info -node $a -key $k}
proc ac_port {a p d k} {get_atom_port_info -node $a -port_id $p -type $d -key $k}
proc ac_dump {a} {
    set name [ac_atom $a NAME]
    set kind [ac_atom $a TYPE]
    ac_row atom $a $name $kind [ac_atom $a LOCATION]
    set have_mask 0
    set need_mask [expr {$name in {dreamcast_guest|guest_audio|i92 dreamcast_guest|guest_audio|source_take}}]
    if {$kind eq "FF"} {
        foreach k {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
            ac_row attr $a $k [ac_atom $a $k]
        }
    }
    set drivers {}
    foreach p [get_atom_iports -node $a] {
        set pair [ac_port $a $p iport fanin]
        set driver {}; set term {}
        if {[llength $pair] == 2} {
            lassign $pair da dp
            set driver [ac_atom $da NAME]
            set term [ac_port $da $dp oport name]
            lappend drivers $da
        } elseif {[llength $pair]} {error "malformed physical fanin"}
        ac_row input $a $p [ac_port $a $p iport type] [ac_port $a $p iport literal_index] \
            [ac_port $a $p iport is_logical_gnd] [ac_port $a $p iport is_logical_vcc] \
            [ac_port $a $p iport is_inverted] $pair $driver $term
    }
    foreach p [get_atom_oports -node $a] {
        set sinks [ac_port $a $p oport fanout]
        ac_row output $a $p [ac_port $a $p oport type] [ac_port $a $p oport name] [llength $sinks]
        if {$need_mask && [ac_port $a $p oport type] eq "COMBOUT"} {
            set mask [string trim [ac_port $a $p oport lutmask]]
            if {$have_mask || ![regexp -nocase {^(0x|64'h)?[0-9a-f]{1,16}$|^(64'b)?[01]{64}$} $mask]} {
                error "invalid fitted audio guard output mask: $name $mask"
            }
            ac_row lut_mask $a $name oport.lutmask $mask
            set have_mask 1
        }
        foreach pair $sinks {
            if {[llength $pair] != 2} {error "malformed physical fanout"}
            lassign $pair sa sp
            ac_row sink $a $p $sa $sp [ac_atom $sa NAME] [ac_atom $sa TYPE] [ac_port $sa $sp iport type]
        }
    }
    if {$need_mask && !$have_mask} {lappend ::ac_missing_masks $name}
    return $drivers
}
set ac_file [open [file join $dir physical.tsv] {WRONLY CREAT EXCL}]
set ac_wanted {}
foreach leaf $ac_names {dict set ac_wanted "$ac_base|$leaf" 1}
set ac_found {}
set ac_missing_masks {}
set ac_aux {}
foreach_in_collection atom [get_atom_nodes -matching "$ac_base|*"] {
    set name [ac_atom $atom NAME]
    if {![dict exists $ac_wanted $name]} {continue}
    if {[dict exists $ac_found $name]} {error "duplicate physical audio atom $name"}
    dict set ac_found $name $atom
    foreach driver [ac_dump $atom] {dict set ac_aux $driver 1}
}
foreach name [dict keys $ac_wanted] {
    if {$name ne "$ac_base|pcm_current" && ![dict exists $ac_found $name]} {error "missing physical audio atom $name"}
}
# Also show inputs to immediate audio guard/decode LUTs. Do not dump whole PLL trees.
foreach driver [dict keys $ac_aux] {
    if {[dict exists $ac_found [ac_atom $driver NAME]] || [ac_atom $driver TYPE] ne "LCELL_COMB"} {continue}
    ac_dump $driver
}
set mismatch {}
foreach trio $ac_controls {
    lassign $trio source meta sync
    set a [dict get $ac_found "$ac_base|$meta"]
    set b [dict get $ac_found "$ac_base|$sync"]
    set outs [get_atom_oports -node $a]
    if {[llength $outs] != 1} {error "unexpected meta output ports $meta"}
    set p [lindex $outs 0]
    set sinks [ac_port $a $p oport fanout]
    if {[ac_port $a $p oport type] ne "Q" || [llength $sinks] != 1} {
        lappend mismatch $meta
        continue
    }
    lassign [lindex $sinks 0] target ip
    if {$target ne $b || [ac_port $b $ip iport type] ne "D"} {lappend mismatch $meta; continue}
    ac_row meta_only_q_to_sync_d "$ac_base|$meta" "$ac_base|$sync"
}
close $ac_file
unload_atom_netlist
project_close
if {[llength $mismatch]} {error "unexpected exact physical meta FF load(s): $mismatch"}
if {[llength $ac_missing_masks]} {error "native atoms API lacks guard LUT mask: $ac_missing_masks"}
