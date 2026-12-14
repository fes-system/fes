module gapc_cpu_roles (
    input logic core_reset,commit,asleep,fp_pending,sq_pending,fetch_wait,
    input logic cpu_bus_active,bus_fetch,bus_sq,
    input logic [2:0] mem_region,
    input logic take_interrupt,nmi_ready,
    output logic [6:0] raw_roles,
    output logic irq_take,sleep_exit
);
    wire owned_operand = cpu_bus_active && !bus_fetch && !bus_sq;
    wire wram = owned_operand && mem_region==3'b011;
    // Do not call any other external address a *selected peripheral*
    // absent actual bram_system target/owner and its handshake.
    assign raw_roles = !core_reset ? {commit,asleep,fp_pending,sq_pending,wram,1'b0,fetch_wait} : '0;
    assign irq_take = !core_reset && take_interrupt && !nmi_ready;
    assign sleep_exit = !core_reset && asleep && take_interrupt;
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
            vb=|(normal_status[4:3] & normal_mask[i][4:3]);
            other=|(normal_status & normal_mask[i] & ~22'h000018) ||
                  |(external_level & external_mask[i]) || |(error_status & error_mask[i]);
        end
    end
    always_ff @(posedge clk) begin
        source_vblank<=!reset && vb;
        source_other<=!reset && other;
    end
    assign w1c=(!reset && clear_normal) ? vblank_wdata : '0;
endmodule
