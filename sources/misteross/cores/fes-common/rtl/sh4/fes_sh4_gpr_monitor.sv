// Simulation scoreboard for both GPR write ports and banked read operands.
module fes_sh4_gpr_monitor (
    input logic clk, reset, pipe_commit, gpr_decode, gpr_write_dst, gpr_write_base,
    input logic [4:0] gpr_dst_index, gpr_base_index, gpr_read_index[0:1],
    input logic [31:0] wb_value, writeback_base, gbr,
    input logic a_from_gbr, bank_one,
    input logic [31:0] r0_low, r0_high, r15, gpr_read_data[0:1],
    input logic [31:0] gpr[0:15]
);
    logic [31:0] gold[24];
    logic [31:0] expected_a,expected_b;
    logic read_seen;
    logic [4:0] old_a, old_b;
    logic used_gbr;
    initial begin
        gold = '{default: 0};
        read_seen = 0;
    end
    // A read concurrent with retirement sees the newly committed word.
    // Model the architectural destination priority independently of the
    // implementation's write-port routing and forwarding selectors.
    function automatic logic [31:0] committed(input logic [4:0] idx);
        if (gpr_write_dst && gpr_dst_index == idx)
            return wb_value;
        if (gpr_write_base && gpr_base_index == idx)
            return writeback_base;
        return gold[idx];
    endfunction
    always @(posedge clk) begin
        assert(!(gpr_decode && gpr_write_dst && gpr_write_base && gpr_dst_index != gpr_base_index));
        if (read_seen) begin
            assert(gpr_read_data[0]==(pipe_commit && !used_gbr ? committed(old_a) : expected_a));
            assert(gpr_read_data[1]==(pipe_commit ? committed(old_b) : expected_b));
        end
        assert({r0_low,r0_high,r15}=={gold[0],gold[16],gold[15]});
        for (int i=0;i<16;++i)
            assert(gpr[i]==gold[i<8 && bank_one ? i+16 : i]);
        if (gpr_decode) begin
            assert(!reset && gpr_read_index[0]<24 && gpr_read_index[1]<24);
            expected_a <= a_from_gbr ? gbr : committed(gpr_read_index[0]);
            expected_b <= committed(gpr_read_index[1]);
            old_a <= gpr_read_index[0];
            old_b <= gpr_read_index[1];
            used_gbr <= a_from_gbr;
            read_seen <= 1;
        end else if (pipe_commit) begin
            if (!used_gbr) expected_a <= committed(old_a);
            expected_b <= committed(old_b);
        end
        // Intentionally keep both accepted writes and use old store's
        // per-word dst priority, independent of hard-RAM collision veto.
        for(int i=0;i<24;++i)
            if (gpr_write_dst && gpr_dst_index==5'(i))
                gold[i] <= wb_value;
            else if (gpr_write_base && gpr_base_index==5'(i))
                gold[i] <= writeback_base;
    end
endmodule
bind fes_sh4 fes_sh4_gpr_monitor gpr_scoreboard (.*);
