// SPDX-License-Identifier: MIT
// Real-address mode LOADALL. Collect the 51 aligned words from 800h before
// changing any visible registers. This slice supports ordinary 64 KiB
// segments with independent bases and the reset interrupt table.
module fes_286_loadall (
    input wire clk, reset, enable, start,
    input wire admitted, completed, stretched,
    input wire [15:0] rdata,
    output wire request,
    output wire [23:0] address,
    output wire finish, invalid,
    output logic [3:1] msw,
    output logic [23:0] gdt_base,
    output logic [15:0] gdt_limit,
    output logic code_read_only,
    output logic [15:0] flags, ip,
    output logic [7:0][15:0] gpr,
    output logic [3:0][15:0] selector,
    output logic [3:0][23:0] seg_base
);
    // Intel's test instruction note gives 195 clocks and 51 bus cycles.
    // The positions of internal idle clocks are provisional.
    logic [7:0] clocks;
    logic [5:0] issued;
    logic bad;
    assign request = clocks != 0 && issued < 51;
    assign address = 24'h000800 + {17'd0, issued, 1'b0};
    assign finish = clocks == 1;
    assign invalid = bad;
    // A word in Tc is always the last admitted word. Its successor can
    // enter Ts on the same edge as the response.
    wire [5:0] index = issued - 6'd1;
    wire code = index == 31;
    always_ff @(posedge clk) begin
        if (reset) begin
            clocks <= 0;
            issued <= 0;
            bad <= 0;
            msw <= 0;
            gdt_base <= 0;
            gdt_limit <= 0;
            code_read_only <= 0;
            ip <= 0;
            flags <= 0;
            gpr <= 0;
            selector <= 0;
            seg_base <= 0;
        end else if (enable) begin
            if (start) begin
                clocks <= 194;
                issued <= 0;
                bad <= 0;
            end else if (clocks != 0) begin
                if (!stretched) clocks <= clocks - 1'd1;
                if (admitted) issued <= issued + 1'd1;
                if (completed) begin
                    case (index)
                        3: begin
                            if (rdata[0]) bad <= 1; // MSW.PE
                            msw <= rdata[3:1];
                        end
                        12: flags <= rdata;
                        13: ip <= rdata;
                        15,16,17,18: selector[2'(18 - index)] <= rdata;
                        19,20,21,22,23,24,25,26: gpr[3'(26 - index)] <= rdata;
                        27: seg_base[0][15:0] <= rdata;
                        30: seg_base[1][15:0] <= rdata;
                        33: seg_base[2][15:0] <= rdata;
                        36: seg_base[3][15:0] <= rdata;
                        28,31,34,37: begin
                            // Real-mode CS can also contain a writable
                            // data descriptor, as in HIMEM's move routine.
                            // A 9Ah code descriptor stays read-only.
                            // DOS 3.30 RAMDrive uses 82h for all four caches.
                            if ((rdata[15:8] & 8'hfe) != 8'h92 &&
                                rdata[15:8] != 8'h82 &&
                                !(code && (rdata[15:8] & 8'hfe) == 8'h9a)) bad <= 1;
                            if (code) code_read_only <= rdata[11];
                            case (index)
                                28: seg_base[0][23:16] <= rdata[7:0];
                                31: seg_base[1][23:16] <= rdata[7:0];
                                34: seg_base[2][23:16] <= rdata[7:0];
                                default: seg_base[3][23:16] <= rdata[7:0];
                            endcase
                        end
                        29,32,35,38: if (rdata != 16'hffff) bad <= 1;
                        39: gdt_base[15:0] <= rdata;
                        40: gdt_base[23:16] <= rdata[7:0];
                        41: gdt_limit <= rdata;
                        45: if (rdata != 0) bad <= 1; // IDTR base, then limit
                        46: if (rdata[7:0] != 0) bad <= 1;
                        47: if (rdata != 16'h03ff) bad <= 1;
                        default: ; // Reserved or unused by real mode.
                    endcase
                end
            end
        end
    end
endmodule
