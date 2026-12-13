// PVR display registers and scan generator in the Holly clock domain.
// The nominal 27 MHz reference is supplied as a clock enable.
module fes_dreamcast_pvr_display (
    input  logic        clk, reset, reference_tick,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic [2:0]  soft_reset,
    output logic        pixel_tick, hblank, vblank, hsync, vsync, field_number,
    output logic [9:0]  raster_x, raster_y,
    output logic        irq_vblank_in, irq_vblank_out, irq_hblank,
    output logic [1:0]  fb_read_write,
    output logic [31:0] fb_read_control, fb_read_size, video_control, scaler_control,
    output logic [23:0] fb_read_address, border_color,
    output logic [9:0]  video_start_x, video_start_y
);
    localparam logic [28:10] BANK = 19'h017e0;
    localparam logic [7:0] SOFTRESET = 8'h02, VO_BORDER_COL = 8'h10, FB_R_CTRL = 8'h11,
                           FB_R_SOF1 = 8'h14, FB_R_SOF2 = 8'h15, FB_R_SIZE = 8'h17,
                           SPG_HBLANK_INT = 8'h32, SPG_VBLANK_INT = 8'h33, SPG_CONTROL = 8'h34,
                           SPG_HBLANK = 8'h35, SPG_LOAD = 8'h36, SPG_VBLANK = 8'h37, SPG_WIDTH = 8'h38,
                           VO_CONTROL = 8'h3a, VO_STARTX = 8'h3b, VO_STARTY = 8'h3c, SCALER_CTL = 8'h3d,
                           SPG_STATUS = 8'h43, FB_BURSTCTRL = 8'h44, FB_C_SOF = 8'h45;
    logic [7:0] reg_slot, write_slot;
    logic write_pending, divide_phase, pixel_enable;
    logic [31:0] write_data, spg_width, fb_burst_control;
    logic [21:0] framebuffer_start1, framebuffer_start2, current_start;
    logic [9:0] video_start1, video_start2, h_total, v_total, hblank_start, hblank_end, vblank_start, vblank_end;
    logic [9:0] h_irq_pixel, h_irq_line, v_irq_in, v_irq_out, h_irq_countdown, next_line;
    logic [9:0] spg_control;
    logic [1:0] h_irq_mode;
    logic h_wrap, next_scanline, next_field, sync_h, sync_v, irq_h_line_selected, scan_restart;

    function automatic logic active_window(input logic [9:0] position, first, limit);
        if (first > limit)
            return position >= first || position < limit;
        return position >= first && position < limit;
    endfunction

    assign reg_slot = reg_address[9:2];
    assign reg_selected = reg_address[28:10] == BANK &&
                          reg_slot inside {SOFTRESET, VO_BORDER_COL, FB_R_CTRL, FB_R_SOF1, FB_R_SOF2, FB_R_SIZE,
                                           SPG_HBLANK_INT, SPG_VBLANK_INT, SPG_CONTROL, SPG_HBLANK, SPG_LOAD,
                                           SPG_VBLANK, SPG_WIDTH, VO_CONTROL, VO_STARTX, VO_STARTY, SCALER_CTL,
                                           SPG_STATUS, FB_BURSTCTRL, FB_C_SOF};
    assign hblank = active_window(raster_x, hblank_start, hblank_end);
    assign vblank = active_window(raster_y, vblank_start, vblank_end);
    // SPG_WIDTH encodes horizontal clocks minus one and vertical lines directly.
    assign sync_h = raster_x <= {3'b0, spg_width[6:0]};
    assign sync_v = raster_y < {6'b0, spg_width[11:8]};
    assign hsync = sync_h == video_control[0];
    assign vsync = sync_v == video_control[1];
    // FB_R_SOF holds the programmed bases. FB_C_SOF and scanout keep
    // the base selected at the start of the field, even during blanking.
    assign fb_read_address = {current_start, 2'b0};
    assign video_start_y = field_number ? video_start2 : video_start1;

    assign scan_restart = write_pending && (write_slot == SPG_LOAD || write_slot == SPG_CONTROL ||
                         (write_slot == FB_R_CTRL && write_data[23] != fb_read_control[23]));
    assign pixel_enable = reference_tick && (fb_read_control[23] || divide_phase);
    assign h_wrap = raster_x >= h_total;
    // Interlaced fields count half-lines. Horizontal timing still runs
    // through a full line, including across the half-line field boundary.
    assign next_scanline = h_wrap || (spg_control[4] && raster_x == {1'b0, h_total[9:1]});
    wire following_field = spg_control[5] || (spg_control[4] && !field_number);
    assign next_field = raster_y >= v_total;
    assign next_line = next_field ? 10'b0 : raster_y + 10'd1;
    assign irq_h_line_selected = h_irq_mode == 2 || (h_irq_mode == 0 && raster_y == h_irq_line) ||
                                 (h_irq_mode == 1 && h_irq_countdown == 0);

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_slot)
            SOFTRESET: reg_rdata <= {29'b0, soft_reset};
            VO_BORDER_COL: reg_rdata <= {8'b0, border_color};
            FB_R_CTRL: reg_rdata <= fb_read_control;
            FB_R_SOF1: reg_rdata <= {8'b0, framebuffer_start1, 2'b0};
            FB_R_SOF2: reg_rdata <= {8'b0, framebuffer_start2, 2'b0};
            FB_R_SIZE: reg_rdata <= fb_read_size;
            SPG_HBLANK_INT: reg_rdata <= {6'b0, h_irq_pixel, 2'b0, h_irq_mode, 2'b0, h_irq_line};
            SPG_VBLANK_INT: reg_rdata <= {6'b0, v_irq_out, 6'b0, v_irq_in};
            SPG_CONTROL: reg_rdata <= {22'b0, spg_control};
            SPG_HBLANK: reg_rdata <= {6'b0, hblank_end, 6'b0, hblank_start};
            SPG_LOAD: reg_rdata <= {6'b0, v_total, 6'b0, h_total};
            SPG_VBLANK: reg_rdata <= {6'b0, vblank_end, 6'b0, vblank_start};
            SPG_WIDTH: reg_rdata <= spg_width;
            VO_CONTROL: reg_rdata <= video_control;
            VO_STARTX: reg_rdata <= {22'b0, video_start_x};
            VO_STARTY: reg_rdata <= {6'b0, video_start2, 6'b0, video_start1};
            SCALER_CTL: reg_rdata <= scaler_control;
            SPG_STATUS: reg_rdata <= {18'b0, sync_v, sync_h, hblank || vblank, field_number, raster_y};
            FB_BURSTCTRL: reg_rdata <= fb_burst_control;
            FB_C_SOF: reg_rdata <= {8'b0, fb_read_address};
            default: reg_rdata <= 0;
        endcase

        write_pending <= !reset && reg_valid && reg_selected && reg_wstrb == 4'hf;
        // Align the trace pulse with the updated read-mode registers.
        fb_read_write <= {!reset && write_pending && write_slot == FB_R_SIZE,
                          !reset && write_pending && write_slot == FB_R_CTRL};
        if (reg_valid && reg_wstrb == 4'hf) begin
            write_slot <= reg_slot;
            write_data <= reg_wdata;
        end

        if (reset) begin
            soft_reset <= 3'b111;
            border_color <= 0;
            fb_read_control <= 0;
            framebuffer_start1 <= 0;
            framebuffer_start2 <= 0;
            fb_read_size <= 0;
            h_irq_pixel <= 10'h31d;
            h_irq_mode <= 0;
            h_irq_line <= 0;
            v_irq_in <= 10'h104;
            v_irq_out <= 10'h015;
            spg_control <= 0;
            hblank_start <= 10'h345;
            hblank_end <= 10'h07e;
            h_total <= 10'h359;
            v_total <= 10'h106;
            vblank_start <= 10'h104;
            vblank_end <= 10'h150;
            spg_width <= 32'h07f1_933f;
            video_control <= 32'h0000_0108;
            video_start_x <= 10'h09d;
            video_start1 <= 10'h015;
            video_start2 <= 10'h015;
            scaler_control <= 32'h0000_0400;
            fb_burst_control <= 32'h0009_0639;
        end else if (write_pending) case (write_slot)
            SOFTRESET: soft_reset <= write_data[2:0];
            VO_BORDER_COL: border_color <= write_data[23:0];
            FB_R_CTRL: fb_read_control <= write_data;
            FB_R_SOF1: framebuffer_start1 <= write_data[23:2];
            FB_R_SOF2: framebuffer_start2 <= write_data[23:2];
            FB_R_SIZE: fb_read_size <= write_data & 32'h3fff_ffff;
            SPG_HBLANK_INT: {h_irq_pixel, h_irq_mode, h_irq_line} <= {write_data[25:16], write_data[13:12], write_data[9:0]};
            SPG_VBLANK_INT: {v_irq_out, v_irq_in} <= {write_data[25:16], write_data[9:0]};
            SPG_CONTROL: spg_control <= write_data[9:0];
            SPG_HBLANK: {hblank_end, hblank_start} <= {write_data[25:16], write_data[9:0]};
            SPG_LOAD: {v_total, h_total} <= {write_data[25:16], write_data[9:0]};
            SPG_VBLANK: {vblank_end, vblank_start} <= {write_data[25:16], write_data[9:0]};
            SPG_WIDTH: spg_width <= write_data & 32'hffff_ff7f;
            VO_CONTROL: video_control <= write_data;
            VO_STARTX: video_start_x <= write_data[9:0];
            VO_STARTY: {video_start2, video_start1} <= {write_data[25:16], write_data[9:0]};
            SCALER_CTL: scaler_control <= write_data;
            FB_BURSTCTRL: fb_burst_control <= write_data;
            default: ;
        endcase
    end

    always_ff @(posedge clk) begin
        pixel_tick <= 0;
        irq_vblank_in <= 0;
        irq_vblank_out <= 0;
        irq_hblank <= 0;
        if (reset || soft_reset[1] || scan_restart) begin
            divide_phase <= 0;
            raster_x <= 0;
            raster_y <= 0;
            field_number <= 0;
            current_start <= reset ? 22'b0 : framebuffer_start1;
            h_irq_countdown <= 0;
        end else begin
            if (reference_tick)
                divide_phase <= !divide_phase;
            if (pixel_enable) begin
                pixel_tick <= 1;
                raster_x <= h_wrap ? 10'b0 : raster_x + 10'd1;
                irq_hblank <= raster_x == h_irq_pixel && irq_h_line_selected;
                if (next_scanline) begin
                    raster_y <= next_line;
                    irq_vblank_in <= next_line == v_irq_in;
                    irq_vblank_out <= next_line == v_irq_out;
                    h_irq_countdown <= next_field ? 10'b0 :
                                       h_irq_countdown != 0 ? h_irq_countdown - 10'd1 :
                                       h_irq_line != 0 ? h_irq_line - 10'd1 : 10'b0;
                    if (next_field) begin
                        field_number <= following_field;
                        current_start <= following_field ? framebuffer_start2 : framebuffer_start1;
                    end
                end
            end
        end
    end
endmodule
