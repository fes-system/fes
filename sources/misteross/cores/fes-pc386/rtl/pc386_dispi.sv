// SPDX-License-Identifier: MIT
// pc386 VBE display interface (docs/pc386-machine-design.md, "VBE"): Bochs's
// DISPI registers behind ports 1CEh (index) and 1CFh (data), as bx_vga_c's
// vbe_read and vbe_write keep them, for hardware with MAX_XRES x MAX_YRES at
// up to MAX_BPP and MEMORY_64K x 64 KiB of video memory.
//
// The VGA's engine calls write with one port write (a byte or a word, as the
// I/O decoder split the access) and waits for !busy before the next; reads
// are combinational. Two writes take several clocks: VIRT WIDTH divides the
// video memory by the width, and X or Y OFFSET multiplies the line offset by
// Y OFFSET. Each runs one bit a clock, as Bochs's integer arithmetic gives it
// (Bit16u results truncated). clear says, with the write it applies to, that
// the write enables without VBE_DISPI_NOCLEARMEM: the VGA zeroes all video
// memory before it takes the next FIFO entry.
module pc386_dispi #(
    parameter integer MAX_XRES = 800,
    parameter integer MAX_YRES = 600,
    parameter integer MAX_BPP = 16,
    parameter integer MEMORY_64K = 32
) (
    input wire clk, reset,
    input wire write,
    input wire data_port,          // 1CFh; else 1CEh
    input wire [15:0] wdata,       // a byte write's upper byte is 0
    output wire busy,
    input wire read_data_port,
    output reg [15:0] rdata,
    // State for the VGA
    output reg enabled,
    output reg [5:0] bpp,
    output reg [11:0] xres, yres,
    output reg [20:0] line_offset,     // bytes; Bochs's Bit32u, masked to the memory
    output reg [20:0] virtual_start,   // bytes into video memory
    output reg [8:0] write_bank, read_bank,
    output reg granularity_32k,
    output reg dac_8bit,
    output reg lfb_enabled,
    output wire clear
);
    localparam integer MEMORY_BYTES = MEMORY_64K * 65536;
    localparam [15:0] ID0 = 16'hb0c0, ID5 = 16'hb0c5;
    localparam [3:0] INDEX_ID = 4'h0, INDEX_XRES = 4'h1, INDEX_YRES = 4'h2, INDEX_BPP = 4'h3,
                     INDEX_ENABLE = 4'h4, INDEX_BANK = 4'h5, INDEX_VIRT_WIDTH = 4'h6,
                     INDEX_VIRT_HEIGHT = 4'h7, INDEX_X_OFFSET = 4'h8, INDEX_Y_OFFSET = 4'h9,
                     INDEX_VIDEO_MEMORY_64K = 4'ha, INDEX_DDC = 4'hb;

    reg [15:0] index;
    reg [2:0] id_low;
    reg get_capabilities;
    reg [15:0] offset_x, offset_y, virtual_xres, virtual_yres;
    reg wide_mask;                // Bochs's vgamem_mask: all memory while enabled, else 256 KiB

    // Bochs's line offset for a virtual width at the current depth (8, 15, or 16 bpp).
    wire bpp_two = bpp == 6'd15 || bpp == 6'd16;
    function automatic [20:0] line_bytes(input [15:0] width, input two_bytes);
        line_bytes = two_bytes ? {4'b0, width, 1'b0} : {5'b0, width};
    endfunction
    wire [22:0] pixels_of_memory = bpp_two ? 23'(MEMORY_BYTES >> 1) : 23'(MEMORY_BYTES);

    // ---- Arithmetic: restoring divider + 1-clock registered offset multiply --
    localparam [1:0] S_IDLE = 2'd0, S_DIVIDE_HEIGHT = 2'd1, S_DIVIDE_WIDTH = 2'd2;
    reg [1:0] state;
    reg [4:0] step;
    reg [22:0] quotient, remainder_bits;   // restoring division: dividend shifts out of quotient
    reg [22:0] divisor;
    reg [15:0] requested_width;
    reg offset_pending;
    assign busy = state != S_IDLE || offset_pending;
    wire [22:0] trial = {remainder_bits[21:0], quotient[22]};
    wire take = trial >= divisor;

    // ---- Writes ---------------------------------------------------------------------
    wire enabling = wdata[0] && !enabled;
    assign clear = write && !busy && data_port && index == {12'd0, INDEX_ENABLE} && enabling && !wdata[7];
    always @(posedge clk) begin
        if (reset) begin
            index <= 0; id_low <= 3'd0; enabled <= 0; get_capabilities <= 0; granularity_32k <= 0;
            dac_8bit <= 0; lfb_enabled <= 0;
            xres <= 12'd640; yres <= 12'd480; bpp <= 6'd8;
            write_bank <= 0; read_bank <= 0; offset_x <= 0; offset_y <= 0;
            virtual_xres <= 16'd640; virtual_yres <= 16'd480; line_offset <= 0; virtual_start <= 0;
            wide_mask <= 0;
            state <= S_IDLE; step <= 0; quotient <= 0; remainder_bits <= 0; divisor <= 0; requested_width <= 0;
            offset_pending <= 0;
        end else begin
            if (offset_pending) begin
                virtual_start <= (21'(offset_y * line_offset[15:0]) +
                                  (bpp_two ? {4'b0, offset_x, 1'b0} : {5'b0, offset_x})) &
                                 (wide_mask ? 21'(MEMORY_BYTES - 1) : 21'h3ffff);
                offset_pending <= 0;
            end
            case (state)
                S_DIVIDE_HEIGHT, S_DIVIDE_WIDTH: begin
                    quotient <= {quotient[21:0], take};
                    remainder_bits <= take ? trial - divisor : trial;
                    step <= step + 5'd1;
                    if (step == 5'd22) begin
                        if (state == S_DIVIDE_HEIGHT) begin
                            // Bochs's Bit16u new_height.
                            if ({quotient[14:0], take} >= {4'b0, yres}) begin
                                virtual_xres <= requested_width;
                                virtual_yres <= {quotient[14:0], take};
                                line_offset <= line_bytes(requested_width, bpp_two);
                                state <= S_IDLE;
                            end else begin
                                // No decent height: the width the memory gives at yres.
                                virtual_yres <= {4'b0, yres};
                                quotient <= pixels_of_memory;
                                remainder_bits <= 0;
                                divisor <= {11'b0, yres};
                                step <= 0;
                                state <= S_DIVIDE_WIDTH;
                            end
                        end else begin
                            virtual_xres <= {quotient[14:0], take};
                            line_offset <= line_bytes({quotient[14:0], take}, bpp_two);
                            state <= S_IDLE;
                        end
                    end
                end
                default: ;
            endcase

            if (write && !busy) begin
                if (!data_port) index <= wdata;
                else case (index)
                    {12'd0, INDEX_ID}: if (wdata >= ID0 && wdata <= ID5) id_low <= wdata[2:0];
                    {12'd0, INDEX_XRES}:
                        if (!enabled && wdata >= 16'd320 && wdata <= 16'(MAX_XRES)) xres <= wdata[11:0];
                    {12'd0, INDEX_YRES}:
                        if (!enabled && wdata >= 16'd200 && wdata <= 16'(MAX_YRES)) yres <= wdata[11:0];
                    {12'd0, INDEX_BPP}:
                        if (!enabled && (wdata == 16'd0 || wdata == 16'd8 ||
                                         (MAX_BPP >= 15 && wdata == 16'd15) ||
                                         (MAX_BPP >= 16 && wdata == 16'd16)))
                            bpp <= wdata == 16'd0 ? 6'd8 : wdata[5:0];   // Bochs maps 0 to 8
                    {12'd0, INDEX_BANK}: begin
                        // Bochs: banks = memory / granularity; bits 15:14 pick
                        // the write and read banks, both when neither is set.
                        if ({7'b0, wdata[8:0]} < 16'(MEMORY_64K) << granularity_32k) begin
                            if (wdata[15:14] == 2'b00 || wdata[14]) write_bank <= wdata[8:0];
                            if (wdata[15:14] == 2'b00 || wdata[15]) read_bank <= wdata[8:0];
                        end
                    end
                    {12'd0, INDEX_ENABLE}: begin
                        if (enabling) begin
                            virtual_xres <= {4'b0, xres};
                            virtual_yres <= {4'b0, yres};
                            offset_x <= 0; offset_y <= 0; virtual_start <= 0;
                            line_offset <= line_bytes({4'b0, xres}, bpp_two);
                            wide_mask <= 1;
                        end else if (!wdata[0] && enabled) wide_mask <= 0;
                        enabled <= wdata[0];
                        get_capabilities <= wdata[1];
                        if (wdata[4] != granularity_32k) begin
                            granularity_32k <= wdata[4];
                            write_bank <= 0; read_bank <= 0;
                        end
                        dac_8bit <= wdata[5];
                        lfb_enabled <= wdata[6];
                    end
                    {12'd0, INDEX_VIRT_WIDTH}: begin
                        requested_width <= wdata == 0 ? {4'b0, xres} : wdata;
                        quotient <= pixels_of_memory;
                        remainder_bits <= 0;
                        divisor <= {7'b0, wdata == 0 ? {4'b0, xres} : wdata};
                        step <= 0;
                        state <= S_DIVIDE_HEIGHT;
                    end
                    {12'd0, INDEX_X_OFFSET}: begin offset_x <= wdata; offset_pending <= 1; end
                    {12'd0, INDEX_Y_OFFSET}: begin offset_y <= wdata; offset_pending <= 1; end
                    default: ;   // VIRT HEIGHT, VIDEO MEMORY and DDC writes do nothing here
                endcase
            end
        end
    end

    // ---- Reads ------------------------------------------------------------------------
    always @* begin
        rdata = 16'd0;
        if (!read_data_port) rdata = index;
        else case (index)
            {12'd0, INDEX_ID}: rdata = {13'h1618, id_low};
            {12'd0, INDEX_XRES}: rdata = get_capabilities ? 16'(MAX_XRES) : {4'b0, xres};
            {12'd0, INDEX_YRES}: rdata = get_capabilities ? 16'(MAX_YRES) : {4'b0, yres};
            {12'd0, INDEX_BPP}: rdata = get_capabilities ? 16'(MAX_BPP) : {10'b0, bpp};
            {12'd0, INDEX_ENABLE}: rdata = {9'b0, lfb_enabled, dac_8bit, granularity_32k,
                                            2'b0, get_capabilities, enabled};
            {12'd0, INDEX_BANK}: rdata = get_capabilities ? 16'h1000 : {7'b0, write_bank};
            {12'd0, INDEX_X_OFFSET}: rdata = offset_x;
            {12'd0, INDEX_Y_OFFSET}: rdata = offset_y;
            {12'd0, INDEX_VIRT_WIDTH}: rdata = virtual_xres;
            {12'd0, INDEX_VIRT_HEIGHT}: rdata = virtual_yres;
            {12'd0, INDEX_VIDEO_MEMORY_64K}: rdata = 16'(MEMORY_64K);
            {12'd0, INDEX_DDC}: rdata = 16'h000f;   // no DDC: Bochs's value with it off
            default: rdata = 16'd0;
        endcase
    end
endmodule
