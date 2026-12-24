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

    // altera_pll_reconfig -> HVIO bridge channel
    input  wire        reconf_reset,
    input  wire        reconf_read,
    input  wire        reconf_write,
    input  wire [5:0]  reconf_address,
    input  wire [31:0] reconf_writedata,
    output wire        reconf_waitrequest,
    output wire [31:0] reconf_readdata,
    output wire        reconf_init_done,
    output wire        reconf_busy,
    output wire [3:0]  reconf_active_profile,
    output wire        reconf_cdiv_enable,
    output wire [15:0] reconf_cdiv_num,
    output wire [15:0] reconf_cdiv_den,
    output wire [15:0] reconf_count,
    output wire        reconf_unmapped_k,
    output wire        reconf_lock_timeout,
    output wire        reconf_sim_locked,
    output wire [31:0] reconf_mn_reg,
    output wire [31:0] reconf_c0_reg,
    output wire [31:0] reconf_c1_reg,
    output wire [31:0] reconf_c2_reg,
    output wire [31:0] reconf_recal_en_reg,
    output wire [31:0] reconf_cal_stat_reg,
    output wire [15:0] reconf_reset_count,
    output wire [15:0] reconf_recal_count,
    output wire        reconf_protocol_error,
    output wire [3:0]  reconf_error_code,
    input  wire [15:0] reconf_lose_at,
    output wire [15:0] reconf_writes_seen,

    // Startup-recalibration (RECAL_ON_INIT=1) HVIO bridge channel
    input  wire        reconf2_ref_ready,
    input  wire        reconf2_reset,
    input  wire        reconf2_read,
    input  wire        reconf2_write,
    input  wire [5:0]  reconf2_address,
    input  wire [31:0] reconf2_writedata,
    output wire        reconf2_waitrequest,
    output wire [31:0] reconf2_readdata,
    output wire        reconf2_init_done,
    output wire        reconf2_busy,
    output wire [3:0]  reconf2_active_profile,
    output wire [15:0] reconf2_count,
    output wire        reconf2_lock_timeout,
    output wire        reconf2_sim_locked,
    output wire [31:0] reconf2_mn_reg,
    output wire [31:0] reconf2_c0_reg,
    output wire [31:0] reconf2_c2_reg,
    output wire [31:0] reconf2_recal_en_reg,
    output wire [15:0] reconf2_reset_count,
    output wire [15:0] reconf2_recal_count,
    output wire        reconf2_protocol_error,
    output wire [3:0]  reconf2_error_code,
    input  wire        reconf2_unlock,
    input  wire [15:0] reconf2_lose_at,
    output wire [15:0] reconf2_writes_seen,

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
        .lose_at(16'd0),
        .writes_seen(),
        .rw_enabled(hvio_rw_enabled),
        .cur_phase_mux(hvio_phase_mux),
        .cur_counter_preset(hvio_counter_preset),
        .cur_shadow(),
        .write_count(hvio_write_count),
        .protocol_error(hvio_protocol_error),
        .last_error_code(hvio_error_code),
        .sim_locked(),
        .cur_mn_reg(),
        .cur_c0_reg(),
        .cur_c1_reg(),
        .cur_c2_reg(),
        .recal_en_reg(),
        .cal_stat_reg(),
        .pll_rst_reg(),
        .cal_req_reg(),
        .reset_count(),
        .recal_count()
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
        .lose_at(16'd0),
        .writes_seen(),
        .rw_enabled(),
        .cur_phase_mux(),
        .cur_counter_preset(),
        .cur_shadow(cdiv_shadow),
        .write_count(cdiv_write_count),
        .protocol_error(cdiv_protocol_error),
        .last_error_code(),
        .sim_locked(),
        .cur_mn_reg(),
        .cur_c0_reg(),
        .cur_c1_reg(),
        .cur_c2_reg(),
        .recal_en_reg(),
        .cal_stat_reg(),
        .pll_rst_reg(),
        .cal_req_reg(),
        .reset_count(),
        .recal_count()
    );

    wire [8:0] reconf_avl_addr;
    wire       reconf_avl_rd, reconf_avl_wr;
    wire [7:0] reconf_avl_wdata, reconf_avl_rdata;

    localparam [125:0] PROF0_C = {
        {18'd0}, {18'd0}, {18'd0}, {18'd0},
        {1'b0, 1'b0, 8'd20, 8'd20}, // C2=40
        {1'b0, 1'b0, 8'd10, 8'd10}, // C1=20
        {1'b0, 1'b0, 8'd5,  8'd5}   // C0=10
    };
    localparam [125:0] PROF1_C = {
        {18'd0}, {18'd0}, {18'd0}, {18'd0},
        {1'b0, 1'b0, 8'd34, 8'd34}, // C2=68
        {1'b0, 1'b0, 8'd17, 8'd17}, // C1=34
        {1'b1, 1'b0, 8'd9,  8'd8}   // C0=17
    };

    fes_pll_reconfig_hvio #(
        .PRODUCTION_WORD_ADDR(1'b1),
        .IDLE_CYCLES(5),
        .RST_PULSE_CYCLES(4),
        .LOCK_TIMEOUT_CYCLES(500),
        .READY_RETRY_CYCLES(40),
        .NUM_OUTPUTS(3),
        .NUM_PROFILES(2),
        .PROFILE_K({32'd2201376898, 32'd2537933971}),
        .PROFILE_N({{1'b1, 1'b0, 8'd3, 8'd2}, {1'b0, 1'b0, 8'd1, 8'd1}}),
        .PROFILE_M({{1'b0, 1'b0, 8'd16, 8'd16}, {1'b1, 1'b0, 8'd11, 8'd10}}),
        .PROFILE_C_MASK({7'b000_0111, 7'b000_0111}),
        .PROFILE_C({PROF1_C, PROF0_C}),
        .PROFILE_CDIV_EN(2'b01),
        .PROFILE_CDIV_NUM({16'd0, 16'd12}),
        .PROFILE_CDIV_DEN({16'd1, 16'd100})
    ) u_reconfig (
        .mgmt_clk(ref_clk),
        .mgmt_reset(reconf_reset),
        .mgmt_waitrequest(reconf_waitrequest),
        .mgmt_read(reconf_read),
        .mgmt_write(reconf_write),
        .mgmt_readdata(reconf_readdata),
        .mgmt_address(reconf_address),
        .mgmt_writedata(reconf_writedata),
        .pll_locked(reconf_sim_locked),
        .ref_ready(1'b1),
        .core_avl_address(reconf_avl_addr),
        .core_avl_read(reconf_avl_rd),
        .core_avl_write(reconf_avl_wr),
        .core_avl_writedata(reconf_avl_wdata),
        .core_avl_readdata(reconf_avl_rdata),
        .init_done(reconf_init_done),
        .reconfig_busy(reconf_busy),
        .active_profile(reconf_active_profile),
        .cdiv_enable(reconf_cdiv_enable),
        .cdiv_pulse_num(reconf_cdiv_num),
        .cdiv_pulse_den(reconf_cdiv_den),
        .reconfig_count(reconf_count),
        .unmapped_k(reconf_unmapped_k),
        .lock_timeout(reconf_lock_timeout)
    );

    fes_sim_hvio_iopll #(
        .COUNTER_INDEX(0),
        .INIT_HIGH_CNT(8'd42),
        .INIT_LOW_CNT(8'd41),
        .INIT_ODD(1'b1),
        .PRODUCTION_WORD_ADDR(1'b1),
        .ALLOW_FULL_RECONFIG(1'b1),
        .RELOCK_CYCLES(12),
        .READY_CYCLES(300)
    ) u_sim_reconf (
        .core_avl_clk(ref_clk),
        .rst_n(rst_n),
        .locked(pll1_locked),
        .core_avl_address(reconf_avl_addr),
        .core_avl_read(reconf_avl_rd),
        .core_avl_write(reconf_avl_wr),
        .core_avl_writedata(reconf_avl_wdata),
        .core_avl_readdata(reconf_avl_rdata),
        .lose_at(reconf_lose_at),
        .writes_seen(reconf_writes_seen),
        .rw_enabled(),
        .cur_phase_mux(),
        .cur_counter_preset(),
        .cur_shadow(),
        .write_count(),
        .protocol_error(reconf_protocol_error),
        .last_error_code(reconf_error_code),
        .sim_locked(reconf_sim_locked),
        .cur_mn_reg(reconf_mn_reg),
        .cur_c0_reg(reconf_c0_reg),
        .cur_c1_reg(reconf_c1_reg),
        .cur_c2_reg(reconf_c2_reg),
        .recal_en_reg(reconf_recal_en_reg),
        .cal_stat_reg(reconf_cal_stat_reg),
        .pll_rst_reg(),
        .cal_req_reg(),
        .reset_count(reconf_reset_count),
        .recal_count(reconf_recal_count)
    );

    wire [8:0] reconf2_avl_addr;
    wire       reconf2_avl_rd, reconf2_avl_wr;
    wire [7:0] reconf2_avl_wdata, reconf2_avl_rdata;
    wire       reconf2_pll_locked = (reconf2_recal_count != 16'd0) && !reconf2_unlock;

    fes_pll_reconfig_hvio #(
        .PRODUCTION_WORD_ADDR(1'b1),
        .IDLE_CYCLES(5),
        .RST_PULSE_CYCLES(4),
        .LOCK_TIMEOUT_CYCLES(500),
        .READY_RETRY_CYCLES(40),
        .RECAL_ON_INIT(1'b1),
        .NUM_OUTPUTS(3),
        .NUM_PROFILES(2),
        .PROFILE_K({32'd2201376898, 32'd2537933971}),
        .PROFILE_N({{1'b1, 1'b0, 8'd3, 8'd2}, {1'b0, 1'b0, 8'd1, 8'd1}}),
        .PROFILE_M({{1'b0, 1'b0, 8'd16, 8'd16}, {1'b1, 1'b0, 8'd11, 8'd10}}),
        .PROFILE_C_MASK({7'b000_0111, 7'b000_0111}),
        .PROFILE_C({PROF1_C, PROF0_C}),
        .PROFILE_CDIV_EN(2'b01),
        .PROFILE_CDIV_NUM({16'd0, 16'd12}),
        .PROFILE_CDIV_DEN({16'd1, 16'd100})
    ) u_reconfig2 (
        .mgmt_clk(ref_clk),
        .mgmt_reset(reconf2_reset),
        .mgmt_waitrequest(reconf2_waitrequest),
        .mgmt_read(reconf2_read),
        .mgmt_write(reconf2_write),
        .mgmt_readdata(reconf2_readdata),
        .mgmt_address(reconf2_address),
        .mgmt_writedata(reconf2_writedata),
        .pll_locked(reconf2_sim_locked),
        .ref_ready(reconf2_ref_ready),
        .core_avl_address(reconf2_avl_addr),
        .core_avl_read(reconf2_avl_rd),
        .core_avl_write(reconf2_avl_wr),
        .core_avl_writedata(reconf2_avl_wdata),
        .core_avl_readdata(reconf2_avl_rdata),
        .init_done(reconf2_init_done),
        .reconfig_busy(reconf2_busy),
        .active_profile(reconf2_active_profile),
        .cdiv_enable(),
        .cdiv_pulse_num(),
        .cdiv_pulse_den(),
        .reconfig_count(reconf2_count),
        .unmapped_k(),
        .lock_timeout(reconf2_lock_timeout)
    );

    fes_sim_hvio_iopll #(
        .COUNTER_INDEX(0),
        .INIT_HIGH_CNT(8'd42),
        .INIT_LOW_CNT(8'd41),
        .INIT_ODD(1'b1),
        .PRODUCTION_WORD_ADDR(1'b1),
        .ALLOW_FULL_RECONFIG(1'b1),
        .ALLOW_UNLOCKED_INIT(1'b1),
        .RELOCK_CYCLES(12),
        .READY_CYCLES(300)
    ) u_sim_reconf2 (
        .core_avl_clk(ref_clk),
        .rst_n(rst_n),
        .locked(reconf2_pll_locked),
        .core_avl_address(reconf2_avl_addr),
        .core_avl_read(reconf2_avl_rd),
        .core_avl_write(reconf2_avl_wr),
        .core_avl_writedata(reconf2_avl_wdata),
        .core_avl_readdata(reconf2_avl_rdata),
        .lose_at(reconf2_lose_at),
        .writes_seen(reconf2_writes_seen),
        .rw_enabled(),
        .cur_phase_mux(),
        .cur_counter_preset(),
        .cur_shadow(),
        .write_count(),
        .protocol_error(reconf2_protocol_error),
        .last_error_code(reconf2_error_code),
        .sim_locked(reconf2_sim_locked),
        .cur_mn_reg(reconf2_mn_reg),
        .cur_c0_reg(reconf2_c0_reg),
        .cur_c1_reg(),
        .cur_c2_reg(reconf2_c2_reg),
        .recal_en_reg(reconf2_recal_en_reg),
        .cal_stat_reg(),
        .pll_rst_reg(),
        .cal_req_reg(),
        .reset_count(reconf2_reset_count),
        .recal_count(reconf2_recal_count)
    );
endmodule
