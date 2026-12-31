// PVR identification, SDRAM setup, and ISP/TSP and Tile Accelerator configuration.
module fes_dreamcast_pvr_config (
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic [31:0] sdram_config, sdram_refresh, sdram_arb_config,
    input  logic        ta_progress,
    input  logic [31:0] ta_next_opb_in, ta_itp_current_in,
    output logic        render_update,
    output logic [6:0]  render_word,
    output logic [31:0] render_data
);
    localparam logic [28:9] BANK = 20'h02fc0;
    localparam logic [6:0] ID = 7'h00, REVISION = 7'h01, STARTRENDER = 7'h05,
                           PARAM_BASE = 7'h08, REGION_BASE = 7'h0b, SPAN_SORT_CFG = 7'h0c,
                           FB_W_CTRL = 7'h12, FB_W_LINESTRIDE = 7'h13,
                           FB_W_SOF1 = 7'h18, FB_W_SOF2 = 7'h19,
                           FB_X_CLIP = 7'h1a, FB_Y_CLIP = 7'h1b,
                           FPU_SHAD_SCALE = 7'h1d, FPU_CULL_VAL = 7'h1e, FPU_PARAM_CFG = 7'h1f,
                           HALF_OFFSET = 7'h20, FPU_PERP_VAL = 7'h21, ISP_BACKGND_D = 7'h22,
                           ISP_BACKGND_T = 7'h23, ISP_FEED_CFG = 7'h26,
                           SDRAM_REFRESH = 7'h28, SDRAM_ARB_CFG = 7'h29, SDRAM_CFG = 7'h2a,
                           FOG_COL_RAM = 7'h2c, FOG_COL_VERT = 7'h2d, FOG_DENSITY = 7'h2e,
                           FOG_CLAMP_MAX = 7'h2f, FOG_CLAMP_MIN = 7'h30,
                           TEXT_CONTROL = 7'h39, PAL_RAM_CTRL = 7'h42, Y_COEFF = 7'h46, PT_ALPHA_REF = 7'h47,
                           TA_OL_BASE = 7'h49, TA_ISP_BASE = 7'h4a, TA_OL_LIMIT = 7'h4b, TA_ISP_LIMIT = 7'h4c,
                           TA_NEXT_OPB = 7'h4d, TA_ITP_CURRENT = 7'h4e, TA_GLOB_TILE_CLIP = 7'h4f,
                           TA_ALLOC_CTRL = 7'h50, TA_LIST_INIT = 7'h51,
                           TA_LIST_CONT = 7'h58, TA_NEXT_OPB_INIT = 7'h59;
    logic write_pending, render_pending, command_pending, render_selected;
    logic render_response, render_initialized, render_forward;
    logic render_write, start_render, ta_init;
    logic [127:0] render_valid;
    logic [6:0] reg_slot, write_slot;
    logic [31:0] write_data, base_rdata, render_rdata, render_default, render_forward_data;
    logic [31:0] ta_isp_base, ta_next_opb_init, ta_itp_current, ta_next_opb;
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] render_register [128];

    function automatic logic [31:0] render_mask(input logic [6:0] slot);
        case (slot)
            PARAM_BASE, REGION_BASE, SPAN_SORT_CFG, FPU_CULL_VAL, FPU_PARAM_CFG, HALF_OFFSET, FPU_PERP_VAL,
            ISP_BACKGND_D, ISP_FEED_CFG, FOG_CLAMP_MAX, FOG_CLAMP_MIN, Y_COEFF,
            TA_OL_BASE, TA_ISP_BASE, TA_OL_LIMIT, TA_ISP_LIMIT, TA_GLOB_TILE_CLIP,
            TA_ALLOC_CTRL, TA_LIST_CONT, TA_NEXT_OPB_INIT: return 32'hffff_ffff;
            FB_W_CTRL: return 32'h00ff_ff0f;
            FB_W_LINESTRIDE, FPU_SHAD_SCALE: return 32'h0000_01ff;
            FB_W_SOF1, FB_W_SOF2: return 32'h01ff_fffc;
            FB_X_CLIP, FB_Y_CLIP: return 32'h03ff_03ff;
            ISP_BACKGND_T: return 32'h1fff_ffff;
            FOG_COL_RAM, FOG_COL_VERT: return 32'h00ff_ffff;
            FOG_DENSITY: return 32'h0000_ffff;
            TEXT_CONTROL: return 32'h0000_001f;
            PAL_RAM_CTRL: return 32'h0000_0003;
            PT_ALPHA_REF: return 32'h0000_00ff;
            default: return 0;
        endcase
    endfunction

    function automatic logic [31:0] render_reset_value(input logic [6:0] slot);
        case (slot)
            FPU_PARAM_CFG: return 32'h0007_df77;
            HALF_OFFSET: return 32'h0000_0007;
            ISP_FEED_CFG: return 32'h0040_2000;
            PT_ALPHA_REF: return 32'h0000_00ff;
            default: return 0;
        endcase
    endfunction

    assign reg_slot = reg_address[8:2];
    assign render_selected = render_mask(reg_slot) != 0;
    assign reg_selected = reg_address[28:9] == BANK &&
                          (reg_slot inside {ID, REVISION, STARTRENDER, SDRAM_REFRESH, SDRAM_ARB_CFG, SDRAM_CFG,
                                            TA_NEXT_OPB, TA_ITP_CURRENT, TA_LIST_INIT} || render_selected);
    assign render_write = render_pending && !reset;
    assign start_render = command_pending && !write_slot[6] && !reset;
    assign ta_init = command_pending && write_slot[6] && !reset;
    assign render_update = !reset && (render_pending || command_pending);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        command_pending == (write_pending && (write_slot == STARTRENDER ||
                            (write_slot == TA_LIST_INIT && write_data[31]))));
`endif
    assign render_word = write_slot;
    assign render_data = write_data & (start_render ? 32'hffff_ffff :
                                       ta_init ? 32'h8000_0000 : render_mask(write_slot));

    // Reset the written-word map rather than the RAM. A just-accepted
    // write forwards to a read of that same word.
    assign reg_rdata = render_response ?
                       (render_forward ? render_forward_data :
                        render_initialized ? render_rdata : render_default) : base_rdata;

    always_ff @(posedge clk) begin
        render_rdata <= render_register[reg_slot];
        render_response <= render_selected;
        render_initialized <= render_valid[reg_slot];
        render_default <= render_reset_value(reg_slot);
        render_forward <= render_write && render_word == reg_slot;
        render_forward_data <= render_data;
        if (render_write)
            render_register[render_word] <= render_data;

        // The command and read-only slots never write the renderer RAM.
        // Keep a validity flag only for words that can be stored.
        if (reset)
            render_valid <= 0;
        else if (render_write)
            for (int n = 0; n < 128; n++)
                if (render_mask(7'(n)) != 0 && render_word == 7'(n))
                    render_valid[n] <= 1;
    end

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_slot)
            ID: base_rdata <= 32'h17fd_11db;
            REVISION: base_rdata <= 32'h0000_0011;
            SDRAM_REFRESH: base_rdata <= sdram_refresh;
            SDRAM_ARB_CFG: base_rdata <= sdram_arb_config;
            SDRAM_CFG: base_rdata <= sdram_config;
            TA_ITP_CURRENT: base_rdata <= ta_init ? ta_isp_base :
                                         ta_progress ? ta_itp_current_in : ta_itp_current;
            TA_NEXT_OPB: base_rdata <= ta_init ? ta_next_opb_init :
                                     ta_progress ? ta_next_opb_in : ta_next_opb;
            default: base_rdata <= 0;
        endcase

        write_pending <= !reset && reg_valid && reg_selected && reg_wstrb == 4'hf;
        render_pending <= !reset && reg_valid && reg_selected && reg_wstrb == 4'hf && render_selected;
        // Decode the command while its address and data are accepted. Both
        // commands already capture write_slot on this edge. Bit 6 separates
        // STARTRENDER from TA_LIST_INIT without decoding the captured slot again.
        command_pending <= !reset && reg_valid && reg_selected && reg_wstrb == 4'hf &&
                           (reg_slot == STARTRENDER || (reg_slot == TA_LIST_INIT && reg_wdata[31]));
        if (reg_valid && reg_wstrb == 4'hf) begin
            write_slot <= reg_slot;
            write_data <= reg_wdata;
        end
        if (reset) begin
            sdram_refresh <= 32'h0000_0020;
            sdram_arb_config <= 32'h0000_001f;
            sdram_config <= 32'h15f2_8997;
            ta_isp_base <= 0;
            ta_next_opb_init <= 0;
            ta_itp_current <= 0;
            ta_next_opb <= 0;
        end else begin
            if (write_pending) case (write_slot)
                SDRAM_REFRESH: sdram_refresh <= write_data;
                SDRAM_ARB_CFG: sdram_arb_config <= write_data;
                SDRAM_CFG: sdram_config <= write_data;
                TA_ISP_BASE: ta_isp_base <= write_data;
                TA_NEXT_OPB_INIT: ta_next_opb_init <= write_data;
                default: ;
            endcase
            if (ta_init) begin
                ta_itp_current <= ta_isp_base;
                ta_next_opb <= ta_next_opb_init;
            end else if (ta_progress) begin
                ta_itp_current <= ta_itp_current_in;
                ta_next_opb <= ta_next_opb_in;
            end
        end
    end
endmodule
