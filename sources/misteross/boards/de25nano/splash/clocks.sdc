# Regenerated IOPLL SDC owns the 50 MHz reference and 74.25 MHz pixel clocks.
# The pinned ADV7513 initializer toggles after 2501 reference edges, hence divide 5002.
set hdmi_config_clock [get_registers {fes_video_inst|hdmi_config|mI2C_CTRL_CLK}]
if {[get_collection_size $hdmi_config_clock] != 1} {error "DE25 splash I2C clock register changed"}
create_generated_clock -name adv7513_config -source [get_ports CLOCK0_50] -divide_by 5002 $hdmi_config_clock

# External open-drain SDA and ADV7513 interrupt inputs terminate at stage-0 D pins.
foreach {port head} {HDMI_I2C_SDA hdmi_sda_sync HDMI_TX_INT hdmi_int_sync} {
    set hdmi_input [get_ports $port]
    set hdmi_input_name [format {fes_video_inst|%s[0]|d} $head]
    set hdmi_input_head [get_pins -compatibility_mode -nocase -nowarn $hdmi_input_name]
    if {[get_collection_size $hdmi_input] != 1 || [get_collection_size $hdmi_input_head] != 1} {
        error "DE25 splash HDMI input synchronizer ingress changed: $port"
    }
    set_false_path -from $hdmi_input -to $hdmi_input_head
}

# Cut only asynchronous clear ingress into the configuration reset synchronizer.
set splash_aclr [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|aclr}]
set splash_clrn [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|config_reset|sync_regs*|clrn}]
set splash_clear_count [expr {[get_collection_size $splash_aclr] + [get_collection_size $splash_clrn]}]
post_message -type info "DE25 splash configuration reset clear pins: $splash_clear_count (expected 2)"
if {$splash_clear_count != 2} {error "DE25 splash requires exactly two configuration reset clear pins"}
if {[get_collection_size $splash_aclr] > 0} {set_false_path -to $splash_aclr}
if {[get_collection_size $splash_clrn] > 0} {set_false_path -to $splash_clrn}

# Cut only asynchronous clear ingress into the pixel-domain output reset release chain.
set hdmi_output_release [get_pins -compatibility_mode -nocase -nowarn {fes_video_inst|output_release[*]|aclr fes_video_inst|output_release[*]|clrn}]
if {[get_collection_size $hdmi_output_release] != 2} {error "DE25 splash requires two output-reset ingress pins"}
set_false_path -to $hdmi_output_release

# Analog Devices ADV7513 Rev. B AC Specifications: tVSU >= 1.8 ns, tVHLD >= 1.3 ns.
set hdmi_pixel_clock_source [get_pins {fes_video_inst|video_clock|iopll_0|tennm_ph2_iopll|out_clk[0]}]
if {[get_collection_size $hdmi_pixel_clock_source] != 1} {error "DE25 splash HDMI pixel clock source changed"}
create_generated_clock -name HDMI_TX_CLK -source $hdmi_pixel_clock_source \
    -master_clock {fes_video_inst|video_clock|iopll_0_outclk0} -divide_by 1 -invert [get_ports {HDMI_TX_CLK}]
set hdmi_video_ports [get_ports {HDMI_TX_D[*] HDMI_TX_DE HDMI_TX_HS HDMI_TX_VS}]
set_output_delay -clock HDMI_TX_CLK -max 1.800 $hdmi_video_ports
set_output_delay -clock HDMI_TX_CLK -min -1.300 $hdmi_video_ports
