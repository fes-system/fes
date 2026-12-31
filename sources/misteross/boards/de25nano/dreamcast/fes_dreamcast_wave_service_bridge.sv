// SPDX-License-Identifier: GPL-3.0-or-later
// Ordered 32-bit AICA/loader access to the board SDRAM controller's BL8
// port. A 16-byte cache line fills in one BL8, without blocking on its neighbor.
// Both clocks are timed from CLOCK0_50. The request travels as held data.
// The response crosses in RAM, with the synchronized reply level authorizing
// the Holly read.
module fes_dreamcast_wave_service_bridge #(
    parameter bit INTEGRATED_SNOOPS = 0
) (
    input  logic clk, reset, sdram_clk, sdram_reset,
    input logic group_accept,group_retire,
    input logic [16:0] group_accept_line,group_retire_line,
    input  logic valid, write, no_fill,
    input logic demand_fill,
    input logic [20:2] demand_fill_word,
    input logic [127:0] demand_fill_data,
    input  logic [20:2] word_address,
    input  logic [3:0] mask,
    input  logic [31:0] wdata,
    output logic started, done, idle, initialized,
    output logic [31:0] rdata,
    input  logic phy_initialized,
    output logic req_valid, req_write,
    output logic [22:0] req_addr,
    output logic [127:0] req_wdata,
    output logic [15:0] req_be,
    input  logic req_ready, rd_valid, wr_ack, phy_busy,
    input  logic [127:0] rd_data
);
    typedef enum logic [2:0] {IDLE, LOOKUP, WAIT_REPLY, READ_REPLY, RETURN, DRAIN} host_state_t;
    typedef enum logic [2:0] {SD_IDLE, ISSUE, READ, WRITE_ACK, WRITE_DRAIN, ACK} sd_state_t;
    host_state_t host_state;
    sd_state_t sd_state;

    logic request_level, reply_level;
    (* preserve, dont_merge *) logic [1:0] request_sync, reply_sync, initialized_sync;
    // Keep the 56-bit request registered at the clock boundary. Moving
    // the hold mux past these flops puts the host controls on every
    // SDRAM payload path and obscures the per-bit launch in TimeQuest.
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic saved_write;
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic [20:2] saved_word;
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic [3:0] saved_mask;
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *) logic [31:0] saved_data;
    logic active_write, saved_no_fill;
    logic [20:4] active_line;
    logic [15:0] active_be;
    logic [127:0] active_wdata;
    // One transaction is outstanding. The SDRAM address and its held
    // Holly copy select the same slot. The reply level stays high until
    // the read port has sampled that slot and the request is released.
    (* ramstyle = "M20K,no_rw_check" *) logic [127:0] reply_lines [0:15];
    logic [127:0] reply_q;
    wire read_reply = !reset && host_state == WAIT_REPLY && reply_sync[1] && !saved_write;
    always_ff @(posedge sdram_clk)
        if (!sdram_reset && sd_state == READ && rd_valid)
            reply_lines[active_line[7:4]] <= rd_data;
    always_ff @(posedge clk)
        if (read_reply)
            reply_q <= reply_lines[saved_word[7:4]];

    localparam int CACHE_BITS = 7, TAG_BITS = 17 - CACHE_BITS;
    (* ramstyle = "M20K" *) logic [127+TAG_BITS:0] lines [0:(1<<CACHE_BITS)-1];
    logic [127+TAG_BITS:0] line_q;
    logic [(1<<CACHE_BITS)-1:0] valid_lines;
    // The request and the validity bitmap both sample the acceptance
    // edge. Select the saved index in LOOKUP, keeping the incoming address
    // and arbitration out of the validity read mux. An invalidation on
    // the acceptance edge still takes effect after this read snapshot.
    (* altera_attribute = "-name ALLOW_REGISTER_RETIMING OFF" *)
    logic [(1<<CACHE_BITS)-1:0] valid_snapshot;
    wire [CACHE_BITS-1:0] index = saved_word[4+:CACHE_BITS];
    wire line_valid_q = valid_snapshot[index];
    wire hit = line_valid_q && line_q[127+TAG_BITS:128] == saved_word[20:4+CACHE_BITS];
    wire [6:0] lane = {saved_word[3:2], 5'b0};
    // Reserve validity at the original acknowledgement edge. No new
    // lookup can start before READ_REPLY writes the line. An invalidation
    // on either edge must win over the refill.
    wire refill = read_reply && !saved_no_fill;

    // The local port serves one of demand-fill in IDLE, store
    // invalidation in LOOKUP or refill in WAIT_REPLY. At the same
    // edge, the independent group invalidations retain priority.
    wire remove_cached_store = host_state == LOOKUP && saved_write && hit;
    wire [CACHE_BITS-1:0] update_pos = demand_fill ?
                                      demand_fill_word[4+:CACHE_BITS] : index;
    wire [CACHE_BITS-1:0] accept_pos = group_accept_line[CACHE_BITS-1:0];
    wire [CACHE_BITS-1:0] retire_pos = group_retire_line[CACHE_BITS-1:0];
    wire edit = demand_fill || refill || remove_cached_store;
    wire [7:0] edit_rows = {7'b0, edit} << update_pos[6:4];
    wire [15:0] edit_cols = 16'd1 << update_pos[3:0];

    // In the integrated combiner both events may concern different
    // halves of one aligned unit. Standalone callers can name unrelated
    // lines, so decode their rows independently.
    wire [7:0] group_rows;
    wire [15:0] group_cols;
    wire [7:0] retire_rows;
    wire [15:0] retire_cols;
    if (INTEGRATED_SNOOPS) begin : combined
        wire [2:0] group_hi = group_accept ? accept_pos[6:4] : retire_pos[6:4];
        assign group_rows = 8'd1 << group_hi;
        assign group_cols = ({15'b0, group_accept} << accept_pos[3:0]) |
                            ({15'b0, group_retire} << retire_pos[3:0]);
        assign retire_rows = 0;
        assign retire_cols = 0;
`ifndef SYNTHESIS
        always_ff @(posedge clk)
            if (!reset && group_accept && group_retire)
                assert (group_accept_line[16:1] == group_retire_line[16:1]);
`endif
    end else begin : independent
        assign group_rows = {7'b0, group_accept} << accept_pos[6:4];
        assign group_cols = 16'd1 << accept_pos[3:0];
        assign retire_rows = {7'b0, group_retire} << retire_pos[6:4];
        assign retire_cols = 16'd1 << retire_pos[3:0];
    end
    for (genvar n = 0; n < 128; n++) begin : gen_vrow
        wire update = edit_rows[n/16] && edit_cols[n%16];
        wire clear = (group_rows[n/16] && group_cols[n%16]) ||
                     (retire_rows[n/16] && retire_cols[n%16]);
        always_ff @(posedge clk) begin
            if (reset) valid_lines[n] <= 0;
            else valid_lines[n] <= !clear && (update ? !remove_cached_store : valid_lines[n]);
        end
    end

    assign initialized = initialized_sync[1];
    assign idle = host_state == IDLE && !reply_sync[1];
    assign started = !reset && idle && initialized && valid;
    assign done = !reset && host_state == RETURN;

    // The local state machines own reset, not the input of the sampling
    // flops. The controller's initialization keeps both sides idle while
    // the two-stage samplers settle after power-up or reset.
    always_ff @(posedge clk) begin
        reply_sync <= {reply_sync[0], reply_level};
        initialized_sync <= {initialized_sync[0], phy_initialized};
    end
    always_ff @(posedge sdram_clk)
        request_sync <= {request_sync[0], request_level};

    always_ff @(posedge clk) begin
        valid_snapshot <= valid_lines;
        if (started)
            line_q <= lines[word_address[4+:CACHE_BITS]];
        if (!reset && host_state == READ_REPLY && !saved_no_fill)
            lines[index] <= {saved_word[20:4+CACHE_BITS], reply_q};
        else if(demand_fill)
            lines[demand_fill_word[4+:CACHE_BITS]] <= {demand_fill_word[20:4+CACHE_BITS],demand_fill_data};
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            host_state <= IDLE;
            request_level <= 0;
        end else begin
            if(demand_fill) begin
                assert(idle && !valid && !refill);
            end
            case (host_state)
                IDLE: if (started) begin
                    saved_word <= word_address;
                    saved_write <= write;
                    saved_no_fill <= no_fill;
                    saved_mask <= mask;
                    saved_data <= wdata;
                    host_state <= LOOKUP;
                end
                // All stores still visit SDRAM. A serialized store invalidates
                // only the actual cached line, not another tagged resident.
                LOOKUP: if (!saved_write && hit) begin
                    rdata <= line_q[{1'b0, lane}+:32];
                    host_state <= RETURN;
                end else begin
                    request_level <= 1;
                    host_state <= WAIT_REPLY;
                end
                WAIT_REPLY: if (reply_sync[1]) begin
                    request_level <= 0;
                    host_state <= saved_write ? RETURN : READ_REPLY;
                end
                READ_REPLY: begin
                    rdata <= reply_q[lane+:32];
                    host_state <= RETURN;
                end
                RETURN: host_state <= reply_sync[1] ? DRAIN : IDLE;
                DRAIN: if (!reply_sync[1]) host_state <= IDLE;
                default: host_state <= IDLE;
            endcase
        end
    end

    // One BL8 transfers one entire 16-byte line. Writes still select bytes.
    assign req_valid = sd_state == ISSUE;
    assign req_write = active_write;
    assign req_addr = {6'b0, active_line};
    assign req_wdata = active_wdata;
    assign req_be = active_be;

    always_ff @(posedge sdram_clk) begin
        if (sdram_reset) begin
            sd_state <= SD_IDLE;
            reply_level <= 0;
        end else begin
            case (sd_state)
                SD_IDLE: if (request_sync[1] && phy_initialized) begin
                    active_line <= saved_word[20:4];
                    active_write <= saved_write;
                    active_wdata <= {4{saved_data}};
                    active_be <= {12'b0, saved_mask} << {saved_word[3:2], 2'b0};
                    sd_state <= ISSUE;
                end
                ISSUE: if (req_ready) sd_state <= active_write ? WRITE_ACK : READ;
                READ: if (rd_valid) begin
                    reply_level <= 1;
                    sd_state <= ACK;
                end
                WRITE_ACK: if (wr_ack) sd_state <= WRITE_DRAIN;
                WRITE_DRAIN: if (!phy_busy) begin
                    reply_level <= 1;
                    sd_state <= ACK;
                end
                ACK: if (!request_sync[1]) begin
                    reply_level <= 0;
                    sd_state <= SD_IDLE;
                end
                default: sd_state <= SD_IDLE;
            endcase
        end
    end
endmodule
