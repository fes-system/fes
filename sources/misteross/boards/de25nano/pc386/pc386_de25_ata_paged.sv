// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_de25_ata_paged.vh"

// Demand-paged ATA sector transport for DE25 486 cores on port 2's aux master
// (fes.fabric.de25-ata-paged 1.0). Replaces pc386_disk's 128 MiB DDR-resident
// image and CRC pass with an 8 KiB shared control/data region at window offset
// 0x08000000:
//
//   +0x0000  request   (FPGA -> HPS): {lba[27:0], 3'b0, op, req_seq[31:0]}
//   +0x0008  response  (HPS -> FPGA): {24'b0, status[7:0], rsp_seq[31:0]}
//   +0x1000  data      512-byte sector transfer buffer (64 x 64-bit words)
//
// Read: on word 0 of a sector (disk_address[5:0] == 0), publishes a READ
// request with monotonic nonzero req_seq, polls response every POLL_CLOCKS
// until rsp_seq == req_seq, then reads word 0 from +0x1000; words 1..63 read
// directly from +0x1000 + word*8 with no extra RPC.
//
// Write: words 0..62 write directly to +0x1000 + word*8. Word 63 writes
// +0x1000 + 63*8, reads it back as a write-ordering barrier, publishes a WRITE
// request, polls until rsp_seq == req_seq, and only then asserts disk_ready so
// pc386_ata's writer_busy and Freeze fence hold until the HPS has copied the
// sector into its delta buffer.
//
// Commit verify: zeroes +0x0000, reads it back, resets req_seq to 0 and pulses
// verify_done/verify_match without scanning an image in DDR.
module pc386_de25_ata_paged #(
    parameter integer POLL_CLOCKS = 128
) (
    input wire clk, reset,
    input wire verify,
    input wire [31:0] sectors,
    input wire [31:0] crc,
    output reg verify_done, verify_match,
    // pc386_ata's image port: 28-bit LBA + 6-bit 64-bit word index
    input wire disk_valid, disk_write,
    input wire [33:0] disk_address,
    input wire [63:0] disk_wdata,
    output wire disk_ready, disk_rvalid, disk_error,
    output wire [63:0] disk_rdata,
    // Port 2's aux master (read data on readdata)
    output reg [28:0] aux_address,
    output wire [7:0] aux_burstcount,
    output reg aux_read, aux_write,
    output reg [63:0] aux_writedata,
    output wire [7:0] aux_byteenable,
    input wire aux_waitrequest, aux_readdatavalid,
    input wire [63:0] readdata
);
    localparam [31:0] BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_DE25_ATA_PAGED_WINDOW_OFFSET;
    localparam [31:0] REQ_BYTE = BASE + `FES_DE25_ATA_PAGED_REQUEST_OFFSET;
    localparam [31:0] RSP_BYTE = BASE + `FES_DE25_ATA_PAGED_RESPONSE_OFFSET;
    localparam [31:0] DATA_BYTE = BASE + `FES_DE25_ATA_PAGED_DATA_OFFSET;
    localparam [28:0] REQ_WORD = REQ_BYTE[31:3];
    localparam [28:0] RSP_WORD = RSP_BYTE[31:3];
    localparam [28:0] DATA_WORD = DATA_BYTE[31:3];
    localparam integer POLL_BITS = POLL_CLOCKS > 1 ? $clog2(POLL_CLOCKS) : 1;
    localparam [POLL_BITS-1:0] POLL_RELOAD = POLL_BITS'(POLL_CLOCKS > 1 ? POLL_CLOCKS - 1 : 0);

    localparam [3:0]
        S_IDLE              = 4'd0,
        S_VERIFY_ZERO       = 4'd1,
        S_VERIFY_BARRIER    = 4'd2,
        S_VERIFY_WAIT       = 4'd3,
        S_DATA_READ         = 4'd4,
        S_DATA_READ_WAIT    = 4'd5,
        S_DATA_WRITE        = 4'd6,
        S_WRITE_BARRIER     = 4'd7,
        S_WRITE_BARRIER_W   = 4'd8,
        S_RPC_WRITE         = 4'd9,
        S_RPC_WAIT          = 4'd10,
        S_RPC_POLL_ISSUE    = 4'd11,
        S_RPC_POLL_WAIT     = 4'd12,
        S_WRITE_DONE        = 4'd13,
        S_RPC_ERROR         = 4'd14;

    reg [3:0] state;
    reg verify_finished;
    reg [31:0] seq;
    reg [27:0] rpc_lba;
    reg [5:0] rpc_word;
    reg rpc_op;
    reg [63:0] rpc_wdata;
    reg [POLL_BITS-1:0] poll_timer;

    wire [31:0] next_seq = (seq == 32'hffffffff) ? 32'd1 : (seq + 32'd1);

    assign aux_burstcount = 8'd1;
    assign aux_byteenable = 8'hff;
    assign disk_ready = (state == S_DATA_READ && !aux_waitrequest) ||
                        (state == S_DATA_WRITE && rpc_word != 6'd63 && !aux_waitrequest) ||
                        (state == S_WRITE_DONE) ||
                        (state == S_RPC_ERROR);
    assign disk_rvalid = (state == S_DATA_READ_WAIT) && aux_readdatavalid;
    assign disk_error = (state == S_RPC_ERROR);
    assign disk_rdata = readdata;

    always @* begin
        aux_address = DATA_WORD + {23'd0, rpc_word};
        aux_read = 1'b0;
        aux_write = 1'b0;
        aux_writedata = rpc_wdata;
        case (state)
            S_VERIFY_ZERO: begin
                aux_address = REQ_WORD;
                aux_write = 1'b1;
                aux_writedata = 64'd0;
            end
            S_VERIFY_BARRIER: begin
                aux_address = REQ_WORD;
                aux_read = 1'b1;
            end
            S_DATA_READ: begin
                aux_address = DATA_WORD + {23'd0, rpc_word};
                aux_read = 1'b1;
            end
            S_DATA_WRITE: begin
                aux_address = DATA_WORD + {23'd0, rpc_word};
                aux_write = 1'b1;
                aux_writedata = rpc_wdata;
            end
            S_WRITE_BARRIER: begin
                aux_address = DATA_WORD + 29'd63;
                aux_read = 1'b1;
            end
            S_RPC_WRITE: begin
                aux_address = REQ_WORD;
                aux_write = 1'b1;
                aux_writedata = {rpc_lba, 3'b000, rpc_op, seq};
            end
            S_RPC_POLL_ISSUE: begin
                aux_address = RSP_WORD;
                aux_read = 1'b1;
            end
            default: begin end
        endcase
    end

    always @(posedge clk) begin
        verify_done <= 1'b0;
        if (reset) begin
            state <= S_IDLE;
            verify_finished <= 1'b0;
            verify_match <= 1'b0;
            seq <= 32'd0;
            rpc_lba <= 28'd0;
            rpc_word <= 6'd0;
            rpc_op <= 1'b0;
            rpc_wdata <= 64'd0;
            poll_timer <= {POLL_BITS{1'b0}};
        end else begin
            if (!verify) verify_finished <= 1'b0;
            case (state)
                S_IDLE: begin
                    if (verify && !verify_finished && !disk_valid) begin
                        seq <= 32'd0;
                        state <= S_VERIFY_ZERO;
                    end else if (disk_valid && !disk_write) begin
                        rpc_lba <= disk_address[33:6];
                        rpc_word <= disk_address[5:0];
                        rpc_op <= 1'b0;
                        if (disk_address[5:0] == 6'd0) begin
                            seq <= next_seq;
                            state <= S_RPC_WRITE;
                        end else begin
                            state <= S_DATA_READ;
                        end
                    end else if (disk_valid && disk_write) begin
                        rpc_lba <= disk_address[33:6];
                        rpc_word <= disk_address[5:0];
                        rpc_op <= 1'b1;
                        rpc_wdata <= disk_wdata;
                        state <= S_DATA_WRITE;
                    end
                end
                S_VERIFY_ZERO: if (!aux_waitrequest) state <= S_VERIFY_BARRIER;
                S_VERIFY_BARRIER: if (!aux_waitrequest) state <= S_VERIFY_WAIT;
                S_VERIFY_WAIT: if (aux_readdatavalid) begin
                    if (verify) begin
                        verify_finished <= 1'b1;
                        verify_done <= 1'b1;
                        verify_match <= 1'b1;
                    end
                    state <= S_IDLE;
                end
                S_DATA_READ: if (!aux_waitrequest) state <= S_DATA_READ_WAIT;
                S_DATA_READ_WAIT: if (aux_readdatavalid) state <= S_IDLE;
                S_DATA_WRITE: if (!aux_waitrequest) begin
                    if (rpc_word == 6'd63) state <= S_WRITE_BARRIER;
                    else state <= S_IDLE;
                end
                S_WRITE_BARRIER: if (!aux_waitrequest) state <= S_WRITE_BARRIER_W;
                S_WRITE_BARRIER_W: if (aux_readdatavalid) begin
                    seq <= next_seq;
                    state <= S_RPC_WRITE;
                end
                S_RPC_WRITE: if (!aux_waitrequest) begin
                    poll_timer <= POLL_RELOAD;
                    state <= S_RPC_WAIT;
                end
                S_RPC_WAIT: begin
                    if (poll_timer == {POLL_BITS{1'b0}}) state <= S_RPC_POLL_ISSUE;
                    else poll_timer <= poll_timer - {{(POLL_BITS-1){1'b0}}, 1'b1};
                end
                S_RPC_POLL_ISSUE: if (!aux_waitrequest) state <= S_RPC_POLL_WAIT;
                S_RPC_POLL_WAIT: if (aux_readdatavalid) begin
                    if (readdata[31:0] == seq) begin
                        if ({24'd0, readdata[39:32]} != `FES_DE25_ATA_PAGED_STATUS_OK) state <= S_RPC_ERROR;
                        else if (rpc_op) state <= S_WRITE_DONE;
                        else state <= S_DATA_READ;
                    end else begin
                        poll_timer <= POLL_RELOAD;
                        state <= S_RPC_WAIT;
                    end
                end
                S_WRITE_DONE: state <= S_IDLE;
                S_RPC_ERROR: state <= S_IDLE;
                default: state <= S_IDLE;
            endcase
        end
    end

    wire unused = ^{sectors, crc};
endmodule
