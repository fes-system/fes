// SPDX-License-Identifier: GPL-2.0-or-later
`include "generated/fes_de25_coherent_arena.vh"
// fes_de25_coherent_arena: Tier B coherent arena DMA guard and 256-bit ACE5-Lite
// manager targeting Agilex 5 fpga2hps (F2S/F2H) -> CCU NCAIU0 -> DSU L3 cache.
//
// Each core transaction operates on a single 64-byte cache line (2 beats x 32 B):
//   - Coherent Read:  arsnoop=4'b0000 (ReadOnce), ardomain=2'b10 (OSH), arcache=4'hf
//   - Coherent Write: awsnoop=4'b0000 (WriteUnique), awdomain=2'b10 (OSH), awcache=4'hf
//   - Protection/User: arprot/awprot=3'b011 (Privileged Non-Secure Data), aruser/awuser=8'h0c
//   - SMMU Stream ID: armmusecsid=0, awmmusecsid=0, armmusid=14, awmmusid=14
//
// Uses a single shared 256-bit shift register (beat_buf) and a 32-bit word-streaming
// staging-buffer conduit so it adds minimal static shell area on Agilex 5.
//
// Hardware bounds enforcement (fes_de25_core_dma_guard):
//   - Any access while !grant_valid latches sticky FaultNoGrant and is NEVER issued.
//   - Any unaligned offset (offset[5:0]!=0) or out-of-range offset
//     (offset + 64 > grant_span) latches sticky FaultOutside and is NEVER issued.
//   - Any non-OKAY AXI response (rresp!=0 or bresp!=0) latches sticky FaultResponse.
//   - Asserting core_hold blocks new requests while draining any in-flight beat.
module fes_de25_coherent_arena (
    // Peripheral control plane (clk_sys)
    input  wire         clk_sys,
    input  wire         reset_n,
    input  wire [5:0]   avs_address,
    input  wire         avs_read,
    input  wire         avs_write,
    input  wire [3:0]   avs_byteenable,
    input  wire [31:0]  avs_writedata,
    output wire [31:0]  avs_readdata,
    output wire         avs_readdatavalid,
    output wire         avs_writeresponsevalid,
    output wire [1:0]   avs_response,
    output wire         avs_waitrequest,

    // Core / ACE5-Lite clock domain (core_clk)
    input  wire         core_clk,
    input  wire         core_reset_n,
    input  wire         core_hold,

    // Core-facing 64-byte cache-line command port (32-bit word-streaming buffer)
    input  wire         req_valid,
    input  wire         req_write,
    input  wire         req_doorbell,
    input  wire [31:0]  req_offset,
    output wire         req_ready,
    output reg          rsp_valid,
    output reg          rsp_fault,
    output wire [3:0]   buf_addr,
    input  wire [31:0]  buf_rdata,
    output wire         buf_we,
    output wire [31:0]  buf_wdata,
    output reg          aw_handshake_pulse,

    // 256-bit ACE5-Lite manager -> subsys_hps.fpga2hps (f2s_SMMU=true)
    output reg  [4:0]   m_awid,
    output reg  [31:0]  m_awaddr,
    output wire [1:0]   m_awdomain,
    output wire [3:0]   m_awsnoop,
    output wire [7:0]   m_awlen,
    output wire [2:0]   m_awsize,
    output wire [1:0]   m_awburst,
    output wire         m_awlock,
    output wire [3:0]   m_awcache,
    output wire [2:0]   m_awprot,
    output wire [3:0]   m_awqos,
    output wire [3:0]   m_awregion,
    output wire [10:0]  m_awstashnid,
    output wire         m_awstashniden,
    output wire [4:0]   m_awstashlpid,
    output wire         m_awstashlpiden,
    output wire [5:0]   m_awatop,
    output wire [7:0]   m_awuser,
    output wire         m_awmmusecsid,
    output wire [15:0]  m_awmmusid,
    output reg          m_awvalid,
    input  wire         m_awready,

    output wire [255:0] m_wdata,
    output wire [31:0]  m_wstrb,
    output reg          m_wlast,
    output wire [7:0]   m_wuser,
    output reg          m_wvalid,
    input  wire         m_wready,

    input  wire [4:0]   m_bid,
    input  wire [1:0]   m_bresp,
    input  wire [7:0]   m_buser,
    input  wire         m_bvalid,
    output reg          m_bready,

    output reg  [4:0]   m_arid,
    output reg  [31:0]  m_araddr,
    output wire [1:0]   m_ardomain,
    output wire [3:0]   m_arsnoop,
    output wire [7:0]   m_arlen,
    output wire [2:0]   m_arsize,
    output wire [1:0]   m_arburst,
    output wire         m_arlock,
    output wire [3:0]   m_arcache,
    output wire [2:0]   m_arprot,
    output wire [3:0]   m_arqos,
    output wire [3:0]   m_arregion,
    output wire [7:0]   m_aruser,
    output wire         m_armmusecsid,
    output wire [15:0]  m_armmusid,
    output reg          m_arvalid,
    input  wire         m_arready,

    input  wire [4:0]   m_rid,
    input  wire [255:0] m_rdata,
    input  wire [1:0]   m_rresp,
    input  wire         m_rlast,
    input  wire [7:0]   m_ruser,
    input  wire         m_rvalid,
    output reg          m_rready
);
    localparam [31:0] SMMU_SID_RAW = `FES_DE25_COHERENT_ARENA_SMMU_STREAM_ID;
    localparam [15:0] SMMU_SID     = SMMU_SID_RAW[15:0];

    // Fixed ACE5-Lite coherent attributes matching Agilex 5 altera_ace5lite_cache_coherency_translator.
    assign m_awdomain      = 2'b10;      // Outer Shareable (snoops Agilex 5 CCU + DSU)
    assign m_awsnoop       = 4'b0000;    // WriteUnique
    assign m_awlen         = 8'd1;       // 2 beats x 32 B = 64 B cache line
    assign m_awsize        = 3'b101;     // 32 bytes/beat
    assign m_awburst       = 2'b01;      // INCR
    assign m_awlock        = 1'b0;
    assign m_awcache       = 4'b1111;    // Write-Back Read/Write-Allocate
    assign m_awprot        = 3'b011;     // Privileged, Non-Secure, Data
    assign m_awqos         = 4'd0;
    assign m_awregion      = 4'd0;
    assign m_awstashnid    = 11'd0;
    assign m_awstashniden  = 1'b0;
    assign m_awstashlpid   = 5'd0;
    assign m_awstashlpiden = 1'b0;
    assign m_awatop        = 6'd0;
    assign m_awuser        = 8'h0c;
    assign m_awmmusecsid   = 1'b0;       // Non-Secure stream ID
    assign m_awmmusid      = SMMU_SID;
    assign m_wstrb         = 32'hffff_ffff;
    assign m_wuser         = 8'h00;

    assign m_ardomain      = 2'b10;      // Outer Shareable (snoops Agilex 5 CCU + DSU)
    assign m_arsnoop       = 4'b0000;    // ReadOnce (legal on ACE5-Lite; no snoop channel)
    assign m_arlen         = 8'd1;       // 2 beats x 32 B = 64 B cache line
    assign m_arsize        = 3'b101;     // 32 bytes/beat
    assign m_arburst       = 2'b01;      // INCR
    assign m_arlock        = 1'b0;
    assign m_arcache       = 4'b1111;    // Write-Back Read/Write-Allocate
    assign m_arprot        = 3'b011;     // Privileged, Non-Secure, Data
    assign m_arqos         = 4'd0;
    assign m_arregion      = 4'd0;
    assign m_aruser        = 8'h0c;
    assign m_armmusecsid   = 1'b0;       // Non-Secure stream ID
    assign m_armmusid      = SMMU_SID;

    wire        grant_valid;
    wire [31:0] grant_base;
    wire [31:0] grant_span;
    wire        fault_clear;
    reg         fault_no_grant;
    reg         fault_outside;
    reg         fault_response;
    reg         doorbell_pulse;

    localparam [3:0] ST_IDLE     = 4'd0;
    localparam [3:0] ST_WR_FILL0 = 4'd1;
    localparam [3:0] ST_WR_BEAT0 = 4'd2;
    localparam [3:0] ST_WR_FILL1 = 4'd3;
    localparam [3:0] ST_WR_BEAT1 = 4'd4;
    localparam [3:0] ST_WR_ADDR  = 4'd5;
    localparam [3:0] ST_WR_RESP  = 4'd6;
    localparam [3:0] ST_RD_ADDR  = 4'd7;
    localparam [3:0] ST_RD_DATA  = 4'd8;
    localparam [3:0] ST_RD_DRAIN = 4'd9;

    reg [3:0]   state;
    reg         active_doorbell;
    reg         active_beat;
    reg         active_rlast;
    reg         active_fault;
    reg [2:0]   word_idx;
    reg [255:0] beat_buf;
    reg         aw_done;

    assign m_wdata   = beat_buf;
    assign buf_addr  = {active_beat, word_idx};
    assign buf_we    = (state == ST_RD_DRAIN);
    assign buf_wdata = beat_buf[31:0];

    wire core_drained = (state == ST_IDLE) && !m_rvalid && !m_bvalid;
    wire core_held    = core_hold && core_drained;
    assign req_ready  = (state == ST_IDLE) && !core_hold && !m_rvalid && !m_bvalid;

    // Bounds check: 64-byte aligned, [offset, offset + 64) <= grant_span.
    wire [32:0] req_end = {1'b0, req_offset} + 33'd64;
    wire req_aligned    = (req_offset[5:0] == 6'd0);
    wire req_in_bounds  = req_aligned && (req_end <= {1'b0, grant_span});
    wire [31:0] req_pa  = grant_base + req_offset;

    always @(posedge core_clk or negedge core_reset_n) begin
        if (!core_reset_n) begin
            state              <= ST_IDLE;
            active_doorbell    <= 1'b0;
            active_beat        <= 1'b0;
            active_rlast       <= 1'b0;
            active_fault       <= 1'b0;
            word_idx           <= 3'd0;
            beat_buf           <= 256'd0;
            aw_done            <= 1'b0;
            rsp_valid          <= 1'b0;
            rsp_fault          <= 1'b0;
            aw_handshake_pulse <= 1'b0;
            doorbell_pulse     <= 1'b0;
            fault_no_grant     <= 1'b0;
            fault_outside      <= 1'b0;
            fault_response     <= 1'b0;
            m_awid             <= 5'd0;
            m_awaddr           <= 32'd0;
            m_awvalid          <= 1'b0;
            m_wlast            <= 1'b0;
            m_wvalid           <= 1'b0;
            m_bready           <= 1'b0;
            m_arid             <= 5'd0;
            m_araddr           <= 32'd0;
            m_arvalid          <= 1'b0;
            m_rready           <= 1'b0;
        end else begin
            rsp_valid          <= 1'b0;
            rsp_fault          <= 1'b0;
            aw_handshake_pulse <= 1'b0;
            doorbell_pulse     <= 1'b0;

            if (fault_clear) begin
                fault_no_grant <= 1'b0;
                fault_outside  <= 1'b0;
                fault_response <= 1'b0;
            end

            case (state)
                ST_IDLE: begin
                    m_awvalid <= 1'b0;
                    m_wvalid  <= 1'b0;
                    // Single-outstanding ACE5-Lite manager: no legal B or R response
                    // can arrive while idle. Keep ready asserted here to silently drain
                    // any stale beats left in the fpga2hps bridge FIFO after release,
                    // and hold off accepting a new request until both channels are empty.
                    m_bready  <= 1'b1;
                    m_arvalid <= 1'b0;
                    m_rready  <= 1'b1;
                    if (req_valid && !core_hold && !m_rvalid && !m_bvalid) begin
                        if (!grant_valid) begin
                            fault_no_grant <= 1'b1;
                            rsp_valid      <= 1'b1;
                            rsp_fault      <= 1'b1;
                        end else if (!req_in_bounds) begin
                            fault_outside  <= 1'b1;
                            rsp_valid      <= 1'b1;
                            rsp_fault      <= 1'b1;
                        end else if (req_write) begin
                            active_doorbell <= req_doorbell;
                            active_beat     <= 1'b0;
                            word_idx        <= 3'd0;
                            m_awid          <= 5'd0;
                            m_awaddr        <= req_pa;
                            m_bready        <= 1'b0;
                            m_rready        <= 1'b0;
                            aw_done         <= 1'b0;
                            state           <= ST_WR_FILL0;
                        end else begin
                            active_beat  <= 1'b0;
                            active_rlast <= 1'b0;
                            active_fault <= 1'b0;
                            m_arid       <= 5'd0;
                            m_araddr     <= req_pa;
                            m_arvalid    <= 1'b1;
                            m_bready     <= 1'b0;
                            m_rready     <= 1'b0;
                            state        <= ST_RD_ADDR;
                        end
                    end
                end

                ST_WR_FILL0: begin
                    beat_buf <= {buf_rdata, beat_buf[255:32]};
                    if (word_idx == 3'd7) begin
                        word_idx  <= 3'd0;
                        m_awvalid <= 1'b1;
                        m_wlast   <= 1'b0;
                        m_wvalid  <= 1'b1;
                        m_bready  <= 1'b1;
                        state     <= ST_WR_BEAT0;
                    end else begin
                        word_idx <= word_idx + 3'd1;
                    end
                end

                ST_WR_BEAT0: begin
                    if (m_awvalid && m_awready) begin
                        m_awvalid          <= 1'b0;
                        aw_done            <= 1'b1;
                        aw_handshake_pulse <= 1'b1;
                    end
                    if (m_wvalid && m_wready) begin
                        m_wvalid    <= 1'b0;
                        active_beat <= 1'b1;
                        word_idx    <= 3'd0;
                        state       <= ST_WR_FILL1;
                    end
                end

                ST_WR_FILL1: begin
                    if (m_awvalid && m_awready) begin
                        m_awvalid          <= 1'b0;
                        aw_done            <= 1'b1;
                        aw_handshake_pulse <= 1'b1;
                    end
                    beat_buf <= {buf_rdata, beat_buf[255:32]};
                    if (word_idx == 3'd7) begin
                        word_idx <= 3'd0;
                        m_wlast  <= 1'b1;
                        m_wvalid <= 1'b1;
                        state    <= ST_WR_BEAT1;
                    end else begin
                        word_idx <= word_idx + 3'd1;
                    end
                end

                ST_WR_BEAT1: begin
                    if (m_awvalid && m_awready) begin
                        m_awvalid          <= 1'b0;
                        aw_done            <= 1'b1;
                        aw_handshake_pulse <= 1'b1;
                    end
                    if (m_wvalid && m_wready) begin
                        m_wvalid <= 1'b0;
                        m_wlast  <= 1'b0;
                        if (aw_done || (m_awvalid && m_awready)) begin
                            state <= ST_WR_RESP;
                        end else begin
                            state <= ST_WR_ADDR;
                        end
                    end
                end

                ST_WR_ADDR: begin
                    if (m_awvalid && m_awready) begin
                        m_awvalid          <= 1'b0;
                        aw_done            <= 1'b1;
                        aw_handshake_pulse <= 1'b1;
                        state              <= ST_WR_RESP;
                    end
                end

                ST_WR_RESP: begin
                    if (m_bvalid && m_bready) begin
                        m_bready <= 1'b0;
                        if (m_bresp != 2'b00) begin
                            fault_response <= 1'b1;
                            rsp_fault      <= 1'b1;
                        end else if (active_doorbell) begin
                            doorbell_pulse <= 1'b1;
                        end
                        rsp_valid <= 1'b1;
                        state     <= ST_IDLE;
                    end
                end

                ST_RD_ADDR: begin
                    if (m_arvalid && m_arready) begin
                        m_arvalid <= 1'b0;
                        m_rready  <= 1'b1;
                        state     <= ST_RD_DATA;
                    end
                end

                ST_RD_DATA: begin
                    if (m_rvalid && m_rready) begin
                        if (m_rresp != 2'b00) begin
                            fault_response <= 1'b1;
                            active_fault   <= 1'b1;
                        end
                        beat_buf     <= m_rdata;
                        active_rlast <= m_rlast;
                        m_rready     <= 1'b0;
                        word_idx     <= 3'd0;
                        state        <= ST_RD_DRAIN;
                    end
                end

                ST_RD_DRAIN: begin
                    beat_buf <= {32'd0, beat_buf[255:32]};
                    if (word_idx == 3'd7) begin
                        word_idx <= 3'd0;
                        if (active_rlast || active_beat) begin
                            rsp_fault <= active_fault;
                            rsp_valid <= 1'b1;
                            state     <= ST_IDLE;
                        end else begin
                            active_beat <= 1'b1;
                            m_rready    <= 1'b1;
                            state       <= ST_RD_DATA;
                        end
                    end else begin
                        word_idx <= word_idx + 3'd1;
                    end
                end

                default: state <= ST_IDLE;
            endcase
        end
    end

    fes_de25_coherent_arena_control u_ctrl (
        .clk_sys            (clk_sys),
        .reset_n            (reset_n),
        .address            (avs_address),
        .read               (avs_read),
        .write              (avs_write),
        .byteenable         (avs_byteenable),
        .writedata          (avs_writedata),
        .readdata           (avs_readdata),
        .readdatavalid      (avs_readdatavalid),
        .writeresponsevalid (avs_writeresponsevalid),
        .response           (avs_response),
        .waitrequest        (avs_waitrequest),
        .core_clk           (core_clk),
        .core_reset_n       (core_reset_n),
        .grant_valid        (grant_valid),
        .grant_base         (grant_base),
        .grant_span         (grant_span),
        .fault_clear        (fault_clear),
        .core_drained       (core_drained),
        .core_held          (core_held),
        .fault_no_grant     (fault_no_grant),
        .fault_outside      (fault_outside),
        .fault_response     (fault_response),
        .doorbell_pulse     (doorbell_pulse)
    );
endmodule
