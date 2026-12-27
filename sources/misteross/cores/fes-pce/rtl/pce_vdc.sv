// SPDX-License-Identifier: GPL-2.0-or-later
// HuC6270-compatible display controller. Both ports of VRAM are synchronous.
// Port A serves the CPU and DMA, port B fetches tiles and sprite patterns.
module pce_vdc #(parameter bit SINGLE_READ_VRAM = 0) (
    input  logic clk, reset, ce, draw, start_line, end_line,
    input  logic [9:0] dot,
    input  logic [8:0] line,
    input  logic sel, we,
    input  logic [1:0] addr,
    input  logic [7:0] wdata,
    output logic [7:0] rdata,
    output logic irq, active,
    output logic [8:0] color,
    output logic [9:0] xpos
);
    localparam logic [4:0] MAWR=0, MARR=1, VWR=2, CR=5, RCR=6, BXR=7,
        BYR=8, MWR=9, HSR=10, HDR=11, VSR=12, VDR=13, DCR=15,
        SOUR=16, DESR=17, LENR=18, SATB=19;
    logic [4:0] index;
    logic [15:0] maw, mar;
    logic [7:0] write_lo;
    logic [1:0] step;
    logic [1:0] layers;
    logic [3:0] controls;
    logic [9:0] compare_line, scroll_x;
    logic [8:0] scroll_y;
    logic [2:0] map_size;
    logic [3:0] plane_mask;
    logic [4:0] hsw, vsw;
    logic [6:0] hds, hdw;
    logic [7:0] vds;
    logic [8:0] vdw;
    logic [4:0] dma_ctrl;
    logic [15:0] source, dest, length;
    logic [14:0] sat_base;
    logic [5:0] status;
    logic [15:0] stride;
    always_comb begin
        case (step)
            0: stride = 1;
            1: stride = 32;
            2: stride = 64;
            3: stride = 128;
        endcase
    end

    // The VCE supplies external sync. HDS/HDW count groups of eight dots,
    // VDS/VDW count individual scanlines. The counter starts at 64 for RCR.
    wire [10:0] left = {({1'b0,hds} + {3'd0,hsw} + 8'd2),3'b0};
    wire [8:0] top = {1'b0,vds} + {4'd0,vsw} + 9'd3;
    wire [8:0] ypos = line - top;
    wire in_frame = line >= top && ypos <= vdw;
    assign xpos = dot - left[9:0];
    assign active = in_frame && {1'b0,dot} >= left && xpos[9:3] <= hdw;
    wire vblank = start_line && line > top && ypos == vdw + 1'b1;
    wire raster = start_line && line >= top &&
                  ({1'b0,ypos} + 10'd64 == compare_line);

    wire reg_lo = sel && we && addr == 2;
    wire reg_hi = sel && we && addr == 3;
    wire put = reg_hi && index == VWR;
    wire get = sel && !we && addr == 3 && index == VWR;
    wire prefetch = (reg_hi && index == MARR) || get;
    wire [15:0] next_mar = get ? mar + stride : {wdata,mar[7:0]};
    wire acknowledge = sel && !we && addr == 0;
    wire dma_start = reg_hi && index == LENR;
    wire request_sat = reg_hi && index == SATB;
    logic dma_running, sat_pending, sat_running, store_phase;
    logic [7:0] sat_offset;
    logic [1:0] sat_delay;
    wire begin_sat = vblank && (sat_pending || dma_ctrl[4]);
    wire dma_slot = draw && !put && !prefetch && !begin_sat &&
                    (sat_running || (dma_running && (!in_frame || layers == 0)));
    wire dma_store = dma_slot && store_phase;
    wire sat_store = dma_store && sat_running;
    wire copy_store = dma_store && !sat_running;
    wire sat_done = sat_store && sat_offset == 255;
    wire copy_done = copy_store && length == 0;
    // DS is raised four scanlines after the last active line. The first
    // of those four is the vertical blank transition that starts SAT DMA.
    wire sat_irq = start_line && sat_delay == 1 && !sat_running;

    // CPU has priority. If a prefetch displaced the DMA's read result,
    // the sequencer retries that source before committing the destination.
    logic [14:0] port_a, port_b;
    logic [15:0] a_data, b_data, read_buffer;
    logic cpu_result;
    wire [15:0] read_word = cpu_result ? a_data : read_buffer;
    wire vram_write = (put && !maw[15]) || (copy_store && !dest[15]);
    always_comb begin
        if (put)
            port_a = maw[14:0];
        else if (prefetch)
            port_a = next_mar[14:0];
        else if (sat_running)
            port_a = sat_base + {7'd0,sat_offset};
        else
            port_a = store_phase ? dest[14:0] : source[14:0];
    end
    wire read_a = prefetch || (dma_slot && !store_phase);
    logic [15:0] vram [0:32767];
    always_ff @(posedge clk)
        if (!reset && vram_write)
            vram[port_a] <= put ? {wdata,write_lo} : a_data;

    // In the single-read configuration, follow each ce with a clock
    // without ce or sel. When the two clients read together the CPU or
    // DMA gets the first cycle. Retain the display address for the spare
    // cycle. Both clients have their original result at the next ce.
    // A write does not use the read port, so a simultaneous display
    // fetch still sees the old word at the original address.
    if (SINGLE_READ_VRAM) begin : shared_read
        logic pending_b, last_a;
        logic [14:0] pending_addr;
        logic [15:0] q, hold_a, hold_b;
        wire [14:0] fetch = read_a ? port_a : pending_b ? pending_addr : port_b;
        always_ff @(posedge clk) begin
            pending_b <= !reset && ce && read_a;
            if (ce && read_a)
                pending_addr <= port_b;
            if (ce || read_a || pending_b) begin
                q <= vram[fetch];
                last_a <= read_a;
            end
            if (last_a) hold_a <= q;
            else hold_b <= q;
        end
        assign a_data = last_a ? q : hold_a;
        assign b_data = last_a ? hold_b : q;
    end else begin : parallel_reads
        always_ff @(posedge clk) begin
            if (read_a)
                a_data <= vram[port_a];
            if (ce)
                b_data <= vram[port_b];
        end
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            cpu_result <= 0;
            read_buffer <= 0;
        end else begin
            cpu_result <= prefetch;
            if (cpu_result)
                read_buffer <= a_data;
        end
    end
    always_comb begin
        case (addr)
            // The CPU port never waits for a slot, so BSY stays clear.
            0: rdata = {2'b0,status};
            2: rdata = read_word[7:0];
            3: rdata = read_word[15:8];
            default: rdata = 8'hff;
        endcase
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            index <= 0;
            maw <= 0;
            mar <= 0;
            write_lo <= 0;
            step <= 0;
            layers <= 0;
            controls <= 0;
            compare_line <= 0;
            scroll_x <= 0;
            scroll_y <= 0;
            map_size <= 0;
            plane_mask <= 4'hf;
            hsw <= 2;
            hds <= 2;
            hdw <= 31;
            vsw <= 2;
            vds <= 15;
            vdw <= 223;
            dma_ctrl <= 0;
            source <= 0;
            dest <= 0;
            length <= 0;
            sat_base <= 0;
        end else begin
            if (sel && we && addr == 0)
                index <= wdata[4:0];
            if (put)
                maw <= maw + stride;
            if (prefetch)
                mar <= next_mar;
            if (copy_store) begin
                source <= dma_ctrl[2] ? source - 1'b1 : source + 1'b1;
                dest <= dma_ctrl[3] ? dest - 1'b1 : dest + 1'b1;
                length <= length - 1'b1;
            end
            if (reg_lo) begin
                case (index)
                    MAWR: maw[7:0] <= wdata;
                    MARR: mar[7:0] <= wdata;
                    VWR: write_lo <= wdata;
                    CR: begin
                        layers <= wdata[7:6];
                        controls <= wdata[3:0];
                    end
                    RCR: compare_line[7:0] <= wdata;
                    BXR: scroll_x[7:0] <= wdata;
                    BYR: scroll_y[7:0] <= wdata;
                    MWR: begin
                        map_size <= wdata[6:4];
                        plane_mask <= wdata[1:0] == 3 ?
                                      (wdata[7] ? 4'hc : 4'h3) : 4'hf;
                    end
                    HSR: hsw <= wdata[4:0];
                    HDR: hdw <= wdata[6:0];
                    VSR: vsw <= wdata[4:0];
                    VDR: vdw[7:0] <= wdata;
                    DCR: dma_ctrl <= wdata[4:0];
                    SOUR: source[7:0] <= wdata;
                    DESR: dest[7:0] <= wdata;
                    LENR: length[7:0] <= wdata;
                    SATB: sat_base[7:0] <= wdata;
                    default: ;
                endcase
            end
            if (reg_hi) begin
                case (index)
                    MAWR: maw[15:8] <= wdata;
                    CR: step <= wdata[4:3];
                    RCR: compare_line[9:8] <= wdata[1:0];
                    BXR: scroll_x[9:8] <= wdata[1:0];
                    BYR: scroll_y[8] <= wdata[0];
                    HSR: hds <= wdata[6:0];
                    VSR: vds <= wdata;
                    VDR: vdw[8] <= wdata[0];
                    SOUR: source[15:8] <= wdata;
                    DESR: dest[15:8] <= wdata;
                    LENR: length[15:8] <= wdata;
                    SATB: sat_base[14:8] <= wdata[6:0];
                    default: ;
                endcase
            end
        end
    end

    // Shared two-phase engine. SATB transfers have priority at vertical
    // blank. A pending VRAM copy resumes with a fresh source read.
    always_ff @(posedge clk) begin
        if (reset) begin
            dma_running <= 0;
            store_phase <= 0;
            sat_pending <= 0;
            sat_running <= 0;
            sat_offset <= 0;
            sat_delay <= 0;
        end else begin
            if (begin_sat)
                sat_delay <= 3;
            else if (start_line && (sat_delay > 1 || sat_irq))
                sat_delay <= sat_delay - 1'b1;
            if (copy_done)
                dma_running <= 0;
            if (dma_start)
                dma_running <= 1;
            if (begin_sat) begin
                sat_pending <= 0;
                sat_running <= 1;
                sat_offset <= 0;
            end else if (sat_store) begin
                sat_offset <= sat_offset + 1'b1;
                if (sat_done)
                    sat_running <= 0;
            end
            if (request_sat)
                sat_pending <= 1;
            if (begin_sat || prefetch || (dma_start && !sat_running))
                store_phase <= 0;
            else if (dma_slot)
                store_phase <= !store_phase;
        end
    end

    // Background plane. A BYR write reloads the scroll counter on the
    // next scanline. An eight-pixel tile needs one BAT and two pattern
    // reads. Start four dots ahead and alternate two tile latches so the
    // old tile is still available through its rightmost pixel.
    logic [9:0] line_scroll;
    logic [8:0] row;
    logic reload_row;
    logic [1:0] enabled;
    always_ff @(posedge clk) begin
        if (reset) begin
            line_scroll <= 0;
            row <= 0;
            reload_row <= 0;
            enabled <= 0;
        end else begin
            if (start_line) begin
                enabled <= layers;
                line_scroll <= scroll_x;
                row <= (!in_frame || ypos == 0 || reload_row) ? scroll_y : row + 1'b1;
                reload_row <= 0;
            end
            if ((reg_lo || reg_hi) && index == BYR)
                reload_row <= 1;
        end
    end
    wire [9:0] column = xpos + line_scroll;
    wire [9:0] lookahead = column + 10'd4;
    wire [5:0] map_row = {map_size[2] && row[8],row[7:3]};
    logic [14:0] bat;
    always_comb begin
        case (map_size[1:0])
            0: bat = {4'd0,map_row,lookahead[7:3]};
            1: bat = {3'd0,map_row,lookahead[8:3]};
            default: bat = {2'd0,map_row,lookahead[9:3]};
        endcase
    end
    typedef enum logic [1:0] {IDLE, ATTRIBUTE, LOWER, UPPER} bg_state_t;
    bg_state_t bg_state;
    logic [10:0] tile;
    logic slot;
    logic [3:0] palette [0:1];
    logic [15:0] low_planes [0:1], high_planes [0:1];
    wire start_tile = draw && in_frame && enabled[1] && lookahead[2:0] == 0;
    wire bg_fetch = start_tile || bg_state == ATTRIBUTE || bg_state == LOWER;
    logic [14:0] sprite_address;
    always_comb begin
        if (start_tile)
            port_b = bat;
        else if (bg_state == ATTRIBUTE)
            port_b = {b_data[10:0],1'b0,row[2:0]};
        else if (bg_state == LOWER)
            port_b = {tile,1'b1,row[2:0]};
        else
            port_b = sprite_address;
    end
    always_ff @(posedge clk) begin
        if (reset || end_line) begin
            bg_state <= IDLE;
            slot <= 0;
            tile <= 0;
        end else if (ce) begin
            case (bg_state)
                IDLE: if (start_tile) begin
                    slot <= lookahead[3];
                    bg_state <= ATTRIBUTE;
                end
                ATTRIBUTE: begin
                    palette[slot] <= b_data[15:12];
                    tile <= b_data[10:0];
                    bg_state <= LOWER;
                end
                LOWER: begin
                    low_planes[slot] <= b_data;
                    bg_state <= UPPER;
                end
                UPPER: begin
                    high_planes[slot] <= b_data;
                    bg_state <= IDLE;
                end
            endcase
        end
    end
    wire [2:0] bit_x = ~column[2:0];
    wire [15:0] lo = low_planes[column[3]];
    wire [15:0] hi = high_planes[column[3]];
    wire [3:0] pen = plane_mask & {hi[{1'b1,bit_x}], hi[{1'b0,bit_x}],
                                   lo[{1'b1,bit_x}], lo[{1'b0,bit_x}]};
    wire [7:0] background = enabled[1] && (|pen) ? {palette[column[3]],pen} : 0;

    // Assemble the four words of each SAT entry before publishing it.
    logic [63:0] sat [0:63];
    logic [47:0] sat_words;
    logic [63:0] entry;
    // Padding and unused pattern bits in the 64-bit SAT format.
    wire _unused = &{1'b0,entry[62],entry[58:57],entry[54:52],
                     entry[47:42],entry[32:26],entry[15:10]};
    logic sat_valid;
    logic [10:0] tick;
    always_ff @(posedge clk) begin
        if (sat_store && !reset) begin
            case (sat_offset[1:0])
                0: sat_words[15:0] <= a_data;
                1: sat_words[31:16] <= a_data;
                2: sat_words[47:32] <= a_data;
                3: sat[sat_offset[7:2]] <= {a_data,sat_words};
            endcase
        end
        if (ce)
            entry <= sat[tick[7:2]];
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            sat_valid <= 0;
            tick <= 0;
        end else begin
            if (sat_done)
                sat_valid <= 1;
            if (ce)
                tick <= end_line ? 0 : tick + 1'b1;
        end
    end

    // Evaluate the next scanline while clearing its buffer. Each 16-dot
    // column uses one of 16 slots. Walk in SAT order for overflow, then
    // paint in reverse so a lower SAT index wins even behind the BG.
    wire [9:0] next_y = {1'b0,line} + 10'd1;
    wire [9:0] next_row = next_y - {1'b0,top};
    wire [9:0] dy = next_row + 10'd64 - entry[9:0];
    wire [1:0] height = entry[61:60];
    wire tall = |height;
    wire wide = entry[56];
    wire flip_x = entry[59];
    wire right = tick[1];
    wire [5:0] sy = dy[5:0] ^ {6{entry[63]}};
    wire [8:0] pattern = {entry[41:36],
                          height[1] ? sy[5] : entry[35],
                          tall ? sy[4] : entry[34],
                          wide ? (right ^ flip_x) : entry[33]};
    wire [9:0] sx = entry[25:16] - (right ? 10'd16 : 10'd32);
    wire on_row = dy < (height[1] ? 10'd64 : tall ? 10'd32 : 10'd16);
    wire evaluate = tick < 256 && sat_valid && next_row <= {1'b0,vdw} &&
                    on_row && (tick[1:0] == 1 || (wide && tick[1:0] == 2));
    logic [29:0] slots [0:15];
    logic [4:0] count;
    logic excess;
    wire [29:0] cell_data = slots[count[3:0] - 1'b1];
    wire [9:0] cell_x = cell_data[28:19];
    wire [4:0] cell_attr = cell_data[17:13];

    // At divide-by-two the longest possible scanline has 682 whole
    // dots. Clearing 684 entries leaves 681 master clocks for painting.
    // The BG can reserve three consecutive reads per eight dots.
    wire clear_line = tick < 684;
    logic [2:0] plane;
    logic fetch_pending, painting;
    logic [3:0] offset;
    logic [15:0] planes [0:3];
    wire fetch_sprite = !clear_line && count != 0 && !painting &&
                        plane < 4 && !bg_fetch;
    assign sprite_address = {cell_data[12:4],plane[1:0],cell_data[3:0]};
    always_ff @(posedge clk) begin
        if (reset || end_line) begin
            count <= 0;
            painting <= 0;
            fetch_pending <= 0;
            plane <= 0;
            offset <= 0;
        end else if (ce) begin
            if (evaluate && count < 16) begin
                slots[count[3:0]] <= {tick[7:2] == 0,sx,flip_x,
                                      entry[55],entry[51:48],pattern,sy[3:0]};
                count <= count + 1'b1;
            end
            fetch_pending <= fetch_sprite;
            if (fetch_sprite)
                plane <= plane + 1'b1;
            if (fetch_pending) begin
                planes[plane[1:0] - 1'b1] <= b_data;
                if (plane == 4)
                    painting <= 1;
            end
            if (painting) begin
                offset <= offset + 1'b1;
                if (offset == 15) begin
                    count <= count - 1'b1;
                    painting <= 0;
                    plane <= 0;
                end
            end
        end
    end
    always_ff @(posedge clk) begin
        if (reset || start_line)
            excess <= 0;
        else if (ce && evaluate && count == 16)
            excess <= 1;
    end

    // One bank feeds the display, the other is being drawn. Read the
    // previous pixel a clock before overwriting it to retain collisions
    // involving sprite zero without depending on RAM read-during-write.
    logic [9:0] pixels_a [0:1023], pixels_b [0:1023];
    logic [9:0] pixel_a, pixel_b;
    logic bank, stamp, zero;
    logic [9:0] stamp_x;
    logic [8:0] stamp_data;
    wire [3:0] bit_s = cell_data[18] ? offset : ~offset;
    wire [3:0] ink = {planes[3][bit_s],planes[2][bit_s],
                      planes[1][bit_s],planes[0][bit_s]};
    wire [9:0] paint_x = clear_line ? tick[9:0] : cell_x + {6'd0,offset};
    wire [3:0] previous = bank ? pixel_a[3:0] : pixel_b[3:0];
    wire [9:0] sprite = bank ? pixel_b : pixel_a;
    wire [9:0] stamp_pixel = {zero && (|previous),stamp_data};
    always_ff @(posedge clk) begin
        if (reset) begin
            bank <= 0;
            stamp <= 0;
            zero <= 0;
            stamp_x <= 0;
            stamp_data <= 0;
        end else if (ce) begin
            if (end_line)
                bank <= !bank;
            stamp <= clear_line || (painting && (|ink));
            stamp_x <= paint_x;
            stamp_data <= clear_line ? 9'd0 : {cell_attr,ink};
            zero <= painting && cell_data[29];
        end
    end
    always_ff @(posedge clk) begin
        if (ce) begin
            pixel_a <= pixels_a[bank ? paint_x : xpos];
            pixel_b <= pixels_b[bank ? xpos : paint_x];
            if (stamp && !reset) begin
                if (bank)
                    pixels_a[stamp_x] <= stamp_pixel;
                else
                    pixels_b[stamp_x] <= stamp_pixel;
            end
        end
    end

    wire opaque_sprite = sat_valid && enabled[0] && (|sprite[3:0]);
    always_comb begin
        if (!active || enabled == 0)
            color = 9'h100;
        else if (opaque_sprite && (sprite[8] || background == 0))
            color = {1'b1,sprite[7:0]};
        else
            color = {1'b0,background};
    end

    // Only enabled sources can set status. Reading it acknowledges all six
    // latched events. A new event on the same edge remains pending.
    wire collision = draw && active && opaque_sprite && sprite[9];
    wire overflow = start_line && layers[0] && excess;
    wire [5:0] events = {vblank,copy_done,sat_irq,raster,overflow,collision};
    wire [5:0] masks = {controls[3],dma_ctrl[1:0],controls[2:0]};
    assign irq = |status;
    always_ff @(posedge clk) begin
        if (reset)
            status <= 0;
        else
            status <= (acknowledge ? 6'd0 : status) | (events & masks);
    end
endmodule
