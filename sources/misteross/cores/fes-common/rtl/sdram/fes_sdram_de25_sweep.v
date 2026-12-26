// SPDX-License-Identifier: GPL-2.0-or-later
// fes_sdram_de25 with a read capture whose sample time is chosen at run time,
// for measuring the board's read window (the DE25 RAM tester's phase sweep).
//
// The command side, pins and power-up are fes_sdram_de25's, except that the
// chip runs two-beat reads with single writes (fes_sdram READ_SPAN=2): reads
// come at most one every two clocks, so the second beat keeps the bus driven
// and a different word follows every kept word on the pins (and precedes every
// even one; the sweep needs every word to pass, so its window is bounded on
// both sides). With one-beat reads the bus floats between words and keeps its
// last level, so a late sample still reads the right word and the window
// looks too wide. cap_clk runs at
// clk's rate; something outside (a live step of the PLL's counter) moves it so
// that its rising edge sits cap_phase steps of CLK_PS / PHASE_STEPS after a
// clk rising edge. The word the controller keeps is the one cap_clk samples
// cap_clock whole clocks plus cap_phase steps after edge 0, the clk edge that
// registers the READ: the sample time s = cap_clock * CLK_PS + cap_phase *
// CLK_PS / PHASE_STEPS.
//
// The captured word moves to clk at an edge between half a clock and a whole
// clock after the capture edge, whatever the phase: clk's next rising edge
// when the phase is at most half a clock, otherwise the falling edge after
// that rising edge, then the rising edge after it. A short register chain
// then delays it so the controller always takes it at the same edge,
// CAS + 1 + PHY_READ_EXTRA, with PHY_READ_EXTRA = CLOCK_MAX + 2 - CAS fixed.
// cap_clock must be within [CLOCK_MIN, CLOCK_MAX]; hold cap_phase and
// cap_clock steady while reads are in flight.
module fes_sdram_de25_sweep #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer BURST = 1,
    parameter integer OPEN_ROW = 1,
    parameter integer BANK_LOW = 0,
    parameter integer REFRESH_POSTPONE = 4,
    parameter integer T_RCD_PS = 18000,
    parameter integer T_RP_PS = 18000,
    parameter integer T_RAS_PS = 42000,
    parameter integer T_RC_PS = 60000,
    parameter integer T_RRD_PS = 12000,
    parameter integer T_WR_PS = 15000,
    parameter integer T_RFC_PS = 80000,
    parameter integer T_MRD_PS = 0,
    parameter integer T_MRD_CK = 2,
    parameter integer T_REFI_PS = 7800000,
    parameter integer T_INIT_PS = 100000000,
    // Phase steps per clock (one per VCO period: the capture counter's C).
    parameter integer PHASE_STEPS = 30,
    // The whole clocks after edge 0 that a sample may start in.
    parameter integer CLOCK_MIN = 2,
    parameter integer CLOCK_MAX = 3,
    // Derived widths; do not override.
    parameter integer BURST_W = BURST == 8 ? 3 : BURST == 4 ? 2 : BURST == 2 ? 1 : 0,
    parameter integer ADDR_W = 1 + 13 + 2 + 10 - BURST_W,
    parameter integer DATA_W = 16 * BURST,
    parameter integer BE_W = 2 * BURST
) (
    input  wire              clk,
    input  wire              cap_clk,
    input  wire              reset,
    input  wire [7:0]        cap_phase,
    input  wire [3:0]        cap_clock,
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
    output wire              dram_clk,
    output wire              dram_cke,
    output wire [12:0]       dram_addr,
    output wire [1:0]        dram_ba,
    output wire [1:0]        dram_cs_n,
    output wire [1:0]        dram_dqm,
    output wire              dram_ras_n,
    output wire              dram_cas_n,
    output wire              dram_we_n,
    input  wire [15:0]       dq_i,
    output wire [15:0]       dq_o,
    output wire              dq_oe
);
    // The controller takes the word at edge TAKE = CAS + 1 + PHY_READ_EXTRA.
    // The latest load edge is CLOCK_MAX + 2 (a phase in the second half),
    // so TAKE = CLOCK_MAX + 3; the chain spans the earliest, CLOCK_MIN + 1.
    localparam integer PHY_READ_EXTRA = CLOCK_MAX + 2 - CAS;
    localparam integer TAKE = CLOCK_MAX + 3;
    localparam integer CHAIN = CLOCK_MAX - CLOCK_MIN + 2;
    generate
        if (PHASE_STEPS < 2 || PHASE_STEPS > 255) begin : bad_phase_steps
            fes_sdram_de25_sweep_phase_steps mismatch ();
        end
        if (PHY_READ_EXTRA < 0 || CLOCK_MIN > CLOCK_MAX || CLOCK_MAX > 13) begin : bad_clock_range
            fes_sdram_de25_sweep_clock_range mismatch ();
        end
    endgenerate

    wire [15:0] dq_sample;
    // No refresh window here: refresh_owed is left open.
    /* verilator lint_off PINCONNECTEMPTY */
    fes_sdram #(
        .CLK_PS(CLK_PS), .CAS(CAS), .BURST(BURST), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW),
        .DQM_ON_ADDR(0), .ROW_W(13), .COL_W(10), .BANK_W(2), .CS_COUNT(2), .CS_BROADCAST(1),
        .READ_SPAN(2), .PHY_READ_EXTRA(PHY_READ_EXTRA), .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS),
        .T_RC_PS(T_RC_PS), .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS),
        .T_MRD_PS(T_MRD_PS), .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS), .T_INIT_PS(T_INIT_PS),
        .INIT_CKE_LOW(0), .EMRS(1), .EMRS_BA(2'b10), .EMRS_VALUE(13'd0),
        .REFRESH_POSTPONE(REFRESH_POSTPONE)
    ) controller (
        .clk(clk), .reset(reset), .ready(ready),
        .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
        .req_addr(req_addr), .req_wdata(req_wdata), .req_be(req_be),
        .rd_valid(rd_valid), .rd_data(rd_data), .wr_ack(wr_ack),
        .stop(stop), .refresh_allow(1'b1), .refresh_owed(), .busy(busy),
        .sd_cke(dram_cke), .sd_cs_n(dram_cs_n), .sd_ras_n(dram_ras_n), .sd_cas_n(dram_cas_n),
        .sd_we_n(dram_we_n), .sd_ba(dram_ba), .sd_a(dram_addr), .sd_dqm(dram_dqm),
        .sd_dq_out(dq_o), .sd_dq_oe(dq_oe), .sd_dq_in(dq_sample)
    );
    /* verilator lint_on PINCONNECTEMPTY */
`ifdef QUARTUS
    // DRAM_CLK leaves through the pin's own DDIO output on the machine clock:
    // low while clk is high and high while it is low, so it is still the
    // inverted machine clock, but launched at the pad rather than through
    // fabric routing (ramtest-clocks.sdc takes DRAM_CLK from this cell).
    tennm_ph2_ddio_out #(.mode("MODE_DDR"), .asclr_ena("ASCLR_ENA_NONE"), .sclr_ena("SCLR_ENA_NONE"))
        dram_clk_ddio (.ena(1'b1), .areset(1'b0), .sreset(1'b0),
                       .datainhi(1'b0), .datainlo(1'b1), .dataout(dram_clk), .clk(clk));
`else
    assign dram_clk = ~clk;
`endif

    // Which path and load edge the phase picks (registered: the selection is
    // static while reads are in flight).
    localparam [7:0] HALF = PHASE_STEPS / 2;
    reg use_fall = 1'b0;
    reg [4:0] tap = 5'd0;
    wire late = cap_phase > HALF;
    wire [4:0] load_edge = {1'b0, cap_clock} + (late ? 5'd2 : 5'd1);
    always @(posedge clk) begin
        use_fall <= late;
        tap <= TAKE[4:0] - 5'd1 - load_edge;
    end

    (* preserve *) reg [15:0] dq_capture = 16'd0;
    (* preserve *) reg [15:0] rise_q = 16'd0;
    (* preserve *) reg [15:0] fall_q = 16'd0;
    reg [15:0] fall_r = 16'd0;
    always @(posedge cap_clk)
        dq_capture <= dq_i;
    always @(posedge clk)
        rise_q <= dq_capture;
    always @(negedge clk)
        fall_q <= dq_capture;
    // taps[16*j +: 16] is the word loaded j clocks before the source register's.
    wire [15:0] source = use_fall ? fall_r : rise_q;
    reg [16*(CHAIN-1)-1:0] delayed = 0;
    wire [16*CHAIN-1:0] taps = {delayed, source};
    always @(posedge clk) begin
        fall_r <= fall_q;
        delayed <= taps[16*(CHAIN-1)-1:0];
    end
    assign dq_sample = tap < CHAIN ? taps[16*tap +: 16] : 16'd0;
endmodule
