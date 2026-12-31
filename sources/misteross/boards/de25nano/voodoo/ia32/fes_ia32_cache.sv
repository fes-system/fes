// SPDX-License-Identifier: GPL-3.0-or-later
// Private write-back L1 for the flat 32 MiB address space. A request
// starts with a single-cycle pulse. The client owns the port up to done.
// A miss transfers a whole aligned 32-byte line across the clock boundary.
module fes_ia32_cache (
    input logic clk, reset, sweep,
    input logic [11:0] sweep_index,
    input logic start, write, cancel,
    input fes_ia32_pkg::width_t width,
    input logic [24:0] address,
    input logic [63:0] wdata,
    output logic done, missed,
    output logic [63:0] rdata,
    output logic [255:0] line,
    output logic request, store,
    output logic [19:0] block,
    output logic [255:0] payload,
    input logic ack,
    input logic [255:0] reply
);
    import fes_ia32_pkg::*;
    typedef enum logic [2:0] {IDLE, LOOK, EVICT, REFILL, RETRY} state_t;
    state_t state;
    typedef struct packed {logic valid, dirty; logic [7:0] tag;} tag_t;
    (* ramstyle = "M20K, no_rw_check" *) tag_t tags [4096];
    (* ramstyle = "M20K, no_rw_check" *) logic [255:0] data [4096];
    tag_t tag;
    function automatic logic [11:0] set_of(input logic [19:0] a);
        return a[11:0] ^ {4'd0,a[19:12]};
    endfunction
    function automatic logic [7:0] lanes(input width_t size);
        case (size)
            BYTE: return 8'h01; WORD: return 8'h03;
            DWORD: return 8'h0f; QWORD: return 8'hff;
        endcase
    endfunction
    logic [19:0] current;
    logic [4:0] offset;
    logic writing, second;
    logic [39:0] strobe;
    logic [63:0] unaligned;
    wire [63:0] rotated = 64'({unaligned,unaligned} >> {~offset[2:0]+3'd1,3'b0});
    logic [63:0] lower;
    wire match = tag.valid && tag.tag == current[19:12];
    wire cross_line = |strobe[39:32] && !second;
    wire hit = state == LOOK && !cancel && match;
    assign missed = state == LOOK && !cancel && !match;
    assign done = hit && !cross_line;
    assign request = state == EVICT || state == REFILL;
    assign store = state == EVICT;
    // The folded set number and high byte uniquely identify a line.
    // Undo the fold with the victim's tag for a dirty write-back.
    wire [11:0] victim_low = set_of(current) ^ {4'd0,tag.tag};
    assign block = store ? {tag.tag,victim_low} : current;
    assign payload = line;

    wire fill = state == REFILL && ack;
    wire update = hit && writing;
    wire [11:0] ram_index = sweep ? sweep_index : set_of(current);
    wire [31:0] mask = second ? {24'b0,strobe[39:32]} : strobe[31:0];
    wire [11:0] read_index = set_of(start ? address[24:5] : current);
    always_ff @(posedge clk) begin
        if (sweep || fill || update) tags[ram_index] <= {!sweep,update,current[19:12]};
        for (int n=0; n<32; n++) begin
            if (fill || (update && mask[n]))
                data[ram_index][8*n +: 8] <= fill ? reply[8*n +: 8] : rotated[8*(n%8) +: 8];
        end
        if (start || state == RETRY) begin
            tag <= tags[read_index];
            line <= data[read_index];
        end
    end
    wire [1:0] following = offset[4:3] + 2'd1;
    wire [127:0] pair = second ? {line[63:0],lower} :
        {line[64*following +: 64],line[64*offset[4:3] +: 64]};
    assign rdata = 64'(pair >> {offset[2:0],3'b0});
    always_ff @(posedge clk) begin
        if (reset) state <= IDLE;
        else case (state)
            IDLE: if (start) begin
                current <= address[24:5];
                offset <= address[4:0];
                writing <= write;
                second <= 0;
                unaligned <= wdata;
                strobe <= {32'd0,lanes(width)} << address[4:0];
                state <= LOOK;
            end
            LOOK: if (cancel) state <= IDLE;
                else if (!match) state <= tag.valid && tag.dirty ? EVICT : REFILL;
                else if (cross_line) begin
                    second <= 1;
                    current <= current + 1'b1;
                    lower <= line[255:192];
                    state <= RETRY;
                end else state <= IDLE;
            EVICT: if (ack) state <= REFILL;
            REFILL: if (ack) state <= RETRY;
            RETRY: state <= LOOK;
            default: state <= IDLE;
        endcase
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        if (start) assert (state == IDLE && !sweep);
        if (ack) assert (request);
        if (update) assert (|mask);
    end
    // synthesis translate_on
endmodule
