module gapc_cpu_roles (
    input logic core_reset,commit,asleep,fp_pending,sq_pending,fetch_wait,
    input logic cpu_bus_active,bus_fetch,bus_sq,
    input logic [2:0] mem_region,
    input logic take_interrupt,nmi_ready,
    output logic [6:0] raw_roles,
    output logic irq_take,sleep_exit
);
    // The selected SQ winner can drain to WRAM. Only a TA-directed drain
    // participates in sq_pending, so don't exclude a WRAM write from this role.
    wire owned_data = cpu_bus_active && (bus_sq || !bus_fetch);
    wire wram = owned_data && mem_region==3'b011;
    // Do not call any other external address a *selected peripheral*
    // absent actual bram_system target/owner and its handshake.
    assign raw_roles = !core_reset ? {commit,asleep,fp_pending,sq_pending,wram,1'b0,fetch_wait} : '0;
    assign irq_take = !core_reset && take_interrupt && !nmi_ready;
    assign sleep_exit = !core_reset && asleep && take_interrupt;
endmodule

// Decode only the instruction captured by the SH-4 observer at EXECUTE.
// The joined role qualifies the wait later, including both FTRV row pairs.
module gapc_sh4_fp_opcode (
    input logic [15:0] ir,
    output logic [3:0] code
);
    always_comb casez (ir)
        16'hf?7d: code=0; // FSRRA
        16'hf1fd,16'hf5fd,16'hf9fd,16'hfdfd: code=1; // FTRV
        16'hf?ed: code=2; // FIPR
        16'hf??e: code=3; // FMAC
        16'hf??2: code=4; // FMUL
        16'hf??0: code=5; // FADD
        16'hf??1: code=6; // FSUB
        16'hf??3: code=7; // FDIV
        16'hf?6d: code=8; // FSQRT
        16'hf0fd,16'hf2fd,16'hf4fd,16'hf6fd,
        16'hf8fd,16'hfafd,16'hfcfd,16'hfefd: code=9; // FSCA
        16'hf??4,16'hf??5: code=10; // FCMP
        16'hf?2d: code=11; // FLOAT
        16'hf?3d: code=12; // FTRC
        16'hf?ad: code=13; // FCNVSD
        16'hf?bd: code=14; // FCNVDS
        default: code=15;
    endcase
endmodule

// The stock City Escape polling path has 18 local PCs and two instructions
// in a shared helper. Only its call returning to 8c12cba0 belongs here.
module gapc_callback_pc (
    input logic [31:0] pc, pr,
    output logic [1:0] kind
);
    always_comb begin
        kind=0;
        if (pc==32'h8c12cb98) kind=2;
        else if ((!pc[0] && pc inside {[32'h8c12cb9a:32'h8c12cbb2],[32'h8c12cbb8:32'h8c12cbbe]}) ||
                 (pc inside {32'h8c12bf50,32'h8c12bf52} && pr==32'h8c12cba0))
            kind=1;
    end
endmodule

module gapc_abort_role (
    input  logic cpu_abort,
    input  logic [2:0] pvr_soft_reset,
    output logic abort
);
    // Bit 0 resets the TA list builder, not the pending START, active
    // raster or framebuffer writer. Retail games use it between frames.
    wire unused_ta_reset = pvr_soft_reset[0];
    assign abort = cpu_abort || (|pvr_soft_reset[2:1]);
endmodule

// Exclusive joined CPU slot. The physical phase is meaningful only on the
// actual CPU-owned adapter offer or on the token captured at its grant.
module gapc_wram_class (
    input  logic [6:0] cpu_roles,
    input  logic [5:0] cpu_wram, // decode/execute, seen first logical response, token, kind
    input  logic [2:0] wram_phase,
    input  logic [3:0] wram_tag,
    output logic [4:0] bucket,
    output logic bad,
    output logic [4:0] mismatch
);
    wire [2:0] kind=cpu_wram[2:0];
    wire is_read=kind inside {3'd1,3'd2};
    wire is_write=kind inside {3'd3,3'd4};
    assign mismatch = {cpu_roles[2] && !(kind inside {3'd2,3'd3,3'd4}),
                       (is_read && wram_phase==3) || (is_write && wram_phase==7),
                       wram_phase!=0 && !is_read && !is_write,
                       wram_phase!=0 && wram_tag!=cpu_wram[3:0],
                       wram_phase==5};
    assign bad = |mismatch;
    always_comb begin
        if      (cpu_roles[6]) bucket=0; // retire
        else if (cpu_roles[5]) bucket=1; // sleep
        else if (cpu_roles[4]) bucket=2; // FP wait
        else if (cpu_roles[3]) bucket=3; // SQ wait
        else if (cpu_roles[2]) begin
            case (kind)
                2: case (wram_phase) // Operand read
                    1: bucket=14;    // pregrant
                    2: bucket=15;    // address
                    4: bucket=16;    // accepted AR to first R
                    6: bucket=17;    // physical R to first adapter word
                    7: bucket=18;    // adapter word tail
                    default: bucket=cpu_wram[4] ? 5'd19 : 5'd13;
                endcase
                3: case (wram_phase) // An actual dirty operand-cache victim
                    1: bucket=21;
                    2: bucket=22;
                    3: bucket=23;
                    4: bucket=24;
                    6: bucket=25;
                    default: bucket=20;
                endcase
                4: case (wram_phase) // Other operand writes
                    1,2: bucket=27;
                    3: bucket=28;
                    4: bucket=29;
                    6: bucket=30;
                    default: bucket=26;
                endcase
                default: bucket=6;  // inconsistent owner rejects the window
            endcase
        end else if (cpu_roles[1]) bucket=4; // Selected PIO wait
        else if (cpu_roles[0]) begin
            if (kind!=1) bucket=5;          // No same owned WRAM I-fetch
            else case (wram_phase)
                1: bucket=8;
                2: bucket=9;
                4: bucket=10;
                6: bucket=11;
                7: bucket=12;
                default: bucket=7;          // CPU/bridge, not physical AXI
            endcase
        end else bucket=cpu_wram[5] ? 5'd31 : 5'd6; // DECODE/EXECUTE or residual
    end
endmodule
module gapc_pio_roles (
    input logic bridge_send, cpu_owner, bridge_sq,
    input logic g2_selected, g2_ready, pvr_selected, pvr_ready,
    output logic send_wait
);
    assign send_wait = cpu_owner && bridge_send && !bridge_sq &&
                       ((g2_selected && !g2_ready) || (pvr_selected && !pvr_ready));
endmodule
module gapc_root_roles(
    input logic clk,reset,
    input logic [21:0] normal_status,normal_mask[0:2],
    input logic [3:0] external_level,external_mask[0:2],
    input logic [31:0] error_status,error_mask[0:2],
    input logic [2:0] irq_pending,
    input logic clear_normal,
    input logic [1:0] vblank_wdata,
    output logic source_vblank, source_other,
    output logic [1:0] w1c
);
    logic vb,other;
    always_comb begin
        vb=0;other=0;
        for(int i=0;i<3;i++) if(irq_pending[i] && (irq_pending >> (i+1))==0) begin
            // VBT1 distinguishes VBlank-in (SCANINT1) from VBlank-out.
            // A simultaneous enabled OUT makes the IN source ambiguous.
            vb=normal_status[3] && normal_mask[i][3];
            other=|(normal_status & normal_mask[i] & ~22'h000008) ||
                  |(external_level & external_mask[i]) || |(error_status & error_mask[i]);
        end
    end
    always_ff @(posedge clk) begin
        source_vblank<=!reset && vb;
        source_other<=!reset && other;
    end
    assign w1c=(!reset && clear_normal) ? vblank_wdata : '0;
endmodule
