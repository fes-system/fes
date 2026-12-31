// SPDX-License-Identifier: GPL-2.0-or-later
// The command store occupies bytes [64 MiB,128 MiB) of the granted 256 MiB
// HPS window. In application mode the setup stream ends before a fixed
// 128-byte header at 96 MiB - 128, followed by 32 MiB of guest RAM.
// The CPU owns the port only after the setup reader has finished. No
// guest address can escape this store or address a capture surface.
module fes_sst1_dma (
    input  wire clk, reset, grant_valid,
    input  wire [31:0] grant_base,
    input  wire enable, start,
    input  wire [23:0] records,
    output wire idle, fault, valid,
    output wire [63:0] word,
    input  wire ready,

    input wire cpu_request, cpu_store,
    input wire [20:0] cpu_line,
    input wire [255:0] cpu_payload,
    output wire cpu_ack,
    output wire [255:0] cpu_reply,

    // The existing guarded capture writer has priority between bursts.
    input  wire [31:0] capture_address,
    input  wire [7:0] capture_burstcount,
    input  wire [15:0] capture_byteenable,
    input  wire [127:0] capture_writedata,
    input  wire capture_write,
    output wire capture_waitrequest, capture_response,

    output wire [31:0] win_address,
    output wire [7:0] win_burstcount,
    output wire [15:0] win_byteenable,
    output wire [127:0] win_writedata,
    output wire win_read, win_write,
    input  wire win_waitrequest, win_readdatavalid, win_writeresponsevalid,
    input  wire [127:0] win_readdata,
    input  wire [1:0] win_response
);
    typedef enum logic [3:0] {IDLE, SEEK, OFFER, RECEIVE, SEND, CPU_OFFER, CPU_READ,
                              CPU_WRITE, CPU_RESPONSE} state_t;
    state_t state;
    logic [7:0] write_left;
    logic [23:0] remaining;
    logic [16:0] block_index;
    logic [31:0] address;
    logic [5:0] beats;
    logic [4:0] put;
    logic [5:0] get;
    logic cancelled;
    logic second;
    logic [127:0] lower;
    logic [4:0] outstanding, older;
    (* ramstyle = "MLAB" *) logic [127:0] buffer [32];

    // Never preempt a stalled writer, or a gap inside a write burst.
    // Once offered, a read must survive waitrequest even across hold.
    wire cpu_write = state == CPU_WRITE;
    assign win_read = state == OFFER || state == CPU_OFFER;
    wire owned = win_read || cpu_write;
    assign win_write = cpu_write || (capture_write && !win_read);
    assign capture_waitrequest = win_waitrequest || owned;
    assign win_address = owned ? address : capture_address;
    assign win_burstcount = state == OFFER ? {2'd0,beats} : owned ? 8'd2 : capture_burstcount;
    assign win_byteenable = owned ? 16'hffff : capture_byteenable;
    assign win_writedata = cpu_write ? (second ? cpu_payload[255:128] : cpu_payload[127:0]) :
                                      capture_writedata;
    // At most one CPU eviction can be in flight, in addition to the 12
    // capture writes. Return responses in acceptance order. Capture can
    // submit further bursts immediately after the second eviction beat.
    wire capture_beat = capture_write && !capture_waitrequest;
    wire [7:0] left = write_left == 0 ? capture_burstcount : write_left;
    wire evicted = cpu_write && second && !win_waitrequest;
    wire write_reply = win_writeresponsevalid && older == 0 &&
                       (state == CPU_RESPONSE || evicted);
    assign capture_response = win_writeresponsevalid && !write_reply;
    always_ff @(posedge clk) begin
        if (reset) begin
            write_left <= 0;
            outstanding <= 0;
        end else begin
            if (capture_beat) write_left <= left - 1'b1;
            outstanding <= outstanding + {4'd0,capture_beat && left == 1} - {4'd0,capture_response};
        end
        if (state == IDLE) older <= outstanding - {4'd0,capture_response};
        else if (capture_response && older != 0) older <= older - 1'b1;
    end

    // The control block only grants whole 4 KiB pages. Like capture,
    // consume just the 20 page bits of its synchronized base. The low
    // bits of the bus address belong entirely to the local block index.
    wire [19:0] page = grant_base[31:12] + {6'd1,block_index[16:3]};
    wire unused_base = ^grant_base[11:0];
    wire live = grant_valid && enable;
    wire accept = state == OFFER && !win_waitrequest;
    wire returning = win_readdatavalid && (state == RECEIVE || accept);
    wire receiving = win_readdatavalid &&
                     (state == CPU_READ || (state == CPU_OFFER && !win_waitrequest));
    wire [19:0] cpu_page = grant_base[31:12] + {6'd1,cpu_line[20:7]};
    wire bad_line = !cpu_line[20] && (cpu_store || !(&cpu_line[19:2]));
    assign cpu_ack = write_reply || (receiving && second);
    assign cpu_reply = {win_readdata,lower};
    assign idle = state == IDLE;
    assign fault = ((returning || receiving || write_reply) && win_response != 0) ||
                   (!idle && !grant_valid) || (cpu_request && live && bad_line);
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
            end else if (cpu_request && live && !bad_line && !capture_write && write_left == 0) begin
                address <= {cpu_page,cpu_line[6:0],5'd0};
                second <= 0;
                state <= cpu_store ? CPU_WRITE : CPU_OFFER;
            end
            CPU_OFFER,CPU_READ: begin
                if (!win_waitrequest) state <= CPU_READ;
                if (receiving) begin
                    if (second) state <= IDLE;
                    else begin second <= 1; lower <= win_readdata; end
                end
            end
            CPU_WRITE: if (!win_waitrequest) begin
                if (second) state <= write_reply ? IDLE : CPU_RESPONSE;
                else second <= 1;
            end
            CPU_RESPONSE: if (write_reply) state <= IDLE;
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
