# Query one proved framebuffer-writer capture/reset topology on a private fit.
if {[llength $quartus(args)] == 3 && [lindex $quartus(args) 2] eq "writer-capture"} {
    namespace eval ::pvr_writer {
        variable stem {dreamcast_guest|console|machine|renderer.framebuffer|write_address}
        variable reset {dreamcast_guest|fabric_reset|sync_regs[1]}
        variable bus {dreamcast_guest|fabric_pll|machine_pll_outclk1}
        variable models {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}
        variable f
    }
    proc ::pvr_writer::inventory {} {
        variable stem
        set targets {}
        for {set bit 9} {$bit <= 22} {incr bit} {
            set suffix {}
            set pin ena
            switch $bit {
                11 {set suffix ~DUPLICATE}
                13 {set suffix ~BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y17_N0_I18_dff; set pin d}
                22 {set suffix ~BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y17_N0_I40_dff; set pin d}
            }
            lappend targets [list $bit "${stem}\[$bit\]$suffix" $pin]
        }
        return $targets
    }
    proc ::pvr_writer::row {args} {
        variable f
        foreach field $args {if {[regexp {[\r\n\t]} $field]} {error "unsafe report field"}}
        puts $f [join $args \t]
    }
    proc ::pvr_writer::an {a key} {get_atom_node_info -node $a -key $key}
    proc ::pvr_writer::pp {a i side key} {get_atom_port_info -node $a -port_id $i -type $side -key $key}
    proc ::pvr_writer::name {n} {get_node_info -name $n}
    proc ::pvr_writer::optional {command} {
        if {[catch {uplevel 1 $command} value]} {return not-exposed}
        if {$value eq ""} {return none}
        return $value
    }
    proc ::pvr_writer::exact {inventory name} {
        if {![dict exists $inventory $name] || [llength [dict get $inventory $name]]!=1} {
            error "missing or ambiguous exact node $name"
        }
        return [lindex [dict get $inventory $name] 0]
    }
    proc ::pvr_writer::cmp {out targets} {
        variable f
        variable stem
        variable reset
        read_atom_netlist -type cmp
        set f [open [file join $out physical.tsv] {WRONLY CREAT EXCL}]
        fconfigure $f -buffering line
        # Exact cut, not a graph walk. In this fitted layout the first_address
        # bits are sequential source boundaries; port_done alternatives are
        # accepted semantic leaves of the independently checked EDA truth table.
        set machine {dreamcast_guest|console|machine|}
        set fb "${machine}renderer.framebuffer|"
        set names [list "$stem*" "${fb}first_address*" "${fb}i2000*" \
                        "${machine}pvr_display|i1969~0*" "${machine}renderer.port_done*" \
                        {dreamcast_guest|console|i433~0*} {dreamcast_guest|fabric_reset|sync_regs*}]
        set by_name {}
        foreach pattern $names {
            foreach_in_collection n [get_atom_nodes -matching $pattern] {
                set key [an $n NAME]
                if {![dict exists $by_name $key] || $n ni [dict get $by_name $key]} {
                    dict lappend by_name $key $n
                }
            }
        }
        set direct {}
        dict set direct [exact $by_name $reset] fabric-release
        foreach entry $targets {
            lassign $entry bit name suffix
            dict set direct [exact $by_name $name] "target-$bit"
            set base "${stem}\[$bit\]"
            if {$bit==11} {dict set direct [exact $by_name $base] "base-$bit"}
            if {$suffix eq "d"} {
                set carrier "$base~.comb"
                dict set direct [exact $by_name $carrier] "bypassed-$bit"
            }
            dict set direct [exact $by_name "${fb}first_address\[$bit\]"] "payload-source-$bit"
        }
        foreach name [list "${stem}\[28\]~0" "${fb}i2000" "${machine}pvr_display|i1969~0" \
                          "${machine}renderer.port_done" {dreamcast_guest|console|i433~0}] {
            set n [exact $by_name $name]
            if {[an $n TYPE] ne "LCELL_COMB"} {error "non-LUT writer capture cut $name"}
            dict set direct $n control-lut
        }
        if {[dict size $direct]!=37} {error "changed exact writer atom census"}
        dict for {n role} $direct {
            set nt [an $n TYPE]
            row ATOM $n [an $n NAME] $nt [an $n LOCATION] $role
            if {$nt eq "FF"} {
                foreach k {BOOL_FF_IS_BYPASSED BOOL_IS_LATCH BOOL_IS_TRANSPARENT BOOL_IS_TBFF ENUM_PHYS_MODE} {
                    row FFKEY $n $k [optional [list an $n $k]]
                }
            } elseif {$role ne "control-lut"} {error "non-FF in exact writer capture"}
            foreach i [get_atom_iports -node $n] {
                set t [pp $n $i iport type]
                set src [pp $n $i iport fanin]
                set a {}; set o {}; set sn {}; set sp {}
                if {[llength $src]==2} {
                    lassign $src a o
                    set sn [an $a NAME]
                    set sp [pp $a $o oport name]
                } elseif {[llength $src]} {error "unexpected fit driver port tuple"}
                row INPUT $n $i $t [optional [list pp $n $i iport literal_index]] $a $o $sn $sp \
                    [pp $n $i iport is_inverted] [pp $n $i iport is_logical_gnd] [pp $n $i iport is_logical_vcc]
            }
            foreach o [get_atom_oports -node $n] {
                set loads [pp $n $o oport fanout]
                row OUTPUT $n $o [pp $n $o oport type] [pp $n $o oport name] \
                    [optional [list pp $n $o oport lutmask]] [llength $loads]
                if {![regexp {^(target|base|bypassed)-} $role]} continue
                foreach pair $loads {
                    if {[llength $pair]!=2} {error "unexpected fit load port tuple"}
                    lassign $pair a i
                    row SINK $n $o $a $i [an $a NAME] [an $a TYPE] [pp $a $i iport type]
                }
            }
        }
        close $f
        unload_atom_netlist
    }
    proc ::pvr_writer::timing {out targets {manage_netlist true}} {
        variable f
        variable stem
        variable reset
        variable bus
        variable models
        if {$manage_netlist} {
            create_timing_netlist
            read_sdc
            update_timing_netlist
        }
        set f [open [file join $out endpoints.tsv] {WRONLY CREAT EXCL}]
        fconfigure $f -buffering line
        set by_name {}
        foreach pattern [list "$stem*" {dreamcast_guest|fabric_reset|sync_regs*}] {
            foreach_in_collection n [get_registers -nowarn $pattern] {dict lappend by_name [name $n] $n}
        }
        set src [exact $by_name $reset]
        set arcs {}
        foreach entry $targets {
            lassign $entry bit target suffix
            set dst [exact $by_name $target]
            set cell [get_node_info -cell $dst]
            row REGISTER $bit $target [get_cell_info -wysiwyg_type $cell] [get_cell_info -location $cell]
            set chosen {}
            foreach_in_collection clock [get_clocks -nowarn -of_objects $dst] {
                row CLOCK $bit $target [get_clock_info -name $clock] [get_clock_info -period $clock]
            }
            foreach_in_collection ip [get_cell_info -in_pins $cell] {
                set label [string tolower [get_pin_info -suffix $ip]]
                row PIN $bit $target [name $ip] $label
                if {$label ni {d ena sclr clrn aload sload asdata sclr1 prn}} continue
                foreach_in_collection a [get_fanins $ip] {row ROOT $bit $target [name $ip] [name $a]}
                foreach_in_collection a [get_fanins -no_logic $ip] {row IMMEDIATE $bit $target [name $ip] [name $a]}
                if {$label eq $suffix} {lappend chosen $ip}
            }
            if {[llength $chosen]!=1} {error "missing or ambiguous exact $suffix pin on $target"}
            set pin [lindex $chosen 0]
            lappend arcs [list $bit $target $pin]
        }
        close $f
        set f [open [file join $out directed.tsv] {WRONLY CREAT EXCL}]
        fconfigure $f -buffering line
        set corners {}
        set count 0
        set anomalies {}
        foreach_in_collection c [get_available_operating_conditions] {
            set_operating_conditions $c
            update_timing_netlist
            set m [get_operating_conditions_info -display_name $c]
            lappend corners $m
            foreach arc $arcs {
                lassign $arc bit target dst
                foreach kind {setup hold} {
                    set args [list -$kind -from $src -to $dst -npaths 1]
                    set paths [get_timing_paths {*}$args]
                    set n [get_collection_size $paths]
                    set rpt [format {writer-reset-arc-%03d.rpt} $count]
                    incr count
                    row COUNT $m $bit $target [name $dst] $kind $n $rpt
                    report_timing {*}$args -detail full_path -file [file join $out $rpt]
                    if {$n != 1} {lappend anomalies "$m/$bit/$kind: unproven";continue}
                    foreach_in_collection path $paths {
                        set a [name [get_path_info -from $path]]
                        set b [name [get_path_info -to $path]]
                        set x [get_clock_info -name [get_path_info -from_clock $path]]
                        set y [get_clock_info -name [get_path_info -to_clock $path]]
                        set slack [get_path_info -slack $path]
                        set mc {}
                        foreach field {setup_start_multicycle setup_end_multicycle hold_start_multicycle hold_end_multicycle} {
                            lappend mc [get_path_info -$field $path]
                        }
                        set reader [open [file join $out $rpt] r]
                        set report_text [read $reader]
                        close $reader
                        set exc {}
                        regexp {SDC Exception\s*;\s*([^;\r\n]+)} $report_text -> exc
                        set exc [string trim $exc]
                        set arrive {}; set needby {}
                        regexp {Data Arrival Time\s*;\s*([^;\r\n]+)} $report_text -> arrive
                        regexp {Data Required Time\s*;\s*([^;\r\n]+)} $report_text -> needby
                        row PATH $m $bit $kind $a $b [name $dst] $x $y $slack \
                            [get_path_info -launch_time $path] [get_path_info -latch_time $path] \
                            [string trim $arrive] [string trim $needby] $mc $exc $rpt
                        set ix 0
                        foreach_in_collection pt [get_path_info -arrival_points $path] {
                            set node [get_point_info -node $pt]
                            if {$node ne ""} {row POINT $rpt $ix [name $node] [get_point_info -type $pt]}
                            incr ix
                        }
                        if {$a ne $reset || ($b ne $target && $b ne [name $dst]) ||
                            $x ne $bus || $y ne $bus || $exc ne "No SDC Exception on Path" ||
                            ![regexp {^[+]?[0-9]+(\.[0-9]+)?$} $slack] ||
                            ![string is double -strict [string trim $arrive]] ||
                            ![string is double -strict [string trim $needby]]} {
                            lappend anomalies "$m/$bit/$kind: $a -> $b / $x / $y / $slack / $exc"
                        }
                    }
                }
            }
        }
        close $f
        if {[lsort $corners] ne [lsort $models] || $count!=112} {error "changed corner or path inventory"}
        if {[llength $anomalies]} {error "unproven directed writer reset timings: $anomalies"}
        if {$manage_netlist} {delete_timing_netlist}
    }
    proc ::pvr_writer::main {args} {
        if {[llength $args]!=2} {error "need exact fitted private project and new output directory"}
        lassign $args project out
        set project [file normalize $project]
        set out [file normalize $out]
        if {[file exists $out] || ![file isdirectory $project] ||
            [string first "${project}/" "${out}/"]==0} {error "bad private project or fresh output path"}
        file mkdir $out
        load_package sta
        load_package atoms
        cd $project
        project_open golden_top -revision golden_top
        set targets [inventory]
        cmp $out $targets
        timing $out $targets
        project_close
    }
    ::pvr_writer::main {*}[lrange $quartus(args) 0 1]
    return
}

# Evidence only, on a dedicated private copy of the exact fitted project.
load_package sta
if {[llength $quartus(args)] != 2} {error "need project and new output"}
lassign $quartus(args) project output
set base {dreamcast_guest|console|machine|pvr_display|soft_reset[1]}
set data {dreamcast_guest|console|machine|pvr_display|write_data[1]}
set holly {dreamcast_guest|fabric_pll|machine_pll_outclk1}
set replica "${base}~DUPLICATE"
set output [file normalize $output]
if {[file exists $output]} {error "output already exists"}
file mkdir $output
cd $project
project_open golden_top -revision golden_top
create_timing_netlist
read_sdc
update_timing_netlist
proc node {value} {return [get_node_info -name $value]}
proc emit {stream args} {puts $stream [join $args "\t"]}
proc exact_reg {name} {
    set hit {}
    foreach_in_collection r [get_registers -nowarn $name] {
        if {[node $r] eq $name} {lappend hit $r}
    }
    if {[llength $hit]!=1} {error "missing/ambiguous literal register $name"}
    return [lindex $hit 0]
}
set stream [open [file join $output proof.tsv] w]
set seen {}
foreach_in_collection r [get_registers -nowarn "${base}*"] {lappend seen [node $r]}
set regs_seen [lsort $seen]
if {$regs_seen ne [list $base] && $regs_seen ne [list $base $replica]} {error "unexpected wet reset replicas $seen"}
emit $stream inventory {*}$regs_seen
set h [get_clocks $holly]
if {[get_collection_size $h]!=1 || [get_clock_info -name $h] ne $holly ||
    abs([get_clock_info -period $h]-10.0)>0.002} {error "wrong Holly timing clock"}
emit $stream clock $holly [get_clock_info -period $h] [string trim [get_clock_info -waveform $h]]
set aps [get_pins -compatibility_mode -nocase {*|clrn *|prn *|aclr *|aset *|aload *|asdata}]
if {![get_collection_size $aps]} {error "empty physical async pin census"}
foreach name $regs_seen {
    set r [exact_reg $name]
    set regs($name) $r
    set d_pin [get_pins -compatibility_mode -nocase -nowarn "$name|d"]
    set pins {}
    foreach_in_collection dp $d_pin {lappend pins [node $dp]}
    if {$pins ne [list "$name|d"]} {error "missing/ambiguous physical D pin $name: $pins"}
    set d_pins($name) $d_pin
    set cell [get_node_info -cell $r]
    emit $stream cell $name [get_cell_info -wysiwyg_type $cell]
    set clocks {}
    foreach_in_collection c [get_clocks -nowarn -of_objects $r] {lappend clocks [get_clock_info -name $c]}
    if {$clocks ne [list $holly]} {error "unexpected reset register clock $name: $clocks"}
    foreach_in_collection pin [get_cell_info -in_pins $cell] {
        foreach_in_collection driver [get_fanins $pin] {
            emit $stream root $name [get_pin_info -suffix $pin] [node $driver]
        }
    }
    foreach_in_collection peer [get_fanins $r] {emit $stream from $name [node $peer]}
    foreach_in_collection peer [get_fanouts $r] {emit $stream to $name [node $peer]}
    set async [get_fanouts -through $aps $r]
    emit $stream async $name [get_collection_size $aps] [get_collection_size $async]
    foreach_in_collection peer $async {emit $stream async-load $name [node $peer]}
}
flush $stream
proc timing {stream corner role name kind args} {
    set paths [get_timing_paths -$kind {*}$args -npaths 1]
    if {[get_collection_size $paths]!=1} {error "missing $corner $role $name $kind"}
    foreach_in_collection path $paths {
        set points {}
        foreach_in_collection point [get_path_info -arrival_points $path] {
            set ref [get_point_info -node $point]
            if {$ref ne ""} {lappend points [node $ref]}
        }
        emit $stream path $corner $role $name $kind \
            [node [get_path_info -from $path]] [node [get_path_info -to $path]] \
            [get_clock_info -name [get_path_info -from_clock $path]] \
            [get_clock_info -name [get_path_info -to_clock $path]] \
            [get_path_info -slack $path] [join $points ";"]
    }
}
set src [exact_reg $data]
set models {}
foreach_in_collection corner [get_available_operating_conditions] {
    set_operating_conditions $corner
    update_timing_netlist
    set model [get_operating_conditions_info -display_name $corner]
    lappend models $model
    foreach name $regs_seen {
        set r $regs($name)
        foreach kind {setup hold} {
            timing $stream $model from $name $kind -from $r
            timing $stream $model to $name $kind -to $r
            timing $stream $model data $name $kind -from $src -to $d_pins($name)
        }
    }
    flush $stream
}
if {[lsort $models] ne [lsort {{Slow fix4 100C Model} {Slow fix4 0C Model} {Slow fix4a 0C Model} {Fast fix4 0C Model}}]} {
    error "unexpected fitted corner inventory"
}
close $stream
delete_timing_netlist
project_close
