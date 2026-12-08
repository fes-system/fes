// Holly system-bus configuration and shared normal, external and error IRQs.
module fes_dreamcast_root_bus (
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic trace_gapk_vblank,trace_gapk_other,
    output logic [1:0] trace_gapk_w1c,
`endif
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic [4:0]  g2_fifo_status,
    input  logic [21:0] normal_event,
    input  logic [3:0]  external_level,
    input  logic [31:0] error_event,
    output logic [3:0]  irq_level,
    output logic [11:0] irq_event,
    output logic        dbreq_mask, root_bus_split,
    output logic [4:0]  bavl_wait,
    output logic [3:0]  c2_priority,
    output logic [1:0]  c2_max_burst,
    output logic        pvr_dma_trigger, g2_dma_trigger
);
    localparam logic [28:2] DBREQM = 27'h017da10, BAVLWC = 27'h017da11, C2DPRYC = 27'h017da12,
                            C2DMAXL = 27'h017da13, FFST = 27'h017da23, SBREV = 27'h017da27, RBSPLT = 27'h017da28,
                            RESERVED_ZERO_A4 = 27'h017da29, RESERVED_ZERO_AC = 27'h017da2b,
                            ISTNRM = 27'h017da40, ISTEXT = 27'h017da41, ISTERR = 27'h017da42,
                            IML2NRM = 27'h017da44, IML2EXT = 27'h017da45, IML2ERR = 27'h017da46,
                            IML4NRM = 27'h017da48, IML4EXT = 27'h017da49, IML4ERR = 27'h017da4a,
                            IML6NRM = 27'h017da4c, IML6EXT = 27'h017da4d, IML6ERR = 27'h017da4e,
                            PDTNRM = 27'h017da50, PDTEXT = 27'h017da51,
                            G2DTNRM = 27'h017da54, G2DTEXT = 27'h017da55;
    logic [21:0] normal_status, normal_mask [0:2], pvr_normal_mask, g2_normal_mask;
    logic [3:0] external_mask [0:2], pvr_external_mask, g2_external_mask;
    logic [31:0] error_status, error_mask [0:2];
    logic [2:0] irq_pending;
    logic write_reg, clear_normal, clear_error;

    // The reserved initialization slots acknowledge accesses without state.
    assign reg_selected = reg_address inside {DBREQM, BAVLWC, C2DPRYC, C2DMAXL, FFST, SBREV, RBSPLT,
                                              RESERVED_ZERO_A4, RESERVED_ZERO_AC, ISTNRM, ISTEXT, ISTERR, IML2NRM, IML2EXT, IML2ERR,
                                              IML4NRM, IML4EXT, IML4ERR, IML6NRM, IML6EXT, IML6ERR,
                                              PDTNRM, PDTEXT, G2DTNRM, G2DTEXT};
    assign write_reg = reg_valid && reg_wstrb == 4'hf;
    assign clear_normal = write_reg && reg_address == ISTNRM;
    assign clear_error = write_reg && reg_address == ISTERR;
    for (genvar i = 0; i < 3; i++) begin : levels
        assign irq_pending[i] = |(normal_status & normal_mask[i]) ||
                                |(external_level & external_mask[i]) ||
                                |(error_status & error_mask[i]);
    end
`ifdef FES_DC_GAPC_DIAGNOSTIC
gapc_root_roles gapc_roles (
    .clk,.reset,.normal_status,.normal_mask,.external_level,.external_mask,.error_status,
    .error_mask,.irq_pending,.clear_normal,.vblank_wdata(reg_wdata[4:3]),.source_vblank(trace_gapk_vblank),.source_other(trace_gapk_other),.w1c(trace_gapk_w1c)
);
`endif
    assign pvr_dma_trigger = |(normal_status & pvr_normal_mask) || |(external_level & pvr_external_mask);
    assign g2_dma_trigger = |(normal_status & g2_normal_mask) || |(external_level & g2_external_mask);
    // Holly levels 6, 4 and 2 drive active-low IRL codes 9, 11 and 13.
    assign irq_event = irq_level == 6 ? 12'h320 : irq_level == 4 ? 12'h360 :
                       irq_level == 2 ? 12'h3a0 : 12'b0;

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            DBREQM: reg_rdata <= {31'b0, dbreq_mask};
            BAVLWC: reg_rdata <= {27'b0, bavl_wait};
            C2DPRYC: reg_rdata <= {28'b0, c2_priority};
            C2DMAXL: reg_rdata <= {30'b0, c2_max_burst};
            FFST: reg_rdata <= {27'b0, g2_fifo_status};
            SBREV: reg_rdata <= 32'hb;
            RBSPLT: reg_rdata <= {root_bus_split, 31'b0};
            ISTNRM: reg_rdata <= {|error_status, |external_level, 8'b0, normal_status};
            ISTEXT: reg_rdata <= {28'b0, external_level};
            ISTERR: reg_rdata <= error_status;
            IML2NRM: reg_rdata <= {10'b0, normal_mask[0]};
            IML2EXT: reg_rdata <= {28'b0, external_mask[0]};
            IML2ERR: reg_rdata <= error_mask[0];
            IML4NRM: reg_rdata <= {10'b0, normal_mask[1]};
            IML4EXT: reg_rdata <= {28'b0, external_mask[1]};
            IML4ERR: reg_rdata <= error_mask[1];
            IML6NRM: reg_rdata <= {10'b0, normal_mask[2]};
            IML6EXT: reg_rdata <= {28'b0, external_mask[2]};
            IML6ERR: reg_rdata <= error_mask[2];
            PDTNRM: reg_rdata <= {10'b0, pvr_normal_mask};
            PDTEXT: reg_rdata <= {28'b0, pvr_external_mask};
            G2DTNRM: reg_rdata <= {10'b0, g2_normal_mask};
            G2DTEXT: reg_rdata <= {28'b0, g2_external_mask};
            default: reg_rdata <= 0;
        endcase

        if (reset) begin
            dbreq_mask <= 0;
            root_bus_split <= 0;
            bavl_wait <= 0;
            c2_priority <= 0;
            c2_max_burst <= 0;
            normal_status <= 0;
            error_status <= 0;
            normal_mask <= '{default:'0};
            external_mask <= '{default:'0};
            error_mask <= '{default:'0};
            pvr_normal_mask <= 0;
            pvr_external_mask <= 0;
            g2_normal_mask <= 0;
            g2_external_mask <= 0;
            irq_level <= 0;
        end else begin
            normal_status <= (normal_status & ~({22{clear_normal}} & reg_wdata[21:0])) | normal_event;
            error_status <= (error_status & ~({32{clear_error}} & reg_wdata)) | error_event;
            irq_level <= irq_pending[2] ? 4'd6 : irq_pending[1] ? 4'd4 : irq_pending[0] ? 4'd2 : 4'd0;
            if (write_reg) case (reg_address)
                DBREQM: dbreq_mask <= reg_wdata[0];
                BAVLWC: bavl_wait <= reg_wdata[4:0];
                C2DPRYC: c2_priority <= reg_wdata[3:0];
                C2DMAXL: c2_max_burst <= reg_wdata[1:0];
                RBSPLT: root_bus_split <= reg_wdata[31];
                IML2NRM: normal_mask[0] <= reg_wdata[21:0];
                IML2EXT: external_mask[0] <= reg_wdata[3:0];
                IML2ERR: error_mask[0] <= reg_wdata;
                IML4NRM: normal_mask[1] <= reg_wdata[21:0];
                IML4EXT: external_mask[1] <= reg_wdata[3:0];
                IML4ERR: error_mask[1] <= reg_wdata;
                IML6NRM: normal_mask[2] <= reg_wdata[21:0];
                IML6EXT: external_mask[2] <= reg_wdata[3:0];
                IML6ERR: error_mask[2] <= reg_wdata;
                PDTNRM: pvr_normal_mask <= reg_wdata[21:0];
                PDTEXT: pvr_external_mask <= reg_wdata[3:0];
                G2DTNRM: g2_normal_mask <= reg_wdata[21:0];
                G2DTEXT: g2_external_mask <= reg_wdata[3:0];
                default: ;
            endcase
        end
    end
endmodule
