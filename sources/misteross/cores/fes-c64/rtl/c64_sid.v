// SPDX-License-Identifier: GPL-2.0-or-later
// MOS6581 / MOS8580 digital oscillators and ADSR with optional staged analog filtering.
// Direct fallback retains linear master volume. OSC3 and ENV3 are readable. Single-wave/TEST timing
// follows reSID, including hard sync, ring modulation and noise combinations.
// Analog hardware acceptance stays open.
// See c64_sid.COPYING and ../README.md for source provenance and scope.
module c64_sid #(parameter bit PREPARE_PHASE = 1'b0,
    parameter bit PREPARE_ENVELOPE = 1'b0,
    // Run the three voices' waveform stages as three-edge lookup/finish
    // sequences on SYS edges Phi+1..Phi+9 in reSID output order, through one
    // shared combined-wave table unit, instead of chaining them within the
    // Phi edge. The voice pipeline needs twelve SYS edges and no register
    // write on Phi+1..Phi+10. A CONTROL write finishes two edges later, and
    // the prepared phase sum needs one idle edge after that finish before
    // the next Phi. The motherboard samples writes at edge 27, so it enables
    // this mode only when every Phi gap is at least 31 edges. Audio captures
    // at Phi+10.
    parameter bit SEQUENCE_VOICES = 1'b0,
    parameter bit FILTER_AUDIO = 1'b0,
    // Opt-in exact reSID MOS6581 DAC/filter translation (c64_sid_audio) in
    // place of the default state-variable filter (c64_sid_svf).
    parameter bit RESID_FILTER = 1'b0) (
    input  wire               clk,
    // The die: 0 is the MOS6581 and 1 the MOS8580. It changes only in reset.
    input  wire               sid_8580,
    input  wire               phi,
    input  wire               reset,
    input  wire               cs,
    input  wire               we,
    input  wire [4:0]         addr,
    input  wire [7:0]         din,
    output wire [7:0]         dout,
    output reg  signed [15:0] sample
);
    wire [23:0] phase_now [0:2], phase_advanced [0:2], phase_feedback [0:2];
    wire [2:0] msb_rising, sync_enabled, sync_clear;
    wire [11:0] digital_wave [0:2], clocked_wave [0:2];
    wire [7:0] oscillator_read [0:2];
    wire [7:0] env [0:2];
    wire [7:0] env_read [0:2];
    reg [3:0] volume;
    reg [7:0] wave0, wave1, wave2;
    reg signed [18:0] mixed;
    reg signed [23:0] volume_mix;
    // Voice v requests its lookup on the edge where stage_pipe[3*v] is set
    // (Phi+1, Phi+4, Phi+7) and finishes two edges later.
    reg [9:0] stage_pipe = 10'd0;
    always @(posedge clk)
        stage_pipe <= reset ? 10'd0 : {stage_pipe[8:0], phi};
    // The edge on which every voice's output wave is final for this Phi.
    wire audio_phi = SEQUENCE_VOICES ? stage_pipe[9] : phi;
    // MOS8580 latches writes for the following SID clock. Apply the
    // previous write after its waveform/audio capture. On sequenced systems
    // phi+10 is the last capture, leaving the shared lookup free for CONTROL.
    wire write_strobe;
    wire [4:0] write_addr;
    wire [7:0] write_data;
    reg latched = 0;
    reg [4:0] latched_addr;
    reg [7:0] latched_data;
    always @(posedge clk) begin
        if (reset) latched <= 0;
        else begin
            if (phi) latched <= 0;
            if (cs && we) begin
                latched <= 1;
                latched_addr <= addr;
                latched_data <= din;
            end
        end
    end
    wire delayed_strobe;
    wire [4:0] delayed_addr;
    wire [7:0] delayed_data;
    generate if (SEQUENCE_VOICES) begin : sequenced_write
        reg dispatch = 0;
        reg [4:0] dispatch_addr;
        reg [7:0] dispatch_data;
        always @(posedge clk) begin
            if (reset) dispatch <= 0;
            else if (phi) begin
                dispatch <= latched;
                dispatch_addr <= latched_addr;
                dispatch_data <= latched_data;
            end
        end
        assign delayed_strobe = audio_phi && dispatch;
        assign delayed_addr = dispatch_addr;
        assign delayed_data = dispatch_data;
    end else begin : direct_write
        assign delayed_strobe = phi && latched;
        assign delayed_addr = latched_addr;
        assign delayed_data = latched_data;
    end endgenerate
    // The MOS6581 applies a write on the edge that delivers it.
    assign write_strobe = sid_8580 ? delayed_strobe : cs && we;
    assign write_addr = sid_8580 ? delayed_addr : addr;
    assign write_data = sid_8580 ? delayed_data : din;

    wire [2:0] lookup_request;
    wire [11:0] lookup_index [0:2];
    wire [2:0] lookup_ring_xor;
    wire [47:0] lookup_tables;
    generate if(SEQUENCE_VOICES) begin : shared_tables
        c64_sid_wave_tables tables(.clk(clk),.sid_8580(sid_8580),
            .phase_index(lookup_request[0] ? lookup_index[0] : lookup_request[1] ? lookup_index[1] : lookup_index[2]),
            .ring_xor(lookup_request[0] ? lookup_ring_xor[0] : lookup_request[1] ? lookup_ring_xor[1] : lookup_ring_xor[2]),
            .lookup_tables(lookup_tables));
    end else begin : no_tables
        assign lookup_tables=48'd0;
    end endgenerate
    genvar v;
    generate for(v=0;v<3;v=v+1) begin: envelopes
        localparam [4:0] BASE=5'(v*7);
        localparam integer SOURCE=(v+2)%3, SOURCE_SOURCE=(v+1)%3;
        // Suppress sync when its source is itself synced on the same edge.
        assign sync_clear[v]=sync_enabled[v] && msb_rising[SOURCE] &&
            !(sync_enabled[SOURCE] && msb_rising[SOURCE_SOURCE]);
        // Match the pinned reSID output loop: voice0 observes source2 before
        // feedback; voices1/2 observe the preceding voice after feedback.
        // CONTROL writes occur after every voice's Phi output stage.
        // Sequenced voices see the source's current phase: voice 0 runs
        // before voice 2's feedback and voices 1 and 2 after their source's.
        wire source_before_feedback=sync_clear[SOURCE] ? 1'b0 : phase_advanced[SOURCE][23];
        wire ring_source_msb=SEQUENCE_VOICES ? phase_now[SOURCE][23] :
            phi ? (v==0 ? source_before_feedback : phase_feedback[SOURCE][23]) : phase_now[SOURCE][23];
        wire write_source_msb=(phi && !SEQUENCE_VOICES) ? phase_feedback[SOURCE][23] : phase_now[SOURCE][23];
        wire [4:0] oscillator_addr=write_addr-BASE;
        wire control_write=write_addr==BASE+5'd4;
        wire ad_write=write_addr==BASE+5'd5;
        wire sr_write=write_addr==BASE+5'd6;
        c64_sid_oscillator #(.PREPARE_PHASE(PREPARE_PHASE),.SEQUENCED(SEQUENCE_VOICES)) oscillator (
            .clk(clk),.sid_8580(sid_8580),.reset(reset),.phi(phi),.stage(SEQUENCE_VOICES && stage_pipe[3*v]),
            .lookup_request(lookup_request[v]),.lookup_index(lookup_index[v]),
            .lookup_ring_xor(lookup_ring_xor[v]),.lookup_tables(lookup_tables),
            .we(write_strobe && oscillator_addr<=5'd4),
            .addr(oscillator_addr[2:0]),.din(write_data),
            .sync_clear(sync_clear[v]),.source_msb(ring_source_msb),.source_write_msb(write_source_msb),
            .phase_now(phase_now[v]),.phase_advanced(phase_advanced[v]),.phase_feedback(phase_feedback[v]),
            .msb_rising(msb_rising[v]),.sync_enabled(sync_enabled[v]),
            .waveform(digital_wave[v]),.clocked_waveform(clocked_wave[v]),.osc(oscillator_read[v])
        );
        c64_sid_envelope #(.PREPARE_STATE(PREPARE_ENVELOPE)) envelope (
            .clk(clk), .reset(reset), .phi(phi),
            .we(write_strobe && (control_write || ad_write || sr_write)),
            .addr(control_write ? 2'd0 : ad_write ? 2'd1 : 2'd2),
            .din(write_data), .level(env[v]), .env3(env_read[v])
        );
    end endgenerate
    assign dout=addr==5'h1c ? env_read[2] : addr==5'h1b ? oscillator_read[2] : 8'h00;

    generate if(FILTER_AUDIO) begin : filtered_audio
        reg pending=0;
        reg [11:0] captured_wave0,captured_wave1,captured_wave2;
        reg [10:0] cutoff=0, captured_cutoff;
        reg [7:0] routing=0,mode_volume=0,captured_routing,captured_mode;
        wire mos6581_done, mos6581_busy, mos8580_done, mos8580_busy;
        wire signed [31:0] mos6581_sample, mos8580_sample;
        // Each die keeps its own filter; the selected one drives the output.
        // The 8580 model keeps VICE's PCM scale. Four times that puts the same
        // tone 2.3 dB below c64_sid_svf, as measured on real chips (README).
        wire signed [31:0] wide_sample = sid_8580 ? mos8580_sample <<< 2 : mos6581_sample;
        /* verilator lint_off UNUSEDSIGNAL */ // observed by the benches
        wire done = sid_8580 ? mos8580_done : mos6581_done;
        wire busy = sid_8580 ? mos8580_busy : mos6581_busy;
        /* verilator lint_on UNUSEDSIGNAL */
        // Capture old controls and the post-Phi, pre-write waveform together.
        // Start one SYS edge later, when envelope levels include the Phi clock.
        always @(posedge clk) begin
            if(reset) begin
                pending<=0;cutoff<=0;routing<=0;mode_volume<=0;
                captured_wave0<=0;captured_wave1<=0;captured_wave2<=0;
                captured_cutoff<=0;captured_routing<=0;captured_mode<=0;
            end else begin
                pending<=audio_phi;
                if(audio_phi) begin
                    captured_wave0<=clocked_wave[0];captured_wave1<=clocked_wave[1];captured_wave2<=clocked_wave[2];
                    captured_cutoff<=cutoff;captured_routing<=routing;captured_mode<=mode_volume;
                end
                if(write_strobe) case(write_addr)
                    5'h15:cutoff[2:0]<=write_data[2:0];
                    5'h16:cutoff[10:3]<=write_data;
                    5'h17:routing<=write_data;
                    5'h18:mode_volume<=write_data;
                    default:;
                endcase
            end
        end
        c64_sid_8580_audio mos8580(.clk(clk),.reset(reset),.phi(phi),.voices_ready(pending),
            .wave0(captured_wave0),.wave1(captured_wave1),.wave2(captured_wave2),
            .env0(env[0]),.env1(env[1]),.env2(env[2]),
            .fc(cutoff),.res_filt(routing),.mode_vol(mode_volume),
            .done(mos8580_done),.busy(mos8580_busy),.sample(mos8580_sample));
        if(RESID_FILTER) begin : resid
        c64_sid_audio audio(.clk(clk),.reset(reset),.start(pending),
            .wave0(captured_wave0),.wave1(captured_wave1),.wave2(captured_wave2),
            .env0(env[0]),.env1(env[1]),.env2(env[2]),
            .fc(captured_cutoff),.res_filt(captured_routing),.mode_vol(captured_mode),
            .done(mos6581_done),.busy(mos6581_busy),.sample(mos6581_sample),.internal_sample(),
            .hp(),.bp(),.lp(),.bpx(),.bpc(),.lpx(),.lpc(),.external_low(),.external_high());
        end else begin : svf
        c64_sid_svf audio(.clk(clk),.reset(reset),.start(pending),
            .wave0(captured_wave0),.wave1(captured_wave1),.wave2(captured_wave2),
            .env0(env[0]),.env1(env[1]),.env2(env[2]),
            .fc(captured_cutoff),.res_filt(captured_routing),.mode_vol(captured_mode),
            .done(mos6581_done),.busy(mos6581_busy),.sample(mos6581_sample));
        end
        // External-filter transients are wide; saturate at the PCM boundary.
        always @* begin
            if(wide_sample>32'sd32767)sample=16'sh7fff;
            else if(wide_sample< -32'sd32768)sample=16'sh8000;
            else sample=wide_sample[15:0];
        end
    end else begin : direct_audio
    always @* begin
        wave0 = digital_wave[0][11:4];
        wave1 = digital_wave[1][11:4];
        wave2 = digital_wave[2][11:4];
        mixed = ($signed({1'b0,wave0})-19'sd128) * $signed({1'b0,env[0]}) +
                ($signed({1'b0,wave1})-19'sd128) * $signed({1'b0,env[1]}) +
                ($signed({1'b0,wave2})-19'sd128) * $signed({1'b0,env[2]});
        volume_mix = mixed * $signed({1'b0,volume});
    end

    always @(posedge clk) begin
        if (reset) begin
            volume <= 4'd0;
            sample <= 16'sd0;
        end else begin
            if(write_strobe && write_addr==5'h18) volume<=write_data[3:0];
            sample <= 16'(volume_mix >>> 6);
        end
    end
    end endgenerate
endmodule
