# The regenerated IOPLL SDC owns the 50 MHz reference and 74.25 MHz pixel clocks.
# External open-drain SDA and ADV7513 interrupt inputs terminate at stage-0 D pins.
foreach {port head} {HDMI_I2C_SDA hdmi_sda_sync HDMI_TX_INT hdmi_int_sync} {
    set hdmi_input [get_ports $port]
    set hdmi_input_name [format {%s[0]|d} $head]
    set hdmi_input_head [get_pins -compatibility_mode -nocase -nowarn $hdmi_input_name]
    if {[get_collection_size $hdmi_input] != 1 || [get_collection_size $hdmi_input_head] != 1} {
        error "DE25 display HDMI input synchronizer ingress changed: $port"
    }
    set_false_path -from $hdmi_input -to $hdmi_input_head
}
# This only cuts asynchronous assertion into the two dedicated release chains.
set display_aclr [get_pins -compatibility_mode -nocase -nowarn {config_reset|sync_regs*|aclr pixel_reset|sync_regs*|aclr}]
set display_clrn [get_pins -compatibility_mode -nocase -nowarn {config_reset|sync_regs*|clrn pixel_reset|sync_regs*|clrn}]
set display_reset_pins [expr {[get_collection_size $display_aclr] + [get_collection_size $display_clrn]}]
if {$display_reset_pins != 4} {error "DE25 display requires exactly four reset synchronizer clear pins"}
if {[get_collection_size $display_aclr] > 0} {set_false_path -to $display_aclr}
if {[get_collection_size $display_clrn] > 0} {set_false_path -to $display_clrn}
post_message -type info "DE25 display reset ingress pins: $display_reset_pins (expected 4)"
# The vendor reference supplies no complete ADV7513 board flight-time/delay
# contract. Do not manufacture output delays or exempt the RGB/control ports.
# Unconstrained IO and transmitter/I2C timing remain explicit qualification gaps.
