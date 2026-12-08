# Diagnostic audio profile only. The serializer/PLL reset and external pins
# need their own qualification before this profile can export a package.
namespace eval dreamcast_audio_cdc {
    variable base {dreamcast_guest|guest_audio}
}
proc dreamcast_audio_cdc::node {kind name} {
    if {$kind eq "reg"} {
        set result [get_registers -nowarn $name]
    } else {
        set result [get_pins -compatibility_mode -nocase -nowarn $name]
    }
    if {[get_collection_size $result] != 1} {error "Dreamcast audio CDC endpoint changed: $name"}
    foreach_in_collection n $result {
        if {[get_node_info -name $n] ne $name} {error "Dreamcast audio CDC endpoint changed: $name"}
    }
    return $result
}
# LOCK is an asynchronous validity signal. Only the four asynchronous
# assertion pins of the two preserved release chains are exempt. The
# second stages' local D paths and all downstream uses remain timed.
proc dreamcast_audio_cdc::raw_lock_sinks {} {
    variable base
    set sinks {}
    foreach reg {{lock_source[0]} {lock_source[1]} lock_meta lock_sync} {
        node reg "$base|$reg"
        lappend sinks [node pin "$base|$reg|clrn"]
    }
    # The first stage D is tied high and may be absorbed into the primitive.
    # The second stages must retain their timed receiving D pins.
    foreach reg {{lock_source[1]} lock_sync} {node pin "$base|$reg|d"}
    return $sinks
}
proc dreamcast_audio_cdc::constrain {} {
    variable base
    # Resolve each same-bit stereo path and only the first D of each toggle
    # or registered hold chain. The second stage is still locally timed.
    set pairs {{request request_meta} {acknowledge ack_meta} {source_hold hold_meta}}
    for {set b 0} {$b < 32} {incr b} {
        lappend pairs [list [format {held_sample[%d]} $b] [format {pcm[%d]} $b]]
    }
    set raw_lock [node pin "$base|audio_clock|iopll_0|tennm_ph2_iopll|lock"]
    set lock_sinks [raw_lock_sinks]
    set endpoints {}
    foreach pair $pairs {
        lassign $pair src dst
        lappend endpoints [list [node reg "$base|$src"] [node reg "$base|$dst"] [node pin "$base|$dst|d"]]
    }
    foreach reg {request_sync ack_sync hold_sync} {node pin "$base|$reg|d"}
    set held [get_registers -nowarn [format {%s|held_sample[*]*} $base]]
    set pcm [get_registers -nowarn [format {%s|pcm[*]*} $base]]
    if {[get_collection_size $held] != 32 || [get_collection_size $pcm] != 32} {
        error "Dreamcast audio CDC stereo endpoint count changed"
    }
    foreach reg {request request_meta request_sync acknowledge ack_meta ack_sync source_hold hold_meta hold_sync} {
        set aliases [list "$base|$reg" "$base|${reg}~*"]
        if {[get_collection_size [get_registers -nowarn $aliases]] != 1} {
            error "Dreamcast audio CDC control endpoint count changed: $reg"
        }
    }
    # The bundle is held until the next round trip. Acknowledge takes two
    # MCLK registers before PCM can capture, so one 10 ns Holly period of
    # physical flight leaves settling margin without using a fictitious
    # same-edge relationship between the two PLLs.
    foreach pair $endpoints {
        lassign $pair launch capture capture_d
        set_max_delay 10.000 -from $launch -to $capture_d
        set_min_delay 0.000 -from $launch -to $capture_d
        # A D pin is valid for path delays, but the net query needs the
        # register collection to resolve its nets in Quartus Pro.
        set_net_delay -max 10.000 -from $launch -to $capture
        set_data_delay 10.000 -from $launch -to $capture_d
    }
    set_max_skew 10.000 -from $held -to $pcm
    foreach clrn $lock_sinks {
        set_false_path -through $raw_lock -to $clrn
    }
}
dreamcast_audio_cdc::constrain

# The ADV7513 samples both data and LRCLK on rising SCLK. Model the
# actual phase counter and forwarded output clock. Data and LRCLK are
# launched from negative-MCLK flops, so setup and hold stay timed.
set audio_bclk_name {dreamcast_guest|guest_audio|serializer|phase[1]}
set audio_bclk [dreamcast_audio_cdc::node reg $audio_bclk_name]
set audio_bclk_clk [dreamcast_audio_cdc::node pin "${audio_bclk_name}|clk"]
set audio_bclk_q [dreamcast_audio_cdc::node pin "${audio_bclk_name}|q"]
set audio_bclk_port [get_ports HDMI_SCLK]
if {[get_collection_size $audio_bclk_port] != 1} {error "Dreamcast audio SCLK pin changed"}
create_generated_clock -name dreamcast_i2s_bclk -source $audio_bclk_clk -edges {3 7 11} $audio_bclk
create_generated_clock -name dreamcast_i2s_bclk_output -master_clock dreamcast_i2s_bclk \
    -source $audio_bclk_q -divide_by 1 $audio_bclk_port
foreach audio_pin {HDMI_I2S HDMI_LRCLK} {
    set audio_port [get_ports $audio_pin]
    if {[get_collection_size $audio_port] != 1} {error "Dreamcast audio output pin changed: $audio_pin"}
    set_output_delay -clock dreamcast_i2s_bclk_output -max 2.000 $audio_port
    set_output_delay -clock dreamcast_i2s_bclk_output -min -2.000 $audio_port
}
