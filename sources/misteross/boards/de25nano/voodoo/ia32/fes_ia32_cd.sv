// SPDX-License-Identifier: GPL-3.0-or-later
// Small DPMI service for a running protected-mode client. Handle the
// MSCDEX IOCTL input probes of a stationary data disc. No disk reads,
// real-mode code execution or arbitrary interrupt calls.
module fes_ia32_cd (
    input logic clk, reset, start,
    input logic [31:0] edi,
    output logic request, write,
    output logic [31:0] address, data,
    output fes_ia32_pkg::width_t width,
    input logic ack,
    input logic [31:0] value,
    output logic done, fault
);
    import fes_ia32_pkg::*;
    typedef enum logic [3:0] {IDLE, AX, BX, ES, HEADER, BUFFER, COMMAND,
                              STATUS, CHANNEL, COMPLETE, FLAGS, FINISH, ERROR} state_t;
    state_t state;
    logic waiting;
    logic [15:0] offset;
    logic [31:0] header, buffer_addr;
    assign fault = state == ERROR;
    assign done = state == FINISH;
    always_comb begin
        request = !waiting && state != IDLE && state != FINISH && state != ERROR;
        write = 0;
        address = edi;
        data = 0;
        width = WORD;
        case (state)
            AX: address = edi + 28;
            BX: address = edi + 16;
            ES: address = edi + 34;
            HEADER: begin address = header; width = DWORD; end
            BUFFER: begin address = header + 14; width = DWORD; end
            COMMAND: begin address = buffer_addr; width = BYTE; end
            STATUS: begin
                address = buffer_addr + 1; width = DWORD;
                write = 1; data = 32'h316;
            end
            CHANNEL: begin
                address = buffer_addr + 1; width = DWORD;
                write = 1; data = 32'h00010140;
            end
            COMPLETE: begin address = header + 3; write = 1; data = 32'h100; end
            FLAGS: begin address = edi + 32; write = 1; data = 2; end
            default: ;
        endcase
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            waiting <= 0;
        end else if (start) state <= AX;
        else if (done) state <= IDLE;
        else if (request) waiting <= 1;
        else if (ack && waiting) begin
            waiting <= 0;
            case (state)
                AX: state <= value[15:0] == 16'h1510 ? BX : ERROR;
                BX: begin offset <= value[15:0]; state <= ES; end
                ES: begin header <= {12'd0,value[15:0],4'd0}+{16'd0,offset}; state <= HEADER; end
                HEADER: state <= value[7:0] >= 26 && value[23:16] == 3 ? BUFFER : ERROR;
                BUFFER: begin
                    buffer_addr <= {12'd0,value[31:16],4'd0}+{16'd0,value[15:0]};
                    state <= COMMAND;
                end
                COMMAND: case (value[7:0])
                    6: state <= STATUS;
                    12: state <= CHANNEL;
                    default: state <= ERROR;
                endcase
                STATUS,CHANNEL: state <= COMPLETE;
                COMPLETE: state <= FLAGS;
                FLAGS: state <= FINISH;
                default: state <= ERROR;
            endcase
        end
    end
endmodule
