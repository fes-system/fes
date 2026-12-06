// SPDX-License-Identifier: GPL-3.0-or-later
// Ordered 32-bit AICA/loader access to the board SDRAM controller's BL8
// port. Keep the same 16 x 32-byte read cache as the Bank B comparison.
// Both clocks are timed from CLOCK0_50. The held request and response
// packets cross only after their synchronized control levels.
module fes_dreamcast_wave_sdram (
    input  logic clk, reset, sdram_clk, sdram_reset,
    input  logic valid, write,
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
    typedef enum logic [2:0] {IDLE, LOOKUP, WAIT_REPLY, RETURN, DRAIN} host_state_t;
    typedef enum logic [2:0] {SD_IDLE, ISSUE, READ, WRITE_ACK, WRITE_DRAIN, ACK} sd_state_t;
    host_state_t host_state;
    sd_state_t sd_state;

    logic request_level, reply_level;
    (* preserve, dont_merge *) logic [1:0] request_sync, reply_sync, initialized_sync;
    logic saved_write, active_write, second_half;
    logic [20:2] saved_word;
    logic [20:5] active_line;
    logic [3:0] saved_mask;
    logic [31:0] saved_data;
    logic [15:0] active_be;
    logic [127:0] active_wdata;
    logic [255:0] reply_packet;

    (* ramstyle = "M20K" *) logic [267:0] lines [0:15];
    logic [267:0] line_q;
    logic [15:0] valid_lines;
    logic line_valid_q;
    wire [3:0] index = saved_word[8:5];
    wire hit = line_valid_q && line_q[267:256] == saved_word[20:9];
    wire [7:0] lane = {saved_word[4:2], 5'b0};
    wire refill = host_state == WAIT_REPLY && reply_sync[1] && !saved_write;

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
        if (started) begin
            line_q <= lines[word_address[8:5]];
            line_valid_q <= valid_lines[word_address[8:5]];
        end
        if (refill)
            lines[index] <= {saved_word[20:9], reply_packet};
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            host_state <= IDLE;
            request_level <= 0;
            valid_lines <= 0;
        end else begin
            case (host_state)
                IDLE: if (started) begin
                    saved_word <= word_address;
                    saved_write <= write;
                    saved_mask <= mask;
                    saved_data <= wdata;
                    if (write)
                        valid_lines[word_address[8:5]] <= 0;
                    host_state <= LOOKUP;
                end
                LOOKUP: if (!saved_write && hit) begin
                    rdata <= line_q[{1'b0, lane}+:32];
                    host_state <= RETURN;
                end else begin
                    request_level <= 1;
                    host_state <= WAIT_REPLY;
                end
                WAIT_REPLY: if (reply_sync[1]) begin
                    request_level <= 0;
                    if (!saved_write) begin
                        valid_lines[index] <= 1;
                        rdata <= reply_packet[lane+:32];
                    end
                    host_state <= RETURN;
                end
                RETURN: host_state <= reply_sync[1] ? DRAIN : IDLE;
                DRAIN: if (!reply_sync[1]) host_state <= IDLE;
                default: host_state <= IDLE;
            endcase
        end
    end

    // One BL8 command transfers 16 bytes. A refill takes both halves of a
    // line, while a store touches only the selected word's byte lanes.
    assign req_valid = sd_state == ISSUE;
    assign req_write = active_write;
    assign req_addr = {6'b0, active_line, second_half};
    assign req_wdata = active_wdata;
    assign req_be = active_be;

    always_ff @(posedge sdram_clk) begin
        if (sdram_reset) begin
            sd_state <= SD_IDLE;
            reply_level <= 0;
        end else begin
            case (sd_state)
                SD_IDLE: if (request_sync[1] && phy_initialized) begin
                    active_line <= saved_word[20:5];
                    active_write <= saved_write;
                    active_wdata <= {4{saved_data}};
                    active_be <= {12'b0, saved_mask} << {saved_word[3:2], 2'b0};
                    second_half <= saved_write && saved_word[4];
                    sd_state <= ISSUE;
                end
                ISSUE: if (req_ready) sd_state <= active_write ? WRITE_ACK : READ;
                READ: if (rd_valid) begin
                    if (second_half) begin
                        reply_packet[255:128] <= rd_data;
                        reply_level <= 1;
                        sd_state <= ACK;
                    end else begin
                        reply_packet[127:0] <= rd_data;
                        second_half <= 1;
                        sd_state <= ISSUE;
                    end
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
