// SPDX-License-Identifier: GPL-3.0-or-later
// Two decoded instructions per set. Decode on the first fetch only.
// A taken transfer discards the speculative sequential lookup, including
// a late miss at the edge of the executable range.
module fes_ia32_fetch (
    input logic clk, reset, sweep,
    input logic [11:0] sweep_index,
    input logic jump, accept,
    input logic [31:0] target,
    output logic valid,
    output logic [31:0] pc, successor,
    output fes_ia32_pkg::decoded_t insn,
    output logic miss,
    input logic fill,
    input fes_ia32_pkg::decoded_t decoded
);
    import fes_ia32_pkg::*;
    typedef struct packed {
        logic valid;
        // Only the 32 MiB guest range can supply instructions.
        logic [12:0] tag;
        decoded_t d;
    } entry_t;
    function automatic logic [11:0] index(input logic [17:0] addr);
        return addr[11:0] ^ addr[17:6];
    endfunction
    logic [31:0] probing;
    logic active, victim, lru, reload;
    entry_t lines [2];
    wire [1:0] hit;
    wire select1 = hit[1] && !hit[0];
    wire available = !valid || accept;
    wire pop = available && active && !jump;
    wire lookup = jump || reload || (pop && |hit);
    wire [3:0] length = select1 ? lines[1].d.len : lines[0].d.len;
    wire [31:0] sequential = probing + {28'd0,length};
    wire [31:0] address = jump ? target : reload ? pc : sequential;
    wire [11:0] probe_index = index(address[17:0]);
    wire [11:0] write_index = sweep ? sweep_index : index(pc[17:0]);
    // Two different indices prevent a pair of instructions from
    // conflicting in both ways. Both are invertible given pc[24:12].
    // Keep the replacement bit at the first index. It is a hint only.
    wire [11:0] probe_other = address[11:0] ^ address[24:13];
    wire [11:0] write_other = sweep ? sweep_index : pc[11:0] ^ pc[24:13];
    for (genvar n=0; n<2; n++) begin : g_way
        (* ramstyle = "M20K, no_rw_check" *) entry_t cache [4096];
        assign hit[n] = lines[n].valid && lines[n].tag == probing[24:12] && ~|probing[31:25];
        always_ff @(posedge clk) begin
            if (sweep || (fill && victim == n[0]))
                cache[n == 0 ? write_index : write_other] <= {!sweep,pc[24:12],decoded};
            if (lookup) lines[n] <= cache[n == 0 ? probe_index : probe_other];
        end
    end
    (* ramstyle = "M20K, no_rw_check" *) logic recent [4096];
    logic forwarded, last_way;
    always_ff @(posedge clk) begin
        if (pop && |hit) recent[index(probing[17:0])] <= !select1;
        if (lookup) begin
            lru <= recent[probe_index];
            last_way <= !select1;
            forwarded <= pop && |hit && probe_index == index(probing[17:0]);
            probing <= address;
        end
        reload <= !reset && fill;
        if (reset) begin
            active <= 0;
            valid <= 0;
            miss <= 0;
        end else if (jump) begin
            active <= 1;
            valid <= 0;
            miss <= 0;
        end else if (fill) begin
            miss <= 0;
        end else if (reload) begin
            active <= 1;
        end else if (pop) begin
            pc <= probing;
            successor <= sequential;
            insn <= select1 ? lines[1].d : lines[0].d;
            victim <= !lines[0].valid ? 1'b0 : !lines[1].valid ? 1'b1 :
                      forwarded ? last_way : lru;
            valid <= |hit;
            active <= |hit;
            miss <= !(|hit);
        end else if (accept) valid <= 0;
    end
endmodule
