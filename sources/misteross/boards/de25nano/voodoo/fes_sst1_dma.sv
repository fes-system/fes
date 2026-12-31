// SPDX-License-Identifier: GPL-2.0-or-later
// The command store occupies bytes [64 MiB,128 MiB) of the granted 256 MiB
// HPS window. Only the record count comes from the feeder. One aligned
// burst in flight, with space for every response even when the FIFO stops.
module fes_sst1_dma (
    input  wire clk, reset, grant_valid,
    input  wire [31:0] grant_base,
    input  wire enable, start,
    input  wire [23:0] records,
    output wire idle, fault, valid,
    output wire [63:0] word,
    input  wire ready,

    // The existing guarded capture writer has priority between bursts.
    input  wire [31:0] capture_address,
    input  wire [7:0] capture_burstcount,
    input  wire [15:0] capture_byteenable,
    input  wire capture_write,
    output wire capture_waitrequest,

    output wire [31:0] win_address,
    output wire [7:0] win_burstcount,
    output wire [15:0] win_byteenable,
    output wire win_read, win_write,
    input  wire win_waitrequest, win_readdatavalid,
    input  wire [127:0] win_readdata,
    input  wire [1:0] win_response
);
    typedef enum logic [2:0] {IDLE, SEEK, OFFER, RECEIVE, SEND} state_t;
    state_t state;
    logic [7:0] write_left;
    logic [23:0] remaining;
    logic [16:0] block_index;
    logic [31:0] address;
    logic [5:0] beats;
    logic [4:0] put;
    logic [5:0] get;
    logic cancelled;
    (* ramstyle = "MLAB" *) logic [127:0] buffer [32];

    // Never preempt a stalled writer, or a gap inside a write burst.
    // Once offered, a read must survive waitrequest even across hold.
    assign win_read = state == OFFER;
    assign win_write = capture_write && !win_read;
    assign capture_waitrequest = win_waitrequest || win_read;
    assign win_address = win_read ? address : capture_address;
    assign win_burstcount = win_read ? {2'd0,beats} : capture_burstcount;
    assign win_byteenable = win_read ? 16'hffff : capture_byteenable;
    always_ff @(posedge clk) begin
        if (reset) write_left <= 0;
        else if (win_write && !win_waitrequest)
            write_left <= (write_left == 0 ? capture_burstcount : write_left) - 1'b1;
    end

    // The control block only grants whole 4 KiB pages. Like capture,
    // consume just the 20 page bits of its synchronized base. The low
    // bits of the bus address belong entirely to the local block index.
    wire [19:0] page = grant_base[31:12] + {6'd1,block_index[16:3]};
    wire unused_base = ^grant_base[11:0];
    wire live = grant_valid && enable;
    wire accept = win_read && !win_waitrequest;
    wire returning = win_readdatavalid && (state == RECEIVE || accept);
    assign idle = state == IDLE;
    assign fault = (returning && win_response != 0) || (!idle && !grant_valid);
    assign valid = state == SEND && live;
    wire [127:0] pair = buffer[get[5:1]];
    assign word = get[0] ? pair[127:64] : pair[63:0];

    // Each block starts on a 512-byte boundary, so even the last rounded
    // pair fits in the same 4 KiB page. Never deliver its padding record.
    always_ff @(posedge clk) begin
        if (returning) buffer[put] <= win_readdata;
        case (state)
            IDLE: if (start && live && records != 0 && records <= 24'h800000) begin
                remaining <= records;
                block_index <= 0;
                state <= SEEK;
            end
            SEEK: begin
                if (!live) state <= IDLE;
                else if (!capture_write && write_left == 0) begin
                    address <= {page,block_index[2:0],9'd0};
                    beats <= remaining >= 64 ? 6'd32 : remaining[6:1] + {5'd0,remaining[0]};
                    put <= 0;
                    get <= 0;
                    cancelled <= 0;
                    state <= OFFER;
                end
            end
            OFFER, RECEIVE: begin
                if (!live || fault) cancelled <= 1;
                if (accept) state <= RECEIVE;
                if (returning) begin
                    put <= put + 1'b1;
                    if ({1'b0,put} + 1'b1 == beats)
                        state <= cancelled || !live || fault ? IDLE : SEND;
                end
            end
            SEND: begin
                if (!live) state <= IDLE;
                else if (ready) begin
                    remaining <= remaining - 1'b1;
                    get <= get + 1'b1;
                    if (remaining == 1) state <= IDLE;
                    else if (&get) begin
                        block_index <= block_index + 1'b1;
                        state <= SEEK;
                    end
                end
            end
            default: state <= IDLE;
        endcase
        // Reset only the FSM. The indices are initialized at each offer,
        // before any response or FIFO push. Do not gate their enables
        // with board reset. A soft hold still drains through RECEIVE.
        if (reset) state <= IDLE;
    end
endmodule
