// SPDX-License-Identifier: GPL-2.0-or-later
// fes_sdram on the DE10-Nano's MiSTer SDRAM addon: the board PHY around the
// vendor-neutral scheduler.
//
// - SDRAM_CLK is a DDR output that rises on the controller clock's falling
//   edge, so the chip samples each command half a clock after it launches.
// - Every command/address pin has one plain register with no initial value,
//   enable, reset or other consumer, so the Cyclone V flows pack it into the
//   pad (MISTRAL_SDROUT, FAST_OUTPUT_REGISTER). Write data and its output
//   enable get the same kind of register, aligned with the command, and pack
//   into the DQ pads with the read capture (MISTRAL_SDRIO).
// - Read data is sampled in the pad's input register on cap_clk, then held
//   in a second register in the fabric for the controller. Every register
//   here is a plain register on one pin, so both flows pack it into its IO
//   cell (cores/fes-ramtest/sdram-pads.qsf).
//
// Read timing. Counting clk edges from the one that registers a READ in the
// controller (edge 0), the pad register drives it at edge 1 and the chip
// samples it at 1.5. A CAS-latency word is launched tAC after the chip edge
// CAS - 1 later, CAS + 0.5 clocks after edge 0, and stays valid until tOH
// after the next chip edge. READ_SAMPLE_PS is when the pad samples, after
// that launch edge. It is set from timing analysis of the pins, not here:
// see the RAM tester's top.v and docs/validation/2026-11-30-fes-sdram-pad-
// capture. CAPTURE_PS, the board PLL's cap_clk phase after clk, must equal
// the sample time modulo a clock; elaboration fails otherwise.
//
// The word leaves the pad on a full cap_clk clock into a fabric register: a
// shorter pad-to-fabric hop (5.8 ns at 100 MHz) missed by 1.8 ns on Quartus.
// When the phase leaves HOP_PS before the next clk edge the controller takes
// it from there, two clocks after the capture edge. Otherwise one more
// register, on clk's falling edge, hands it over three clocks after the
// capture edge, so every hop is at least HOP_PS.
//
// The addon has one chip-select pin; the second chip's select is inverted on
// the module, so commands go to one chip at a time (CS_BROADCAST=0) and the
// pin follows chip 0's select. Its chips' DQML/DQMH are wired to A11/A12
// (DQM_ON_ADDR=1). SDRAM_DQML/DQMH mirror the mask for boards that wire them.
//
// Timing defaults are the de10-addon composite in parts.toml: the most
// demanding of the reviewed Etron EM63B165TS and Alliance AS4C32M16SB -6/-7
// grades. tests/test_fes_sdram_de10.py keeps them equal.
module fes_sdram_de10 #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer BURST = 1,
    parameter integer OPEN_ROW = 1,
    parameter integer BANK_LOW = 0,
    parameter integer REFRESH_POSTPONE = 4,
    parameter integer T_RCD_PS = 21000,
    parameter integer T_RP_PS = 21000,
    parameter integer T_RAS_PS = 42000,
    parameter integer T_RC_PS = 63000,
    parameter integer T_RRD_PS = 14000,
    parameter integer T_WR_PS = 14000,
    parameter integer T_RFC_PS = 63000,
    parameter integer T_MRD_PS = 14000,
    parameter integer T_MRD_CK = 0,
    parameter integer T_REFI_PS = 7800000,
    parameter integer T_INIT_PS = 200000000,
    // When the pad samples a read word, after the chip edge that launches it,
    // in ps (the RAM tester's 100 MHz value), and the board PLL's capture
    // clock phase after clk.
    parameter integer READ_SAMPLE_PS = 14167,
    parameter integer CAPTURE_PS = 9167,
    // The shortest cap_clk-to-clk fabric hop the controller is given.
    parameter integer HOP_PS = 3000,
    // Derived widths; do not override.
    parameter integer BURST_W = BURST == 8 ? 3 : BURST == 4 ? 2 : BURST == 2 ? 1 : 0,
    parameter integer ADDR_W = 1 + 13 + 2 + 10 - BURST_W,
    parameter integer DATA_W = 16 * BURST,
    parameter integer BE_W = 2 * BURST
) (
    input  wire              clk,
    input  wire              cap_clk,
    input  wire              reset,
    output wire              ready,
    input  wire              req_valid,
    output wire              req_ready,
    input  wire              req_write,
    input  wire [ADDR_W-1:0] req_addr,
    input  wire [DATA_W-1:0] req_wdata,
    input  wire [BE_W-1:0]   req_be,
    output wire              rd_valid,
    output wire [DATA_W-1:0] rd_data,
    output wire              wr_ack,
    input  wire              stop,
    output wire              busy,
    output wire              SDRAM_CLK,
    output wire              SDRAM_CKE,
    output wire              SDRAM_nCS,
    output wire              SDRAM_nRAS,
    output wire              SDRAM_nCAS,
    output wire              SDRAM_nWE,
    output wire              SDRAM_DQML,
    output wire              SDRAM_DQMH,
    output wire [1:0]        SDRAM_BA,
    output wire [12:0]       SDRAM_A,
    inout  wire [15:0]       SDRAM_DQ
);
    wire sd_cke, sd_ras_n, sd_cas_n, sd_we_n, sd_dq_oe;
    wire [1:0] sd_cs_n, sd_ba, sd_dqm;
    wire [12:0] sd_a;
    wire [15:0] sd_dq_out;
    reg [15:0] dq_capture, dq_sample;

    // The capture time after edge 0, its clk edge and phase, and the clocks
    // the controller adds to CAS + 1: it takes the word at capture edge + 2,
    // or + 3 through the falling-edge register.
    localparam integer CAPTURE_AT_PS = ((2 * CAS + 1) * CLK_PS) / 2 + READ_SAMPLE_PS;
    localparam integer CAPTURE_EDGE = CAPTURE_AT_PS / CLK_PS;
    localparam integer CAPTURE_PHASE_PS = CAPTURE_AT_PS % CLK_PS;
    localparam [0:0] FALL_STAGE = CAPTURE_PHASE_PS > CLK_PS - HOP_PS;
    localparam integer PHY_READ_EXTRA = CAPTURE_EDGE + 1 - CAS + (FALL_STAGE ? 1 : 0);
    generate
        if (CAPTURE_PS != CAPTURE_PHASE_PS) begin : capture_phase_mismatch
            fes_sdram_de10_capture_phase_mismatch mismatch ();
        end
        if (FALL_STAGE && 2 * HOP_PS > CLK_PS) begin : fall_stage_hop_too_short
            fes_sdram_de10_fall_stage_hop_too_short mismatch ();
        end
        if (CAPTURE_EDGE < CAS) begin : capture_before_read
            fes_sdram_de10_capture_before_read mismatch ();
        end
    endgenerate

    fes_sdram #(
        .CLK_PS(CLK_PS), .CAS(CAS), .BURST(BURST), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW),
        .DQM_ON_ADDR(1), .ROW_W(13), .COL_W(10), .BANK_W(2), .CS_COUNT(2), .CS_BROADCAST(0),
        .PHY_READ_EXTRA(PHY_READ_EXTRA), .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS),
        .T_RC_PS(T_RC_PS), .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS),
        .T_MRD_PS(T_MRD_PS), .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS), .T_INIT_PS(T_INIT_PS),
        .INIT_CKE_LOW(1), .REFRESH_POSTPONE(REFRESH_POSTPONE)
    ) controller (
        .clk(clk), .reset(reset), .ready(ready),
        .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
        .req_addr(req_addr), .req_wdata(req_wdata), .req_be(req_be),
        .rd_valid(rd_valid), .rd_data(rd_data), .wr_ack(wr_ack),
        .stop(stop), .refresh_allow(1'b1), .refresh_owed(), .busy(busy),
        .sd_cke(sd_cke), .sd_cs_n(sd_cs_n), .sd_ras_n(sd_ras_n), .sd_cas_n(sd_cas_n),
        .sd_we_n(sd_we_n), .sd_ba(sd_ba), .sd_a(sd_a), .sd_dqm(sd_dqm),
        .sd_dq_out(sd_dq_out), .sd_dq_oe(sd_dq_oe), .sd_dq_in(dq_sample)
    );

    // Pad registers. No initial value, enable or reset, and Q drives only the
    // pad: SDRAM_CLK first rises on the falling edge after the first rising
    // edge has loaded them, so their power-up state is never sampled.
    reg cke_p, ncs_p, nras_p, ncas_p, nwe_p, dqml_p, dqmh_p;
    reg [1:0] ba_p;
    reg [12:0] a_p;
    reg [15:0] dq_out_p;
    reg dq_oe_p;
    always @(posedge clk) begin
        cke_p <= sd_cke;
        ncs_p <= sd_cs_n[0];
        nras_p <= sd_ras_n;
        ncas_p <= sd_cas_n;
        nwe_p <= sd_we_n;
        dqml_p <= sd_dqm[0];
        dqmh_p <= sd_dqm[1];
        ba_p <= sd_ba;
        a_p <= sd_a;
        // DQ's output and output-enable registers, aligned with the WRITE
        // command; the packers copy the enable into each DQ pad.
        dq_out_p <= sd_dq_out;
        dq_oe_p <= sd_dq_oe;
    end
    assign {SDRAM_CKE, SDRAM_nCS, SDRAM_nRAS, SDRAM_nCAS, SDRAM_nWE} =
        {cke_p, ncs_p, nras_p, ncas_p, nwe_p};
    assign {SDRAM_DQML, SDRAM_DQMH, SDRAM_BA, SDRAM_A} = {dqml_p, dqmh_p, ba_p, a_p};

    altddio_out #(
        .width(1),
        .intended_device_family("Cyclone V"),
        .power_up_high("OFF"),
        .oe_reg("UNREGISTERED"),
        .extend_oe_disable("OFF"),
        .invert_output("OFF")
    ) clock_out (
        .datain_h(1'b0),
        .datain_l(1'b1),
        .outclock(clk),
        .outclocken(1'b1),
        .aset(1'b0),
        .aclr(1'b0),
        .sset(1'b0),
        .sclr(1'b0),
        .oe(1'b1),
        .dataout(SDRAM_CLK),
        // The clock output is always driven; the optional enable output stays
        // unconnected for native DDR-output packing.
        /* verilator lint_off PINCONNECTEMPTY */
        .oe_out()
        /* verilator lint_on PINCONNECTEMPTY */
    );

    genvar bit_index;
    generate
        for (bit_index = 0; bit_index < 16; bit_index = bit_index + 1) begin : dq
            wire pin;
            altiobuf_bidir #(
                .number_of_channels(1),
`ifdef QUARTUS
                .enable_bus_hold("FALSE")
`else
                .enable_bus_hold("OFF")
`endif
            ) pad (
                .dataio(SDRAM_DQ[bit_index]),
                .oe(dq_oe_p),
                .datain(dq_out_p[bit_index]),
                .dataout(pin)
            );
            always @(posedge cap_clk)
                dq_capture[bit_index] <= pin;
        end
        if (FALL_STAGE) begin : sample_on_clk_fall
            reg [15:0] dq_hold;
            always @(posedge cap_clk)
                dq_hold <= dq_capture;
            always @(negedge clk)
                dq_sample <= dq_hold;
        end else begin : sample_on_cap_clk
            always @(posedge cap_clk)
                dq_sample <= dq_capture;
        end
    endgenerate
endmodule
