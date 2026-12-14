// AICA boot-time common registers in the 100 MHz G2 clock domain.
// The caller arbitrates G2 and ARM accesses before presenting a transaction.
module fes_aica_boot_io (
    input  logic        clk,
    input  logic        reset,
    input  logic        valid,
    input  logic        arm,
    input  logic        write,
    input  logic [14:0] offset,
    input  logic [1:0]  byte_enable,
    input  logic [15:0] wdata,
    output logic        selected,
    output logic [15:0] rdata,
    output logic        arm_reset,
    output logic        arm_fiq,
    output logic        main_irq,
    output logic        sample_tick,
    output logic [15:0] audio_control
);
    logic [26:0] phase;
    wire sample_edge = phase >= 27'd99_955_900;
    always_ff @(posedge clk) begin
        if (reset) phase <= 0;
        else phase <= sample_edge ? phase - 27'd99_955_900 : phase + 27'd44_100;
    end

    logic [15:0] reset_video, reset_video_next;
    logic [15:0] master, master_next;
    assign sample_tick = !reset && sample_edge;
    assign audio_control = master;
    logic [2:0][10:0] timer, timer_next;
    logic [2:0][6:0] prescale, prescale_next;
    logic [10:0] sc_enable, sc_enable_next, mc_enable, mc_enable_next;
    logic [10:0] sc_pending, sc_pending_next, mc_pending, mc_pending_next;
    logic [2:0][7:0] levels, levels_next;
    logic [2:0] input_level, input_level_next, latched_level, latched_level_next;
    logic arm_reset_next, arm_fiq_next, input_pending, input_pending_next;
    logic update_sc, release_arm, accept_fiq;
    logic [10:0] events, active;
    logic [2:0] source;
    wire [15:0] lanes = {{8{byte_enable[1]}}, {8{byte_enable[0]}}};
    wire [15:0] data = wdata & lanes;
    wire [12:0] word = offset[14:2];
    wire commit = valid && write && !reset && offset[1:0] == 0;
    assign main_irq = |(mc_pending & mc_enable);

    always_comb begin
        selected = offset[1:0] == 0;
        rdata = 0;
        case ({word, 2'b0})
            15'h2800: rdata = master;
            15'h2890: rdata = {5'b0, timer[0]};
            15'h2894: rdata = {5'b0, timer[1]};
            15'h2898: rdata = {5'b0, timer[2]};
            15'h289c: rdata = {5'b0, sc_enable};
            15'h28a0: rdata = {5'b0, sc_pending};
            15'h28a4, 15'h28bc: ;
            15'h28a8: rdata = {8'b0, levels[0]};
            15'h28ac: rdata = {8'b0, levels[1]};
            15'h28b0: rdata = {8'b0, levels[2]};
            15'h28b4: rdata = {5'b0, mc_enable};
            15'h28b8: rdata = {5'b0, mc_pending};
            15'h2c00: rdata = reset_video;
            15'h2d00: begin selected = selected && arm; rdata = {13'b0, latched_level}; end
            15'h2d04: selected = selected && arm;
            default: selected = 0;
        endcase
    end

    always_comb begin
        reset_video_next = reset_video;
        master_next = master;
        timer_next = timer;
        prescale_next = prescale;
        sc_enable_next = sc_enable;
        mc_enable_next = mc_enable;
        sc_pending_next = sc_pending;
        mc_pending_next = mc_pending;
        levels_next = levels;
        arm_reset_next = arm_reset;
        arm_fiq_next = arm_fiq;
        input_pending_next = input_pending;
        input_level_next = input_level;
        latched_level_next = latched_level;
        release_arm = 0;
        accept_fiq = 0;
        update_sc = sample_edge;
        if (commit) begin
            case ({word, 2'b0})
                15'h2800: master_next = (master & ~lanes) | (data & 16'h830f);
                15'h289c: begin
                    sc_enable_next = (sc_enable & ~lanes[10:0]) | data[10:0];
                    update_sc = 1;
                end
                15'h28a0: if (data[5]) begin sc_pending_next[5] = 1; update_sc = 1; end
                15'h28a4: begin sc_pending_next = sc_pending & ~data[10:0]; update_sc = 1; end
                15'h28a8: if (byte_enable[0]) levels_next[0] = data[7:0];
                15'h28ac: if (byte_enable[0]) levels_next[1] = data[7:0];
                15'h28b0: if (byte_enable[0]) levels_next[2] = data[7:0];
                15'h28b4: mc_enable_next = (mc_enable & ~lanes[10:0]) | data[10:0];
                15'h28b8: mc_pending_next[5] = mc_pending[5] || data[5];
                15'h28bc: mc_pending_next = mc_pending & ~data[10:0];
                15'h2c00: begin
                    reset_video_next = (reset_video & ~lanes) | (data & 16'hff01);
                    if (byte_enable[0]) begin
                        release_arm = arm_reset && !data[0];
                        arm_reset_next = data[0];
                    end
                end
                15'h2d04: accept_fiq = arm && data[0];
                default: ;
            endcase
        end
        events = 0;
        events[10] = sample_edge;
        for (int i = 0; i < 3; i++) begin
            if (commit && word == 13'h0a24 + 13'(i)) begin
                timer_next[i] = (timer[i] & ~lanes[10:0]) | data[10:0];
                if (timer_next[i][10:8] != timer[i][10:8])
                    prescale_next[i] = 0;
            end
            if (sample_edge) begin
                if ({1'b0, prescale_next[i]} + 8'd1 == (8'd1 << timer_next[i][10:8])) begin
                    prescale_next[i] = 0;
                    events[i + 6] = &timer_next[i][7:0];
                    timer_next[i][7:0] = timer_next[i][7:0] + 8'd1;
                end else prescale_next[i] = prescale_next[i] + 7'd1;
            end
        end
        // A newly generated sample or overflow wins a simultaneous W1C.
        sc_pending_next |= events;
        mc_pending_next |= events;

        active = sc_pending_next & sc_enable_next;
        source = 7; // Sources 8–10 share selector 7.
        for (int i = 6; i >= 0; i--)
            if (active[i]) source = 3'(i);
        if (update_sc) begin
            input_pending_next = |active;
            if (|active)
                input_level_next = {levels_next[2][source], levels_next[1][source], levels_next[0][source]};
        end
        if (release_arm) begin
            input_pending_next = 0;
            input_level_next = 0;
            arm_fiq_next = 0;
            latched_level_next = 0;
        end else if (update_sc || accept_fiq) begin
            if (accept_fiq) arm_fiq_next = 0;
            if ((!arm_fiq || accept_fiq) && input_pending_next) begin
                arm_fiq_next = 1;
                latched_level_next = input_level_next;
            end
        end
    end

    always_ff @(posedge clk) begin
        reset_video <= reset ? '0 : reset_video_next;
        master <= reset ? '0 : master_next;
        timer <= reset ? '0 : timer_next;
        prescale <= reset ? '0 : prescale_next;
        sc_enable <= reset ? '0 : sc_enable_next;
        mc_enable <= reset ? '0 : mc_enable_next;
        sc_pending <= reset ? '0 : sc_pending_next;
        mc_pending <= reset ? '0 : mc_pending_next;
        levels <= reset ? '0 : levels_next;
        arm_reset <= reset || arm_reset_next;
        arm_fiq <= !reset && arm_fiq_next;
        input_pending <= !reset && input_pending_next;
        input_level <= reset ? '0 : input_level_next;
        latched_level <= reset ? '0 : latched_level_next;
    end
endmodule
