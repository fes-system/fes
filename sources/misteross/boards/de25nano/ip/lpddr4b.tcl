# SPDX-License-Identifier: GPL-3.0-or-later
#
# Creates the system with the DE25-Nano's FPGA-side LPDDR4 memory (LPDDR4B, 32 bits
# at 1066.667 MHz) from the IP of the installed Quartus.
#
#   qsys-script --quartus-project=none --cmd="set folder DIR; set system ramtest_b; set hz 100000000" --script=lpddr4b.tcl
#
# makes DIR/ramtest_b.qsys and its .ip files in DIR/ip. DIR is a full path. `hz` is
# the clock of the memory's data port.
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

# Start the system that is saved in `file`. It is saved and loaded at once, so that
# it names its components' files relative to its own folder.
proc start_system {file} {
    global folder
    if {[file exists $folder/$file]} { error "$folder/$file exists already" }
    create_system
    set_project_property DEVICE_FAMILY "Agilex 5"
    set_project_property DEVICE A5EB013BB23BE4SCS
    save_system $folder/$file
    load_system $folder/$file
}

# Tell each component what it learns from its neighbours (clock rates, the address
# width of a bridge), then save the system.
proc finish_system {} {
    sync_sysinfo_parameters
    save_system
}

proc load_checked {name type version} {
    if {[string compare [load_component $name] 1] != 0 ||
        [string compare [get_component_property CLASS_NAME] $type] != 0 ||
        [string compare [get_component_property VERSION] $version] != 0} {
        error "component $name is not $type $version"
    }
}

# Add one IP component. `inner` names the IP inside its .ip file. `settings` are
# the component's own; `block` and `inside` are those of a block inside it.
proc component {name file type version inner {settings {}} {block {}} {inside {}}} {
    global folder
    set file $folder/$file
    file mkdir [file dirname $file]
    add_component $name $file $type $inner $version
    load_checked $name $type $version
    foreach {key value} $settings { set_component_parameter_value $key $value }
    foreach {key value} $inside { set_component_sub_module_parameter_value $block $key $value }
    save_component
    load_checked $name $type $version
    foreach {key value} $settings {
        set got [get_component_parameter_value $key]
        if {![same $got $value]} { error "$name: $key is $got, not $value" }
    }
    foreach {key value} $inside {
        set got [get_component_sub_module_parameter_value $block $key]
        if {![same $got $value]} { error "$name: $block $key is $got, not $value" }
    }
}

proc connect {from to {settings {}}} {
    add_connection $from $to
    if {[lsearch -exact [get_connections] $from/$to] < 0} { error "no connection $from to $to" }
    foreach {key value} $settings {
        set_connection_parameter_value $from/$to $key $value
        set got [get_connection_parameter_value $from/$to $key]
        if {![same $got $value]} { error "$from to $to: $key is $got, not $value" }
    }
}

# Rows of: name outside, kind, direction, interface inside.
proc export {rows} {
    foreach {name kind direction inside} $rows {
        add_interface $name $kind $direction
        set_interface_property $name EXPORT_OF $inside
        if {[string compare [get_interface_property $name EXPORT_OF] $inside] != 0} {
            error "$name does not export $inside"
        }
    }
}

start_system $system.qsys

# ---- Clocks and reset ----------------------------------------------------------

# The clock of the memory's data port, and the 50 MHz clock of its control port.
foreach {name rate} [list fabric100 $hz control50 50000000] {
    component $name ip/$system/${system}_$name.ip altera_clock_bridge 19.2.0 $name [list EXPLICIT_CLOCK_RATE $rate]
}
component reset_in ip/EMIF_Qsys/EMIF_Qsys_reset_in.ip altera_reset_bridge 19.2.0 reset_in {ACTIVE_LOW_RESET 1}

# ---- Memory controller ---------------------------------------------------------

# Timing: a column-to-column delay of 16 ns, where the IP takes 7.5. The other four are
# three memory clocks. The IP would take 2.8125 ns, which it then rounds up to a fourth clock.
# A name in JEDEC_OVERRIDE_TABLE_PARAM_NAME without a value here would make that time 0.
component emif_lpddr4b ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0.ip emif_io96b_lpddr4 5.1.0 EMIF_Qsys_emif_ddr4a_0 {
    INSTANCE_ID                     1

    MEM_NUM_CHANNELS                1
    MEM_CHANNEL_DATA_DQ_WIDTH       32
    MEM_DIE_DENSITY_GBITS           4
    MEM_OPERATING_FREQ_MHZ_AUTOSET_EN false
    MEM_OPERATING_FREQ_MHZ          1066.667

    JEDEC_OVERRIDE_TABLE_PARAM_NAME {MEM_TCCD_NS MEM_TCMDCKE_NS MEM_TCKCKEH_NS MEM_TZQCKE_NS MEM_TESCKE_NS}
    MEM_TCCD_NS                     16.0
    MEM_TCMDCKE_NS                  2.81
    MEM_TCKCKEH_NS                  2.81
    MEM_TZQCKE_NS                   2.81
    MEM_TESCKE_NS                   2.81

    CTRL_DM_EN                      true
    CTRL_RD_DBI_EN                  true
    ADV_CAL_ENABLE_REQ              true
    ADV_CAL_ENABLE_WEQ              true

    PHY_REFCLK_ADVANCED_SELECT_EN   true
    PHY_REFCLK_FREQ_MHZ_AUTOSET_EN  false
    PHY_REFCLK_FREQ_MHZ             166.6667

    PHY_SWIZZLE_MAP {PIN_SWIZZLE_CH0_DQS0=0,1,6,7,2,4,5,3;PIN_SWIZZLE_CH0_DQS1=15,14,8,9,13,12,10,11;PIN_SWIZZLE_CH0_DQS2=18,17,21,19,20,16,22,23;PIN_SWIZZLE_CH0_DQS3=26,28,27,29,25,24,31,30;}
}

# ---- Connections ---------------------------------------------------------------

connect fabric100.out_clk emif_lpddr4b.s0_axi4_clock_in
connect fabric100.out_clk reset_in.clk
connect control50.out_clk emif_lpddr4b.s0_axi4lite_clock
connect reset_in.out_reset emif_lpddr4b.core_init_n

export {
    fabric100                       clock     sink     fabric100.in_clk
    control50                       clock     sink     control50.in_clk
    reset                           reset     sink     reset_in.in_reset
    emif_lpddr4b_ref_clk            clock     sink     emif_lpddr4b.ref_clk
    emif_lpddr4b_s0_axi4            axi4      subordinate emif_lpddr4b.s0_axi4
    emif_lpddr4b_s0_axi4_ctrl_ready reset     source   emif_lpddr4b.s0_axi4_ctrl_ready
    emif_lpddr4b_s0_axi4lite        axi4lite  subordinate emif_lpddr4b.s0_axi4lite
    emif_lpddr4b_s0_axi4lite_reset_n reset    sink     emif_lpddr4b.s0_axi4lite_reset_n
    emif_lpddr4b_mem                conduit   end      emif_lpddr4b.mem_0
    emif_lpddr4b_mem_ck             conduit   end      emif_lpddr4b.mem_ck_0
    emif_lpddr4b_mem_reset_n        conduit   end      emif_lpddr4b.mem_reset_n
    emif_lpddr4b_oct                conduit   end      emif_lpddr4b.oct_0
}
finish_system
puts "made $folder/$system.qsys"
