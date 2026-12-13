// SPDX-License-Identifier: GPL-2.0-or-later
// Unified Verilator top exercising cascade control, HVIO Avalon-MM DPS,
// legacy native DPS, and gated CDC frequency measurement.
module clock_unit_top (
    // Cascade controller ports
    input  wire        ref_clk,
    input  wire        rst_n,
    input  wire        pll1_locked,
    input  wire        pll2_locked,
    output wire        pll1_rst,
    output wire        pll2_permit_cal,
    output wire        pll2_rst,
    output wire        cascade_locked,
    output wire [7:0]  lock_loss_count,

    // HVIO DPS channel
    input  wire        hvio_enable,
    input  wire        hvio_updn,
    input  wire [31:0] hvio_step_num,
    input  wire [31:0] hvio_step_den,
    output wire        hvio_init_done,
    output wire        hvio_overrun,
    output wire [31:0] hvio_step_count,
    output wire [31:0] hvio_write_count,
    output wire [2:0]  hvio_phase_mux,
    output wire [7:0]  hvio_counter_preset,
    output wire [31:0] hvio_shadow,
    output wire        hvio_protocol_error,
    output wire [3:0]  hvio_error_code,

    // Native DPS channel
    input  wire        native_enable,
    input  wire        native_updn,
    input  wire [31:0] native_step_num,
    input  wire [31:0] native_step_den,
    output wire        native_overrun,
    output wire signed [31:0] native_net_steps,
    output wire [31:0] native_shift_events,

    // HVIO C-divider modulator channel
    input  wire        cdiv_enable,
    input  wire [31:0] cdiv_mod_num,
    input  wire [31:0] cdiv_mod_den,
    output wire        cdiv_init_done,
    output wire        cdiv_overrun,
    output wire [31:0] cdiv_step_count,
    output wire [31:0] cdiv_write_count,
    output wire [31:0] cdiv_shadow,
    output wire        cdiv_protocol_error,

    // Frequency meter channel
    input  wire        meas_clk,
    output wire [31:0] meas_freq_count,
    output wire        meas_sample_valid,
    output wire [7:0]  meas_sample_seq,
    output wire        meas_alive
);
    fes_clock_cascade_ctrl #(
        .LOCK_SETTLE_CYCLES(4),
        .CAL_SETTLE_CYCLES(4)
    ) u_cascade (
        .ref_clk(ref_clk),
        .rst_n(rst_n),
        .pll1_locked(pll1_locked),
        .pll2_locked(pll2_locked),
        .pll1_rst(pll1_rst),
        .pll2_permit_cal(pll2_permit_cal),
        .pll2_rst(pll2_rst),
        .cascade_locked(cascade_locked),
        .lock_loss_count(lock_loss_count)
    );

    wire        hvio_req, hvio_updn_out, hvio_ack, hvio_busy;
    wire [2:0]  hvio_req_mux;
    wire [7:0]  hvio_req_cnt;
    wire [8:0]  avl_addr;
    wire        avl_read, avl_write;
    wire [7:0]  avl_wdata, avl_rdata;
    wire        hvio_rw_enabled;

    fes_dps_frac_stepper #(
        .C_DIV(83),
        .INIT_PHASE_MUX(3'd0),
        .INIT_COUNTER_PRESET(8'd1)
    ) u_hvio_stepper (
        .clk(ref_clk),
        .rst_n(rst_n),
        .enable(hvio_enable && hvio_init_done),
        .updn(hvio_updn),
        .step_num(hvio_step_num),
        .step_den(hvio_step_den),
        .step_req(hvio_req),
        .step_updn(hvio_updn_out),
        .phase_mux(hvio_req_mux),
        .counter_preset(hvio_req_cnt),
        .step_ack(hvio_ack),
        .step_count(hvio_step_count),
        .overrun(hvio_overrun)
    );

    fes_dps_hvio_avl #(
        .COUNTER_INDEX(3),
        .PRODUCTION_WORD_ADDR(1'b1)
    ) u_hvio_avl (
        .clk(ref_clk),
        .rst_n(rst_n),
        .pll_locked(pll1_locked),
        .step_req(hvio_req),
        .phase_mux(hvio_req_mux),
        .counter_preset(hvio_req_cnt),
        .step_ack(hvio_ack),
        .init_done(hvio_init_done),
        .busy(hvio_busy),
        .shadow_word(hvio_shadow),
        .init_shadow_word(),
        .init_rd_raw(),
        .core_avl_address(avl_addr),
        .core_avl_read(avl_read),
        .core_avl_write(avl_write),
        .core_avl_writedata(avl_wdata),
        .core_avl_readdata(avl_rdata)
    );

    fes_sim_hvio_iopll #(
        .COUNTER_INDEX(3),
        .INIT_HIGH_CNT(8'd42),
        .INIT_LOW_CNT(8'd41),
        .INIT_ODD(1'b1),
        .PRODUCTION_WORD_ADDR(1'b1)
    ) u_sim_hvio (
        .core_avl_clk(ref_clk),
        .rst_n(rst_n),
        .locked(pll1_locked),
        .core_avl_address(avl_addr),
        .core_avl_read(avl_read),
        .core_avl_write(avl_write),
        .core_avl_writedata(avl_wdata),
        .core_avl_readdata(avl_rdata),
        .rw_enabled(hvio_rw_enabled),
        .cur_phase_mux(hvio_phase_mux),
        .cur_counter_preset(hvio_counter_preset),
        .cur_shadow(),
        .write_count(hvio_write_count),
        .protocol_error(hvio_protocol_error),
        .last_error_code(hvio_error_code)
    );

    wire        nat_req, nat_updn_out, nat_ack, nat_busy;
    wire [2:0]  nat_req_mux;
    wire [7:0]  nat_req_cnt;
    wire        dps_phase_en, dps_up_dn, dps_phase_done;
    wire [4:0]  dps_cnt_sel;
    wire [2:0]  dps_num_phase_shifts;

    fes_dps_frac_stepper #(
        .C_DIV(60)
    ) u_native_stepper (
        .clk(ref_clk),
        .rst_n(rst_n),
        .enable(native_enable),
        .updn(native_updn),
        .step_num(native_step_num),
        .step_den(native_step_den),
        .step_req(nat_req),
        .step_updn(nat_updn_out),
        .phase_mux(nat_req_mux),
        .counter_preset(nat_req_cnt),
        .step_ack(nat_ack),
        .step_count(),
        .overrun(native_overrun)
    );

    fes_dps_native_phy #(
        .CNT_SEL_WIDTH(5),
        .CNT_SEL(5'd3)
    ) u_native_phy (
        .clk(ref_clk),
        .rst_n(rst_n),
        .pll_locked(pll1_locked),
        .step_req(nat_req),
        .step_updn(nat_updn_out),
        .step_ack(nat_ack),
        .busy(nat_busy),
        .dps_phase_en(dps_phase_en),
        .dps_up_dn(dps_up_dn),
        .dps_cnt_sel(dps_cnt_sel),
        .dps_num_phase_shifts(dps_num_phase_shifts),
        .dps_phase_done(dps_phase_done)
    );

    fes_sim_native_dps_iopll u_sim_native (
        .scanclk(ref_clk),
        .rst_n(rst_n),
        .locked(pll1_locked),
        .dps_phase_en(dps_phase_en),
        .dps_up_dn(dps_up_dn),
        .dps_cnt_sel(dps_cnt_sel),
        .dps_num_phase_shifts(dps_num_phase_shifts),
        .dps_phase_done(dps_phase_done),
        .net_phase_steps(native_net_steps),
        .shift_events(native_shift_events)
    );

    fes_clock_measure #(
        .GATE_CYCLES(10000)
    ) u_measure (
        .ref_clk(ref_clk),
        .ref_rst_n(rst_n),
        .meas_clk(meas_clk),
        .freq_count(meas_freq_count),
        .sample_valid(meas_sample_valid),
        .sample_seq(meas_sample_seq),
        .meas_alive(meas_alive)
    );

    wire        cdiv_req, cdiv_ack;
    wire [7:0]  cdiv_delta;
    wire [8:0]  cdiv_avl_addr;
    wire        cdiv_avl_read, cdiv_avl_write;
    wire [7:0]  cdiv_avl_wdata, cdiv_avl_rdata;

    fes_hvio_cdiv_mod #(
        .SLOT_CYCLES(21)
    ) u_cdiv_mod (
        .clk(ref_clk),
        .rst_n(rst_n),
        .enable(cdiv_enable && cdiv_init_done),
        .mod_num(cdiv_mod_num),
        .mod_den(cdiv_mod_den),
        .step_req(cdiv_req),
        .c_delta(cdiv_delta),
        .step_ack(cdiv_ack),
        .step_count(cdiv_step_count),
        .overrun(cdiv_overrun)
    );

    fes_dps_hvio_avl #(
        .COUNTER_INDEX(3),
        .PRODUCTION_WORD_ADDR(1'b1),
        .C_DIV_MOD(1'b1)
    ) u_cdiv_avl (
        .clk(ref_clk),
        .rst_n(rst_n),
        .pll_locked(pll1_locked),
        .step_req(cdiv_req),
        .phase_mux(3'd0),
        .counter_preset(cdiv_delta),
        .step_ack(cdiv_ack),
        .init_done(cdiv_init_done),
        .busy(),
        .shadow_word(),
        .init_shadow_word(),
        .init_rd_raw(),
        .core_avl_address(cdiv_avl_addr),
        .core_avl_read(cdiv_avl_read),
        .core_avl_write(cdiv_avl_write),
        .core_avl_writedata(cdiv_avl_wdata),
        .core_avl_readdata(cdiv_avl_rdata)
    );

    fes_sim_hvio_iopll #(
        .COUNTER_INDEX(3),
        .INIT_HIGH_CNT(8'd42),
        .INIT_LOW_CNT(8'd41),
        .INIT_ODD(1'b1),
        .PRODUCTION_WORD_ADDR(1'b1)
    ) u_sim_cdiv (
        .core_avl_clk(ref_clk),
        .rst_n(rst_n),
        .locked(pll1_locked),
        .core_avl_address(cdiv_avl_addr),
        .core_avl_read(cdiv_avl_read),
        .core_avl_write(cdiv_avl_write),
        .core_avl_writedata(cdiv_avl_wdata),
        .core_avl_readdata(cdiv_avl_rdata),
        .rw_enabled(),
        .cur_phase_mux(),
        .cur_counter_preset(),
        .cur_shadow(cdiv_shadow),
        .write_count(cdiv_write_count),
        .protocol_error(cdiv_protocol_error),
        .last_error_code()
    );
endmodule
