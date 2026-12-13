// SPDX-License-Identifier: GPL-2.0-or-later
// Board-top wrapper for DE25-Nano clocktest dual fractional-clock synthesis:
// - clktest_pll1 (HVIO_IOPLL on CLOCK1_50 = 50 MHz, N=5, M=102, VCO=1020 MHz, HVIO reconfig):
//     outclk_0 (C0=20): 51.000000 MHz (machine_clk + core_avl_clk)
//     outclk_1 (C1=83): 12.289157 MHz (unpulled +94.13 ppm baseline + audio master)
//     outclk_3 (C3=83): 12.289157 MHz pulled to 12.288000 MHz via HVIO DPS (5/332)
// - clktest_pll_casc1 -> clktest_pll2 (IOPLL_X63_* CAN_CASCADE spine IOPLLs on CLOCK0_50 = 50 MHz):
//     pll_casc1 (N=5, M=102, VCO=1020 MHz, C0=5): 204.000000 MHz intermediate cascade
//     pll2 (N=17, M=128, VCO=1536 MHz, C0=125, permit_cal=casc1_locked): 12.288000 MHz (0.0000 ppm)
module fes_de25_clktest_pll_wrap #(
    parameter integer C_DIV              = 83,
    parameter integer COUNTER_INDEX      = 3,
    parameter integer LOCK_SETTLE_CYCLES = 64,
    parameter integer CAL_SETTLE_CYCLES  = 64,
    parameter [31:0]  STEP_NUM           = 32'd5,
    parameter [31:0]  STEP_DEN           = 32'd332,
    parameter         STEP_UPDN          = 1'b0
) (
    input  wire refclk,
    input  wire casc_refclk,
    input  wire rst_n,
    input  wire dps_enable,
    input  wire [2:0] dps_mode,
    output wire machine_clk,
    output wire machine_audio_clk,
    output wire machine_pll_locked,
    output wire base_clk,
    output wire cascade_clk,
    output wire dps_clk,
    output reg  cascade_locked_reg = 1'b0,
    output reg  hvio_init_done_reg = 1'b0,
    output reg  dps_overrun_reg = 1'b0,
    output reg  dps_step_toggle = 1'b0,
    output wire [31:0] hvio_init_shadow,
    output wire [79:0] hvio_init_rd_raw
);
    wire casc1_rst, pll2_rst;
    wire pll1_locked, casc1_locked, pll2_locked, cascade_locked;
    wire mid_clk;

    wire [8:0] avl_address;
    wire       avl_read, avl_write;
    wire [7:0] avl_writedata, avl_readdata;

    clktest_pll1 pll1 (
        .refclk             (refclk),
        .rst                (!rst_n),
        .locked             (pll1_locked),
        .core_avl_address   (avl_address),
        .core_avl_clk       (machine_clk),
        .core_avl_read      (avl_read),
        .core_avl_readdata  (avl_readdata),
        .core_avl_write     (avl_write),
        .core_avl_writedata (avl_writedata),
        .outclk_0           (machine_clk),
        .outclk_1           (base_clk),
        .outclk_2           (),
        .outclk_3           (dps_clk)
    );

    assign machine_audio_clk  = base_clk;
    assign machine_pll_locked = pll1_locked;

    clktest_pll_casc1 pll_casc1 (
        .refclk   (casc_refclk),
        .rst      (casc1_rst),
        .locked   (casc1_locked),
        .outclk_0 (mid_clk)
    );

    fes_clock_cascade_ctrl #(
        .LOCK_SETTLE_CYCLES(LOCK_SETTLE_CYCLES),
        .CAL_SETTLE_CYCLES (CAL_SETTLE_CYCLES)
    ) cascade_ctrl (
        .ref_clk         (casc_refclk),
        .rst_n           (rst_n),
        .pll1_locked     (casc1_locked),
        .pll2_locked     (pll2_locked),
        .pll1_rst        (casc1_rst),
        .pll2_permit_cal (),
        .pll2_rst        (pll2_rst),
        .cascade_locked  (cascade_locked),
        .lock_loss_count ()
    );

    // Agilex 5 (tennm_ph2_iopll, Error 20181) requires downstream .permit_cal
    // to connect structurally to upstream .locked with no intervening logic;
    // cascade_ctrl continues to hold pll2_rst until casc1_locked settles.
    clktest_pll2 pll2 (
        .refclk     (mid_clk),
        .rst        (pll2_rst),
        .permit_cal (casc1_locked),
        .locked     (pll2_locked),
        .outclk_0   (cascade_clk)
    );

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] dps_rst_sync = 2'b00;
    always @(posedge machine_clk or negedge rst_n) begin
        if (!rst_n) dps_rst_sync <= 2'b00;
        else        dps_rst_sync <= {dps_rst_sync[0], 1'b1};
    end
    wire dps_rst_n = dps_rst_sync[1];

    wire       step_req, step_updn, step_ack, hvio_init_done, dps_overrun;
    wire [2:0] phase_mux;
    wire [7:0] counter_preset;

    wire        eff_updn           = dps_mode[0];
    wire [31:0] eff_den            = (dps_mode >= 3'd6) ? (STEP_DEN << 1) : STEP_DEN;
    wire [2:0]  eff_phase_mux      = (dps_mode == 3'd4 || dps_mode == 3'd5) ? 3'd0 : phase_mux;
    wire [7:0]  eff_counter_preset = (dps_mode == 3'd2 || dps_mode == 3'd3 || dps_mode == 3'd7) ? 8'd1 : counter_preset;

    fes_dps_frac_stepper #(
        .C_DIV(C_DIV),
        .INIT_PHASE_MUX(3'd0),
        .INIT_COUNTER_PRESET(8'd1)
    ) dps_stepper (
        .clk            (machine_clk),
        .rst_n          (dps_rst_n),
        .enable         (dps_enable && hvio_init_done),
        .updn           (eff_updn),
        .step_num       (STEP_NUM),
        .step_den       (eff_den),
        .step_req       (step_req),
        .step_updn      (step_updn),
        .phase_mux      (phase_mux),
        .counter_preset (counter_preset),
        .step_ack       (step_ack),
        .step_count     (),
        .overrun        (dps_overrun)
    );

    fes_dps_hvio_avl #(
        .COUNTER_INDEX(COUNTER_INDEX),
        .PRODUCTION_WORD_ADDR(1'b1)
    ) dps_hvio (
        .clk                (machine_clk),
        .rst_n              (dps_rst_n),
        .pll_locked         (pll1_locked),
        .step_req           (step_req),
        .phase_mux          (eff_phase_mux),
        .counter_preset     (eff_counter_preset),
        .step_ack           (step_ack),
        .init_done          (hvio_init_done),
        .busy               (),
        .shadow_word        (),
        .init_shadow_word   (hvio_init_shadow),
        .init_rd_raw        (hvio_init_rd_raw),
        .core_avl_address   (avl_address),
        .core_avl_read      (avl_read),
        .core_avl_write     (avl_write),
        .core_avl_writedata (avl_writedata),
        .core_avl_readdata  (avl_readdata)
    );

    // Explicit registered CDC launch sources for clk_sys observers.
    always @(posedge casc_refclk)
        cascade_locked_reg <= cascade_locked;

    always @(posedge machine_clk or negedge dps_rst_n) begin
        if (!dps_rst_n) begin
            hvio_init_done_reg <= 1'b0;
            dps_overrun_reg    <= 1'b0;
            dps_step_toggle    <= 1'b0;
        end else begin
            hvio_init_done_reg <= hvio_init_done;
            dps_overrun_reg    <= dps_overrun;
            if (step_ack)
                dps_step_toggle <= ~dps_step_toggle;
        end
    end
endmodule
