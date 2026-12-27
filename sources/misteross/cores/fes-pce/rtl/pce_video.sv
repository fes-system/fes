// SPDX-License-Identifier: GPL-2.0-or-later
// HuC6260 timing and palette, plus the SuperGrafx dual-VDC pixel selector.
// All state is clocked at clk. ce ticks the NTSC master clock. A selected
// CPU transaction completes on one rising edge, including when ce is low.
module pce_video #(parameter bit SINGLE_READ_VRAM = 0) (
    input  logic clk, reset, ce, sgx, sel, we, st_imm,
    input  logic [10:0] addr,
    input  logic [7:0] wdata,
    output logic [7:0] rdata,
    output logic irq, pixel_ce, hsync, vsync, de,
    output logic [8:0] grb
);
    logic [1:0] rate;
    logic long_frame, monochrome;
    logic [1:0] phase, last_phase;
    logic [10:0] master_x;
    logic [9:0] dot;
    logic [8:0] line;
    wire start_line = ce && master_x == 0;
    wire end_line = ce && master_x == 1364;
    wire draw = ce && phase >= last_phase;
    always_comb begin
        case (rate)
            0: last_phase = 3;
            1: last_phase = 2;
            default: last_phase = 1;
        endcase
    end

    // Keep sync tied to the crystal when the CPU changes dot rate.
    always_ff @(posedge clk) begin
        if (reset) begin
            phase <= 0;
            master_x <= 0;
            dot <= 0;
            line <= 0;
        end else if (end_line) begin
            phase <= 0;
            master_x <= 0;
            dot <= 0;
            if (line >= (long_frame ? 9'd262 : 9'd261))
                line <= 0;
            else
                line <= line + 1'b1;
        end else if (ce) begin
            master_x <= master_x + 1'b1;
            phase <= draw ? 0 : phase + 1'b1;
            if (draw)
                dot <= dot + 1'b1;
        end
    end

    logic [15:0] priorities;
    logic [9:0] win1, win2;
    logic target;
    logic [7:0] priority_data;
    // The VPC redirects only the three HuC6280 immediate-store opcodes.
    wire [1:0] device = !sgx ? 2'b00 :
                        (st_imm && we) ? {target,1'b0} : addr[4:3];
    wire vpc_sel = sel && !addr[10] && device == 1;
    wire vce_sel = sel && addr[10];
    always_ff @(posedge clk) begin
        if (reset) begin
            priorities <= 16'h1111;
            win1 <= 0;
            win2 <= 0;
            target <= 0;
        end else if (vpc_sel && we) begin
            case (addr[2:0])
                0: priorities[7:0] <= wdata;
                1: priorities[15:8] <= wdata;
                2: win1[7:0] <= wdata;
                3: win1[9:8] <= wdata[1:0];
                4: win2[7:0] <= wdata;
                5: win2[9:8] <= wdata[1:0];
                6: target <= wdata[0];
                default: ;
            endcase
        end
    end
    always_comb begin
        case (addr[2:0])
            0: priority_data = priorities[7:0];
            1: priority_data = priorities[15:8];
            2: priority_data = win1[7:0];
            3: priority_data = {6'd0,win1[9:8]};
            4: priority_data = win2[7:0];
            5: priority_data = {6'd0,win2[9:8]};
            default: priority_data = 0;
        endcase
    end

    logic [8:0] color1, color2;
    logic [7:0] data1, data2;
    logic active1, active2, irq1, irq2;
    logic [9:0] xpos1, xpos2;
    pce_vdc #(.SINGLE_READ_VRAM(SINGLE_READ_VRAM)) first (
        .clk, .reset, .ce, .draw, .start_line, .end_line, .dot, .line,
        .sel(sel && !addr[10] && device == 0), .we, .addr(addr[1:0]),
        .wdata, .rdata(data1), .irq(irq1), .color(color1), .active(active1),
        .xpos(xpos1)
    );
    pce_vdc #(.SINGLE_READ_VRAM(SINGLE_READ_VRAM)) second (
        .clk, .reset, .ce, .draw, .start_line, .end_line, .dot, .line,
        .sel(sel && !addr[10] && device == 2), .we, .addr(addr[1:0]),
        .wdata, .rdata(data2), .irq(irq2), .color(color2), .active(active2),
        .xpos(xpos2)
    );
    assign irq = irq1 || (sgx && irq2);

    // From low to high nibble: both windows, only 2, only 1, neither.
    wire [9:0] window_x = (active1 ? xpos1 : xpos2) + 10'd64;
    wire [1:0] region = {window_x >= win2, window_x >= win1};
    wire [3:0] mix = priorities[{region,2'b00} +: 4];
    wire show1 = active1 && mix[0] && (|color1[3:0]);
    wire show2 = active2 && mix[1] && (|color2[3:0]);
    wire visible = active1 || (sgx && active2);
    logic [8:0] palette_index;
    always_comb begin
        palette_index = 9'h100;
        if (visible) begin
            if (!sgx)
                palette_index = color1;
            else if (!show1)
                palette_index = show2 ? color2 : 9'd0;
            else if (show2 && ((mix[3:2] == 1 && !color1[8] && color2[8]) ||
                               (mix[3:2] == 2 && color1[8] && !color2[8])))
                palette_index = color2;
            else
                palette_index = color1;
        end
    end

    // Split consecutive colors between two RAMs. A high byte write stores
    // the current color and prefetches the next one from the other RAM.
    // Forward a low byte write so the next CPU cycle sees it immediately.
    logic [8:0] even_colors [0:255], odd_colors [0:255];
    logic [8:0] even_cpu, odd_cpu, even_pixel, odd_pixel;
    logic [8:0] cta, next_cta;
    logic [7:0] forwarded;
    logic forward_lo, odd_dot;
    wire address_write = vce_sel && we && addr[2:1] == 1;
    wire increment = vce_sel && addr[2:0] == 5;
    wire color_write = vce_sel && we && addr[2:1] == 2;
    wire [8:0] from_ram = cta[0] ? odd_cpu : even_cpu;
    wire [7:0] cpu_lo = forward_lo ? forwarded : from_ram[7:0];
    wire [8:0] new_color = addr[0] ? {wdata[0],cpu_lo} : {from_ram[8],wdata};
    wire [8:0] pixel = odd_dot ? odd_pixel : even_pixel;
    always_comb begin
        next_cta = cta;
        if (address_write) begin
            if (addr[0])
                next_cta[8] = wdata[0];
            else
                next_cta[7:0] = wdata;
        end else if (increment)
            next_cta = cta + 1'b1;
    end
    always_ff @(posedge clk) begin
        if (draw) begin
            even_pixel <= even_colors[palette_index[8:1]];
            odd_pixel <= odd_colors[palette_index[8:1]];
            odd_dot <= palette_index[0];
        end
        if (color_write && !reset) begin
            if (cta[0])
                odd_colors[cta[8:1]] <= new_color;
            else
                even_colors[cta[8:1]] <= new_color;
        end
        if (address_write || increment || reset) begin
            if (reset || !next_cta[0])
                even_cpu <= even_colors[reset ? 8'd0 : next_cta[8:1]];
            else
                odd_cpu <= odd_colors[next_cta[8:1]];
        end
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            cta <= 0;
            forward_lo <= 0;
            forwarded <= 0;
            rate <= 0;
            long_frame <= 0;
            monochrome <= 0;
        end else begin
            cta <= next_cta;
            if (address_write || increment)
                forward_lo <= 0;
            else if (color_write) begin
                forward_lo <= 1;
                forwarded <= wdata;
            end
            if (vce_sel && we && addr[2:0] == 0) begin
                rate <= wdata[1:0];
                long_frame <= wdata[2];
                monochrome <= wdata[7];
            end
        end
    end
    always_comb begin
        if (addr[10]) begin
            case (addr[2:0])
                4: rdata = cpu_lo;
                5: rdata = {7'h7f,from_ram[8]};
                default: rdata = 8'hff;
            endcase
        end else begin
            case (device)
                0: rdata = data1;
                1: rdata = priority_data;
                2: rdata = data2;
                default: rdata = 8'hff;
            endcase
        end
    end

    // Monochrome is a digital approximation of the VCE's luma output.
    wire [5:0] luma = 6'd5 * pixel[8:6] + 6'd2 * pixel[5:3] +
                      {3'd0,pixel[2:0]} + 6'd4;
    // Ignored mirror address bits and discarded fractional luma.
    wire _unused = &{1'b0,addr[9:5],luma[2:0]};
    logic gray;
    assign grb = gray ? {3{luma[5:3]}} : pixel;
    always_ff @(posedge clk) begin
        if (reset) begin
            pixel_ce <= 0;
            hsync <= 0;
            vsync <= 0;
            de <= 0;
            gray <= 0;
        end else begin
            pixel_ce <= draw;
            if (draw) begin
                gray <= monochrome;
                hsync <= master_x < 96;
                vsync <= line < 3;
                de <= visible;
            end
        end
    end
endmodule
