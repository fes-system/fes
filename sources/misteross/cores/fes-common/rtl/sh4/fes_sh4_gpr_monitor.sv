// Simulation scoreboard for both GPR write ports and banked read operands.
module fes_sh4_gpr_monitor (
    input logic clk, reset, gpr_decode, gpr_write_dst, gpr_write_base,
    input logic [4:0] gpr_dst_index, gpr_base_index, gpr_read_index[0:1],
    input logic [31:0] wb_value, writeback_base, gbr,
    input logic a_from_gbr, bank_one,
    input logic [31:0] r0_low, r0_high, r15, gpr_read_data[0:1],
    input logic [31:0] gpr[0:15]
);
    logic [31:0] gold[24];
    logic [31:0] expected_a,expected_b;
    logic read_seen;
    initial begin
        gold = '{default: 0};
        read_seen = 0;
    end
    always @(posedge clk) begin
        assert(!(gpr_decode && (gpr_write_dst || gpr_write_base)));
        if (read_seen) begin
            assert(gpr_read_data[0]==expected_a);
            assert(gpr_read_data[1]==expected_b);
        end
        assert({r0_low,r0_high,r15}=={gold[0],gold[16],gold[15]});
        for (int i=0;i<16;++i)
            assert(gpr[i]==gold[i<8 && bank_one ? i+16 : i]);
        if (gpr_decode) begin
            assert(!reset && gpr_read_index[0]<24 && gpr_read_index[1]<24);
            expected_a <= a_from_gbr ? gbr : gold[gpr_read_index[0]];
            expected_b <= gold[gpr_read_index[1]];
            read_seen <= 1;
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
