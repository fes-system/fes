// SPDX-License-Identifier: MIT
`include "fes_computer.vh"

// fes.media.atapi-cd unit 3 endpoint on the mailbox's storage port
// (mister-packages docs/computer-io.md, "ATAPI CD-ROM"). DiskInfo and
// DiskControl for unit 3 are answered here; every other storage request passes
// through to the floppy/ATA chain unchanged.
//
// Unlike the floppy drives, an ATAPI CD-ROM disc lives on HPS/kit storage and
// is served by the runtime's AtapiCdService thread through the uncached RW
// window at offset 0x02000000; this endpoint only tracks unit-3 state, the
// change epoch and controller presence (cd_present = drive_attached), and
// fences DDR access via cd_busy before Prepare/Eject reply.
module pc386_atapi_media (
    input  wire         clk,
    // The mailbox's storage port
    input  wire         request,
    input  wire [6:0]   opcode,
    input  wire [7:0]   index,
    input  wire [15:0]  argument,
    output wire         response_valid,
    output wire         response_error,
    output wire [15:0]  response_data,
    // Downstream storage endpoint (pc386_floppy_media -> fes_computer_storage)
    output wire         storage_request,
    input  wire         storage_response_valid,
    input  wire         storage_response_error,
    input  wire [15:0]  storage_response_data,
    // ATAPI controller link
    output wire         cd_present,
    input  wire         cd_busy
);
    localparam [15:0] E_ARGUMENT = 16'(`FES_COMPUTER_ERROR_INVALID_ARGUMENT);
    localparam [15:0] E_STATE = 16'(`FES_COMPUTER_ERROR_INVALID_STATE);
    localparam [1:0] EMPTY = 2'(`FES_COMPUTER_MEDIA_STATE_EMPTY);
    localparam [1:0] LOADING = 2'(`FES_COMPUTER_MEDIA_STATE_LOADING);
    localparam [1:0] READY = 2'(`FES_COMPUTER_MEDIA_STATE_READY);
    localparam [31:0] MIN_BYTES = `FES_COMPUTER_ATAPI_CD_MIN_BYTES;
    localparam [31:0] MAX_BYTES = `FES_COMPUTER_ATAPI_CD_MAX_BYTES;
    localparam [6:0] OP_INFO = 7'(`FES_COMPUTER_OPCODE_DISK_INFO);
    localparam [6:0] OP_CONTROL = 7'(`FES_COMPUTER_OPCODE_DISK_CONTROL);
    localparam [6:0] OP_COMMIT = 7'(`FES_COMPUTER_OPCODE_DISK_COMMIT);
    localparam [7:0] CD_UNIT = 8'(`FES_COMPUTER_ATAPI_CD_UNIT);

    wire [7:0] unit_of = opcode == OP_CONTROL ? index : {3'd0, index[7:3]};
    wire disk_op = opcode == OP_INFO || opcode == OP_CONTROL || opcode == OP_COMMIT;
    wire mine = disk_op && (unit_of == CD_UNIT);
    assign storage_request = request && !mine;

    reg local_valid, local_error;
    reg [15:0] local_data;
    assign response_valid = local_valid || storage_response_valid;
    assign response_error = local_valid ? local_error : storage_response_error;
    assign response_data = local_valid ? local_data : storage_response_data;

    reg waiting;
    reg replied;
    wire fresh = request && mine && !replied && !waiting;

    reg drive_attached;
    reg [1:0] state;
    reg [15:0] epoch;
    assign cd_present = drive_attached;

    task reply(input err, input [15:0] data);
        begin
            local_valid <= 1'b1;
            local_error <= err;
            local_data <= data;
            replied <= 1'b1;
            waiting <= 1'b0;
        end
    endtask

    initial begin
        local_valid = 1'b0;
        local_error = 1'b0;
        local_data = 16'd0;
        waiting = 1'b0;
        replied = 1'b0;
        drive_attached = 1'b0;
        state = EMPTY;
        epoch = 16'd0;
    end

    always @(posedge clk) begin
        local_valid <= 1'b0;
        if (!request) replied <= 1'b0;

        if (waiting) begin
            if (!cd_busy) reply(1'b0, 16'd0);
        end else if (fresh) begin
            case (opcode)
                OP_INFO: begin
                    if (argument != 16'd0) reply(1'b1, E_ARGUMENT);
                    else case (index[2:0])
                        3'd0: reply(1'b0, MIN_BYTES[15:0]);
                        3'd1: reply(1'b0, MIN_BYTES[31:16]);
                        3'd2: reply(1'b0, MAX_BYTES[15:0]);
                        3'd3: reply(1'b0, MAX_BYTES[31:16]);
                        3'd4: reply(1'b0, 16'd0);
                        3'd5: reply(1'b0, {14'd0, state});
                        3'd6: reply(1'b0, {13'd0, cd_busy, 2'd0});
                        default: reply(1'b0, epoch);
                    endcase
                end
                OP_CONTROL: begin
                    if (argument > 16'(`FES_COMPUTER_DISK_CONTROL_SAVED)) reply(1'b1, E_ARGUMENT);
                    else case (argument[2:0])
                        3'(`FES_COMPUTER_DISK_CONTROL_PREPARE): begin
                            drive_attached <= 1'b1;
                            state <= LOADING;
                            waiting <= 1'b1;
                        end
                        3'(`FES_COMPUTER_DISK_CONTROL_COMMIT): begin
                            if (state != LOADING) reply(1'b1, E_STATE);
                            else begin
                                state <= READY;
                                epoch <= epoch + 16'd1;
                                reply(1'b0, 16'd0);
                            end
                        end
                        3'(`FES_COMPUTER_DISK_CONTROL_EJECT): begin
                            drive_attached <= 1'b1;
                            if (state == READY) epoch <= epoch + 16'd1;
                            state <= EMPTY;
                            waiting <= 1'b1;
                        end
                        default: reply(1'b1, E_STATE);  // Freeze, Resume, Saved not supported on CD
                    endcase
                end
                default: reply(1'b1, E_STATE);  // DiskCommit not used by ATAPI CD
            endcase
        end
    end
endmodule
