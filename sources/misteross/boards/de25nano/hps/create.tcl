# SPDX-License-Identifier: GPL-3.0-or-later
#
# Creates the DE25-Nano's Platform Designer systems from the IP of the installed
# Quartus: the processor (HPS) with its LPDDR4 memory, the peripherals, the JTAG
# masters, the top system that joins them, and the 100 MHz PLL.
#
# hps/build.py runs it with qsys-script in the folder of the golden_top project:
#   qsys-script --quartus-project=golden_top "--search-path=custom_ip/**/*,$" --script=fes_mailbox/create.tcl
# It needs golden_top.qsf there, and custom_ip/f2sdram_adapter for the adapter.
#
# Only settings that differ from the IP's own defaults are given. The commands of
# qsys-script print an error and carry on, so every step here is read back.
package require -exact qsys 26.3

# ---- Helpers ----------------------------------------------------------------

set project [pwd]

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
    global project folder
    create_system
    set_project_property DEVICE_FAMILY "Agilex 5"
    set_project_property DEVICE A5EB013BB23BE4SCS
    set folder $project/[file dirname $file]
    file mkdir $folder
    save_system $project/$file
    load_system $project/$file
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

# Give one clock or reset to many inputs.
proc fan_out {from inputs} { foreach to $inputs { connect $from $to } }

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

# Bus settings. All buses use synchronous resets.
set plain_bus    {qsys_mm.syncResets TRUE}
set handshake    {qsys_mm.syncResets TRUE qsys_mm.clockCrossingAdapter HANDSHAKE}
# Up to four pipeline stages, and a burst converter for each burst type.
set pipelined    {qsys_mm.syncResets TRUE qsys_mm.maxAdditionalLatency 4
                  qsys_mm.burstAdapterImplementation PER_BURST_TYPE_CONVERTER}

# Active-low resets, passed on as they come.
set board_reset  {ACTIVE_LOW_RESET 1 SYNCHRONOUS_EDGES none}
set clock_100mhz {EXPLICIT_CLOCK_RATE 100000000}

# ---- System clock: 50 MHz board clock in, 100 MHz out -------------------------

create_system
set folder $project
component pll ip/pll.ip altera_iopll 21.1.0 iopll_0 {
    gui_pll_type                     S10_Simple
    gui_reference_clock_frequency    50.0
    gui_reference_clock_frequency_ps 20000.0
    gui_pll_auto_reset               true
}

# ---- Processor and its memory -------------------------------------------------

# The 48 processor pins, in the order IOA_1..24, IOB_1..24.
set hps_pins {
    USB0:CLK      USB0:STP      USB0:DIR      USB0:DATA0    USB0:DATA1    USB0:NXT
    USB0:DATA2    USB0:DATA3    USB0:DATA4    USB0:DATA5    USB0:DATA6    USB0:DATA7
    EMAC0:TX_CLK  EMAC0:TX_CTL  EMAC0:RX_CLK  EMAC0:RX_CTL  EMAC0:TXD0    EMAC0:TXD1
    EMAC0:RXD0    EMAC0:RXD1    EMAC0:TXD2    EMAC0:TXD3    EMAC0:RXD2    EMAC0:RXD3
    SDMMC:DATA0   SDMMC:DATA1   SDMMC:CCLK    HCLK:HPS_OSC_CLK GPIO1:IO4  SDMMC:DATA2
    SDMMC:DATA3   SDMMC:CMD     NONE          NONE          GPIO1:IO10    NONE
    I2C1:SDA      I2C1:SCL      UART1:TX      UART1:RX      GPIO1:IO16    GPIO1:IO17
    NONE          NONE          NONE          NONE          MDIO0:MDIO    MDIO0:MDC
}

# In this order: the peripherals on those pins; the delay on two Ethernet pins;
# the main and peripheral PLLs, the four cores and their bus; the ports to the
# FPGA (one memory controller, 4 GB windows, interrupts in, no processor events).
set hps_settings [concat [list HPS_IO_Enable [join $hps_pins " "]] {
    USB0_PinMuxing  IO  USB0_Mode  default
    EMAC0_PinMuxing IO  EMAC0_Mode RGMII_with_MDIO
    SDMMC_PinMuxing IO  SDMMC_Mode 4-bit
    I2C1_PinMuxing  IO  I2C1_Mode  default
    UART1_PinMuxing IO  UART1_Mode No_flow_control

    IO_OUTPUT_DELAY12 21
    IO_INPUT_DELAY14  21

    MPLL_Override                1
    MPLL_C0_Override_mhz         800.0
    MPLL_C2_Override_mhz         533.33
    PPLL_Override                1
    PPLL_VCO_Override_mhz        3000.0
    PPLL_C0_Override_mhz         600.0
    PPLL_C1_Override_mhz         600.0
    PPLL_C2_Override_mhz         24.0
    PPLL_C3_Override_mhz         500.0
    MPU_clk_override             1
    MPU_clk_freq_override_mhz    533.33
    MPU_core01_freq_override_mhz 800.0
    MPU_core2_freq_override_mhz  800.0
    MPU_core3_freq_override_mhz  800.0
    NOC_clk_phy_div              1
    Pwr_mpu_l3_cache_size        2

    EMIF_AXI_Enable       1
    EMIF_Topology         1
    f2s_address_width     32
    f2sdram_address_width 32
    F2H_IRQ_Enable        1
    MPU_Events_Enable     0
}]

# LPDDR4 at 1333 MHz: one 32-bit channel, 4 Gbit dies, 1 GB in all. In this order:
# speed, size, data mask and read bus inversion; the reference clock, fixed by hand;
# the one timing that is not from the JEDEC table; the reference voltages, set by
# hand; and how the board swaps the data lines within each byte (spaces, not commas:
# qsys-script drops commas here). The IP works out the read latency (28 clocks) and
# the voltage register codes from these.
set lpddr4_settings {
    MEM_OPERATING_FREQ_MHZ         1333.333
    MEM_DIE_DENSITY_GBITS          4
    CTRL_DM_EN                     true
    CTRL_RD_DBI_EN                 true

    PHY_REFCLK_ADVANCED_SELECT_EN  true
    PHY_REFCLK_FREQ_MHZ_AUTOSET_EN false
    PHY_REFCLK_FREQ_MHZ            166.6666

    JEDEC_OVERRIDE_TABLE_PARAM_NAME MEM_TCCD_NS
    MEM_TCCD_NS                     8.0

    ANALOG_PARAM_DERIVATION_PARAM_NAME {MEM_VREF_DQ_X_VALUE MEM_VREF_CA_X_CA_VALUE MEM_VREF_CA_X_CA_RANGE}
    MEM_VREF_DQ_X_VALUE            28.0
    MEM_VREF_CA_X_CA_VALUE         23.2
    MEM_VREF_CA_X_CA_RANGE         1

    PHY_SWIZZLE_MAP {PIN_SWIZZLE_CH0_DQS0=5 4 0 7 1 6 2 3;PIN_SWIZZLE_CH0_DQS1=15 8 14 9 12 13 11 10;PIN_SWIZZLE_CH0_DQS2=18 22 19 20 21 23 16 17;PIN_SWIZZLE_CH0_DQS3=27 29 28 26 24 25 31 30;}
}

start_system hps_subsys/hps_subsys.qsys
component agilex_hps ip/hps_subsys/agilex_hps.ip \
    intel_agilex_5_soc 14.1.0 intel_agilex_5_soc_inst $hps_settings
# 256-bit path from the FPGA to the processor's memory.
component f2sdram_adapter ip/hps_subsys/f2sdram_adapter.ip \
    f2sdram_adapter 1.0 f2sdram_adapter_inst {DATA_WIDTH 256}
component emif_hps ip/qsys_top/emif_io96b_hps.ip \
    emif_io96b_hps 5.1.0 emif_io96b_hps {EMIF_PROTOCOL LPDDR4 EMIF_TOPOLOGY 1x32} \
    emif_0_lpddr4 $lpddr4_settings

connect emif_hps.io96b0_to_hps agilex_hps.io96b0_to_hps
connect f2sdram_adapter.axi4_man agilex_hps.f2sdram [concat baseAddress 0x0 $handshake]

export {
    h2f_reset                 reset     source   agilex_hps.h2f_reset
    hps2fpga_clk              clock     sink     agilex_hps.hps2fpga_axi_clock
    hps2fpga_rst              reset     sink     agilex_hps.hps2fpga_axi_reset
    hps2fpga                  axi4      master   agilex_hps.hps2fpga
    lwhps2fpga_clk            clock     sink     agilex_hps.lwhps2fpga_axi_clock
    lwhps2fpga_rst            reset     sink     agilex_hps.lwhps2fpga_axi_reset
    lwhps2fpga                axi4      master   agilex_hps.lwhps2fpga
    h2f_warm_reset_handshake  conduit   end      agilex_hps.h2f_warm_reset_handshake
    hps_io                    conduit   end      agilex_hps.hps_io
    f2h_irq0_in               interrupt receiver agilex_hps.fpga2hps_interrupt_irq0
    f2h_irq1_in               interrupt receiver agilex_hps.fpga2hps_interrupt_irq1
    f2sdram_clk               clock     sink     agilex_hps.f2sdram_axi_clock
    f2sdram_rst               reset     sink     agilex_hps.f2sdram_axi_reset
    fpga2hps_clk              clock     sink     agilex_hps.fpga2hps_clock
    fpga2hps_rst              reset     sink     agilex_hps.fpga2hps_reset
    fpga2hps                  ace5lite  slave    agilex_hps.fpga2hps
    f2sdram_adapter_clk       clock     sink     f2sdram_adapter.clock
    f2sdram_adapter_rst       reset     sink     f2sdram_adapter.reset
    f2sdram_adapter_axi4_sub  axi4      slave    f2sdram_adapter.axi4_sub
    emif_hps_emif_mem_0       conduit   end      emif_hps.mem_0
    emif_hps_emif_mem_ck_0    conduit   end      emif_hps.mem_ck_0
    emif_hps_emif_mem_reset_n conduit   end      emif_hps.mem_reset_n
    emif_hps_emif_oct_0       conduit   end      emif_hps.oct_0
    emif_hps_emif_ref_clk     clock     sink     emif_hps.ref_clk
}
finish_system

# ---- Peripherals ---------------------------------------------------------------

# Four inputs that raise an interrupt on a falling edge, for buttons and switches.
set falling_edge_inputs {
    width 4 direction Input
    captureEdge true edgeType FALLING bitClearingEdgeCapReg true
    generateIRQ true irqType EDGE
}
set periph_ip ip/peripheral_subsys

start_system peripheral_subsys/peripheral_subsys.qsys
component periph_clk $periph_ip/periph_clk.ip \
    altera_clock_bridge 19.2.0 altera_clock_bridge_inst $clock_100mhz
component periph_rst_in $periph_ip/periph_rst_in.ip \
    altera_reset_bridge 19.2.0 altera_reset_bridge_inst $board_reset
# The ID is 0xACD5CAFE, as a signed number.
component sysid $periph_ip/sysid.ip \
    altera_avalon_sysid_qsys 20.0.0 altera_avalon_sysid_qsys_inst {id -1395275010}
component button_pio $periph_ip/button_pio.ip \
    altera_avalon_pio 19.2.4 altera_avalon_pio_inst $falling_edge_inputs
component dipsw_pio $periph_ip/dipsw_pio.ip \
    altera_avalon_pio 19.2.4 altera_avalon_pio_inst $falling_edge_inputs
# Three LEDs, off after reset.
component led_pio $periph_ip/led_pio.ip \
    altera_avalon_pio 19.2.4 altera_avalon_pio_inst {width 3 direction InOut resetValue 7}
component pb_cpu_0 $periph_ip/pb_cpu_0.ip \
    altera_avalon_mm_bridge 20.1.0 altera_avalon_mm_bridge_inst {
        USE_AUTO_ADDRESS_WIDTH 1 ADDRESS_WIDTH 20 MAX_PENDING_RESPONSES 1
    }

fan_out periph_clk.out_clk {sysid.clk pb_cpu_0.clk led_pio.clk dipsw_pio.clk button_pio.clk}
fan_out periph_rst_in.out_reset {sysid.reset led_pio.reset dipsw_pio.reset button_pio.reset pb_cpu_0.reset}

# Addresses in the processor's lightweight bridge. The order of these lines numbers
# the slaves in the generated bus logic; another order makes different HDL.
foreach {slave base} {
    sysid.control_slave 0x10000
    led_pio.s1          0x10080
    dipsw_pio.s1        0x10070
    button_pio.s1       0x10060
} { connect pb_cpu_0.m0 $slave [concat baseAddress $base $plain_bus] }

export {
    clk                            clock     sink   periph_clk.in_clk
    reset                          reset     sink   periph_rst_in.in_reset
    pb_cpu_0_s0                    avalon    slave  pb_cpu_0.s0
    button_pio_external_connection conduit   end    button_pio.external_connection
    button_pio_irq                 interrupt sender button_pio.irq
    dipsw_pio_external_connection  conduit   end    dipsw_pio.external_connection
    dipsw_pio_irq                  interrupt sender dipsw_pio.irq
    led_pio_external_connection    conduit   end    led_pio.external_connection
}
finish_system

# ---- JTAG masters: one for the FPGA's side, two for the processor's memory -------

set jtag_ip ip/jtag_subsys

start_system jtag_subsys/jtag_subsys.qsys
component jtag_clk $jtag_ip/jtag_clk.ip \
    altera_clock_bridge 19.2.0 altera_clock_bridge_inst $clock_100mhz
component jtag_rst_in $jtag_ip/jtag_rst_in.ip \
    altera_reset_bridge 19.2.0 altera_reset_bridge_inst $board_reset
foreach master {hps_f2sdram fpga_m hps_m} {
    component $master $jtag_ip/$master.ip \
        altera_jtag_avalon_master 19.1 altera_jtag_avalon_master_inst
    connect jtag_clk.out_clk $master.clk
    connect jtag_rst_in.out_reset $master.clk_reset
}
export {
    clk                clock  sink   jtag_clk.in_clk
    reset              reset  sink   jtag_rst_in.in_reset
    fpga_m_master      avalon master fpga_m.master
    hps_f2sdram_master avalon master hps_f2sdram.master
    hps_m_master       avalon master hps_m.master
}
finish_system

# ---- Top system ------------------------------------------------------------------

start_system qsys_top.qsys
component clk_100 ip/qsys_top/clk_100.ip \
    altera_clock_bridge 19.2.0 altera_clock_bridge_inst $clock_100mhz
component rst_in ip/qsys_top/rst_in.ip \
    altera_reset_bridge 19.2.0 altera_reset_bridge_inst $board_reset
component user_rst_clkgate_0 ip/qsys_top/user_rst_clkgate_0.ip \
    intel_user_rst_clkgate 1.0.1 intel_user_rst_clkgate_inst
# 256 KB of memory in the FPGA, 128 bits wide, with an AXI port.
component ocm ip/qsys_top/ocm.ip intel_onchip_memory 2.0.0 intel_onchip_memory_inst {
    interfaceType 1 dataWidth 128 memorySize 262144 idWidth 10 singleClockOperation true
}
# Keeps a JTAG master's accesses coherent with the processor's caches.
set translator ace5lite_cache_coherency_translator_0
component $translator ip/qsys_top/qsys_top_$translator.ip \
    altera_ace5lite_cache_coherency_translator 2.1.7 $translator {
        DATA_WIDTH 256 AXM_ID_WIDTH 5 AXS_ID_WIDTH 5
    }
# The three systems made above.
reload_ip_catalog
add_instance subsys_hps hps_subsys
add_instance subsys_periph peripheral_subsys
add_instance subsys_debug jtag_subsys
# Lets a 32-bit JTAG master reach the 8 GB window of the memory path.
component ext_hps_f2sdram_master ip/qsys_top/ext_hps_f2sdram_master.ip \
    altera_address_span_extender 19.2.1 altera_address_span_extender_inst {
        MASTER_ADDRESS_WIDTH 33 SLAVE_ADDRESS_WIDTH 30 ENABLE_SLAVE_PORT false
    }

fan_out clk_100.out_clk [list ocm.clk1 $translator.clk ext_hps_f2sdram_master.clock \
    subsys_hps.hps2fpga_clk subsys_hps.lwhps2fpga_clk subsys_hps.fpga2hps_clk \
    subsys_hps.f2sdram_clk subsys_hps.f2sdram_adapter_clk subsys_periph.clk subsys_debug.clk]
fan_out rst_in.out_reset [list ocm.reset1 $translator.reset ext_hps_f2sdram_master.reset \
    subsys_hps.hps2fpga_rst subsys_hps.lwhps2fpga_rst subsys_hps.fpga2hps_rst \
    subsys_hps.f2sdram_rst subsys_hps.f2sdram_adapter_rst subsys_periph.reset subsys_debug.reset]

# From the processor.
connect subsys_hps.lwhps2fpga subsys_periph.pb_cpu_0_s0 [concat baseAddress 0x0 $pipelined]
connect subsys_hps.hps2fpga ocm.axi_s1 [concat baseAddress 0x0 $pipelined]
# From JTAG: to the memory in the FPGA, and to the processor's memory in two ways.
connect subsys_debug.fpga_m_master ocm.axi_s1 [concat baseAddress 0x40000 $pipelined]
connect subsys_debug.hps_m_master $translator.s_axi [concat baseAddress 0x0 $handshake]
connect $translator.m_ace5lite subsys_hps.fpga2hps [concat baseAddress 0x0 $handshake]
connect subsys_debug.hps_f2sdram_master ext_hps_f2sdram_master.windowed_slave [concat baseAddress 0x0 $pipelined]
connect ext_hps_f2sdram_master.expanded_master subsys_hps.f2sdram_adapter_axi4_sub [concat baseAddress 0x0 $pipelined]
# Interrupts to the processor.
connect subsys_hps.f2h_irq0_in subsys_periph.dipsw_pio_irq {irqNumber 0}
connect subsys_hps.f2h_irq0_in subsys_periph.button_pio_irq {irqNumber 1}

export {
    clk_100                        clock     sink     clk_100.in_clk
    reset                          reset     sink     rst_in.in_reset
    ninit_done                     conduit   end      user_rst_clkgate_0.ninit_done
    h2f_reset                      reset     source   subsys_hps.h2f_reset
    h2f_warm_reset_handshake       conduit   end      subsys_hps.h2f_warm_reset_handshake
    hps_io                         conduit   end      subsys_hps.hps_io
    f2h_irq1_in                    interrupt receiver subsys_hps.f2h_irq1_in
    emif_hps_emif_mem_0            conduit   end      subsys_hps.emif_hps_emif_mem_0
    emif_hps_emif_mem_ck_0         conduit   end      subsys_hps.emif_hps_emif_mem_ck_0
    emif_hps_emif_mem_reset_n      conduit   end      subsys_hps.emif_hps_emif_mem_reset_n
    emif_hps_emif_oct_0            conduit   end      subsys_hps.emif_hps_emif_oct_0
    emif_hps_emif_ref_clk_0        clock     sink     subsys_hps.emif_hps_emif_ref_clk
    button_pio_external_connection conduit   end      subsys_periph.button_pio_external_connection
    dipsw_pio_external_connection  conduit   end      subsys_periph.dipsw_pio_external_connection
    led_pio_external_connection    conduit   end      subsys_periph.led_pio_external_connection
}
finish_system
