# Vendor regenerated PLLs own the 50/74.25/100 MHz clocks. The exact pinned
# initializer toggles after 2501 reference edges, hence divide5002.
set hdmi_config_clock [get_registers {fes_video_inst|hdmi_config|mI2C_CTRL_CLK}]
if {[get_collection_size $hdmi_config_clock] != 1} {error "DE25 scanout I2C clock register changed"}
create_generated_clock -name adv7513_config -source [get_ports CLOCK0_50] -divide_by 5002 $hdmi_config_clock
# The two external inputs terminate only at their first 50 MHz synchronizer
# stages. Keep stage0->stage1 and all controller/reset fanout timed.
foreach {port head} {HDMI_I2C_SDA hdmi_sda_sync HDMI_TX_INT hdmi_int_sync} {
    set hdmi_input [get_ports $port]
    set hdmi_input_name [format {fes_video_inst|%s[0]|d} $head]
    set hdmi_input_head [get_pins -compatibility_mode -nocase -nowarn $hdmi_input_name]
    if {[get_collection_size $hdmi_input] != 1 || [get_collection_size $hdmi_input_head] != 1} {
        error "DE25 HDMI input synchronizer ingress changed: $port"
    }
    set_false_path -from $hdmi_input -to $hdmi_input_head
}
# Configuration release, PLL-lock monitoring, visibility CDC and output gate.
# Loss of pixel lock does not reset either live PD crossing or the endpoint's
# outstanding accounting. Qsys emits the two domain reset synchronizers as
# top-level reset controllers; the reset-bridge modules themselves are
# pass-through cells. The retained pixel-domain data protocol has no separate reset chain.
set scanout_aclr [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|aclr soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|aclr soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|aclr soc_inst|rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|aclr soc_inst|rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|aclr}]
set scanout_clrn [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|clrn soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|clrn soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|clrn soc_inst|rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[0]|clrn soc_inst|rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|clrn}]
set scanout_clear_count [expr {[get_collection_size $scanout_aclr] + [get_collection_size $scanout_clrn]}]
post_message -type info "DE25 scanout configuration/reset-bridge clear pins: $scanout_clear_count (expected 6)"
if {$scanout_clear_count != 6} {error "DE25 scanout requires exactly six configuration/reset-bridge clear pins"}
if {[get_collection_size $scanout_aclr] > 0} {set_false_path -to $scanout_aclr}
if {[get_collection_size $scanout_clrn] > 0} {set_false_path -to $scanout_clrn}
# The retained pixel-domain data/visibility protocol has no asynchronous
# reset on visible_sync or video_active. Reject an accidental reintroduction.
set scanout_visible_clear [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|visible_sync*|aclr fes_video_inst|visible_sync*|clrn fes_video_inst|video_active|aclr fes_video_inst|video_active|clrn}]
if {[get_collection_size $scanout_visible_clear] != 0} {error "DE25 MENU retained visibility must not have asynchronous clear pins"}
# A monotonic 100 MHz fault level crosses through its dedicated two-flop chain.
# Cut only asynchronous ingress to stage0 D. Stage0->1 and fanout stay timed.
if {[info exists fes_de25_standard_endpoint]} {
    set scanout_fault_source [get_registers "${fes_de25_standard_endpoint}|display_clock_fault"]
    set scanout_fault_head [get_pins -compatibility_mode -nocase "${fes_de25_standard_endpoint}|display|memory|clock_fault_meta|d"]
} else {
    set scanout_fault_source [get_registers {fes_video_inst|fault}]
    set scanout_fault_head [get_pins -compatibility_mode -nocase {soc_inst|subsys_periph|fes_scanout|fes_scanout|clock_fault_meta|d}]
}
if {[get_collection_size $scanout_fault_source] != 1 || [get_collection_size $scanout_fault_head] != 1} {error "DE25 scanout fault synchronizer ingress changed"}
set_false_path -from $scanout_fault_source -to $scanout_fault_head
post_message -type info "DE25 scanout fault CDC ingress: one source and one stage0 D pin"
# The registered system-domain visibility request crosses into the
# pixel-clock HDMI gate. Cut only its path to the first synchronizer D input;
# the next stage and line-boundary gate remain timed in the pixel domain.
set scanout_visible_source [get_registers {fes_video_inst|visible_request}]
set scanout_visible_head [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|visible_sync[0]|d}]
if {[get_collection_size $scanout_visible_source] != 1 || [get_collection_size $scanout_visible_head] != 1} {error "DE25 scanout visibility synchronizer ingress changed"}
set_false_path -from $scanout_visible_source -to $scanout_visible_head
post_message -type info "DE25 scanout visibility CDC ingress: one source and one stage0 D pin"
# HDMI configuration uses CLOCK0_50; the 100 MHz system PLL uses CLOCK2_50.
# These are independent sources. Only the registered readiness level enters
# stage0 asynchronously; stage0->1 and all system-domain consumers stay timed.
set scanout_ready_source [get_registers {fes_video_inst|hdmi_ready_source}]
set scanout_ready_head [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|hdmi_ready_sync[0]|d}]
if {[get_collection_size $scanout_ready_source] != 1 || [get_collection_size $scanout_ready_head] != 1} {error "DE25 scanout HDMI-ready synchronizer ingress changed"}
set_false_path -from $scanout_ready_source -to $scanout_ready_head
post_message -type info "DE25 scanout HDMI-ready CDC ingress: one source and one stage0 D pin"
# No clock groups or FIFO pointer cuts: mm_ccb owns its CDC constraints.
# External HDMI/I2C delay and electrical contracts remain unqualified.

# Retained fault/visibility protocol. Each source is one register and
# only stage0 D is asynchronous ingress. No interstage or consumer path is cut.
foreach {name source head} {
    system_ack {fes_video_inst|system_ack} system_ack_sync
    pixel_ack {fes_video_inst|pixel_ack} pixel_ack_sync
    pixel_active {fes_video_inst|video_active} pixel_active_sync
    system_epoch {fes_video_inst|epoch} system_epoch_sync
    monitor_ready {fes_video_inst|monitor_ready_source} monitor_ready_sync
    visible_allow {fes_video_inst|visible_allow} allow_sync
    pixel_epoch {fes_video_inst|epoch} pixel_epoch_sync
    pixel_qualified {fes_video_inst|config_reset|sync_regs[1]} qualified_sync
} {
    set retained_source [get_registers $source]
    set retained_head [get_pins -compatibility_mode -nocase -nowarn [format {fes_video_inst|%s[0]|d} $head]]
    if {[get_collection_size $retained_source] != 1 || [get_collection_size $retained_head] != 1} {
        error "DE25 MENU retained crossing source/stage0 D changed: $name"
    }
    set_false_path -from $retained_source -to $retained_head
    post_message -type info "DE25 MENU retained CDC ingress: $name one source and one stage0 D pin"
}

# Analog Devices ADV7513 Rev. B datasheet, AC Specifications, p. 3:
# setup tVSU >= 1.8 ns and hold tVHLD >= 1.3 ns. No board trace delay is
# documented, so the pin budget assumes zero external flight time.
# Bind the forwarded clock to the actual PLL output, not an implicitly
# selected intermediate counter clock at CLOCK0_50. Forward inverted (180 deg)
# so the receiver samples near the center of the 13.468 ns 74.25 MHz eye.
set hdmi_pixel_clock_source [get_pins {fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll|out_clk[0]}]
if {[get_collection_size $hdmi_pixel_clock_source] != 1} {error "DE25 HDMI pixel clock source changed"}
create_generated_clock -name HDMI_TX_CLK -source $hdmi_pixel_clock_source \
    -master_clock {fes_video_inst|video_clock|iopll_0_outclk0} -divide_by 1 -invert [get_ports {HDMI_TX_CLK}]
set hdmi_video_ports [get_ports {HDMI_TX_D[*] HDMI_TX_DE HDMI_TX_HS HDMI_TX_VS}]
set_output_delay -clock HDMI_TX_CLK -max 1.800 $hdmi_video_ports
set_output_delay -clock HDMI_TX_CLK -min -1.300 $hdmi_video_ports

# Raw qualification enters only this two-register output-reset release chain.
# Its pixel-clocked Q drives the output resets; those recovery/removal paths
# and the chain's stage-to-stage data path remain timed.
set hdmi_output_release [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|output_release[*]|aclr fes_video_inst|output_release[*]|clrn}]
if {[get_collection_size $hdmi_output_release] != 2} {error "DE25 HDMI requires two output-reset ingress pins"}
set_false_path -to $hdmi_output_release
