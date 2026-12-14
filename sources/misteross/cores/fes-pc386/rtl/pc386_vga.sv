// SPDX-License-Identifier: MIT
// pc386 register-level VGA (docs/pc386-machine-design.md, "VGA").
//
// CPU side: VGA port bytes from the I/O decoder and MMIO dwords for
// A0000h-BFFFFh share one FIFO, so a posted VRAM write followed by OUT 3C5h is
// planar-processed with the old map mask. Port writes and MMIO writes post;
// port reads and MMIO reads wait until the FIFO and the write coalescer have
// drained. The planar engine turns each MMIO dword into VRAM word writes, one
// per clock: bytes that land at the same planar offset (a chain-4 dword, an
// odd/even pair) share a word. VRAM is words of 32 bits, one byte per plane,
// in HPS DDR on port 1: 65,536 of them (256 KiB) for the VGA, 524,288 (2 MiB)
// with VBE; a four-line coalescer of 32-byte lines turns word writes into
// four-beat bursts.
//
// VBE (docs/pc386-machine-design.md, "VBE"): with VBE set, ports 1CEh and
// 1CFh reach pc386_dispi, a word at a time when the CPU's access was one. With
// DISPI enabled at a depth other than 4 bits, every memory access is linear:
// VRAM byte L is plane L & 3 at offset L >> 2, so linear memory is chain-4's
// bytes. An A0000h-AFFFFh access goes to byte bank x granularity + (A & FFFFh),
// one at B0000h-BFFFFh reads 0 and writes nothing, and an LFB access (mem_lfb)
// goes to byte A; each dword is one VRAM word with its byte enables, past the
// planar engine and the latches. An LFB access with DISPI off reads FFh and
// writes nothing. Enabling DISPI without its no-clear flag zeroes all VRAM
// from a clear engine on port 1 before the next FIFO entry.
//
// Address translation (CPU address A within the memory map window):
//   chain-4 (sequencer 4 bit 3)   plane A[1:0] at offset A >> 2
//   odd/even (sequencer 4 bit 2 clear)  planes A[0] ? 1,3 : 0,2 at offset A & ~1
//   planar                        every plane at offset A
// The map mask gates the planes in every mode. Reads use the same translation;
// read mode 0 returns the plane A selects (chain-4), the read map select with
// A[0] (odd/even) or the read map select, and every read loads the latches.
//
// The scanout (pc386_vga_scanout) shares port 1 for line prefetch and has
// priority over the CPU side; it owns the DAC and the capture writer on port 2.
// Port addresses are 64-bit word addresses: VRAM_BASE is the word address of
// window offset 00800000h, CAPTURE_BASE of 00A00000h.
module pc386_vga #(
    parameter bit NATIVE_CAPTURE = 0,
    parameter bit VBE = 0,
    parameter [28:0] VRAM_BASE = 29'h06100000,
    parameter [28:0] CAPTURE_BASE = 29'h06140000,
    parameter integer DOT0_N = 1007, DOT0_D = 4000,      // 25.175 MHz at 100 MHz
    parameter integer DOT1_N = 14161, DOT1_D = 50000,    // 28.322 MHz at 100 MHz
    parameter integer DOT2_N = 2, DOT2_D = 5             // 40 MHz at 100 MHz: VBE 800 x 600
) (
    input wire clk, reset,
    input wire [63:0] system_clocks,
    // VGA ports: one byte, or a DISPI word (io_word), per handshake, valid
    // held until done
    input wire io_valid, io_write, io_word,
    input wire [15:0] io_port,
    input wire [15:0] io_wdata,
    output reg io_done,
    output reg [15:0] io_rdata,
    // MMIO: dword offsets within A0000h-BFFFFh, or within the 2 MiB LFB with
    // mem_lfb. Writes post; a read is taken once and answered with rvalid.
    input wire mem_valid, mem_write, mem_lfb,
    input wire [20:2] mem_address,
    input wire [3:0] mem_byteenable,
    input wire [31:0] mem_wdata,
    output wire mem_ready,
    output reg mem_rvalid,
    output reg [31:0] mem_rdata,
    // DDR port 1: VRAM
    output reg [28:0] p1_address,
    output reg [7:0] p1_burstcount,
    output reg p1_read, p1_write,
    output wire [63:0] p1_writedata,
    output wire [7:0] p1_byteenable,
    input wire p1_waitrequest,
    input wire [63:0] p1_readdata,
    input wire p1_readdatavalid,
    // DDR port 2: capture writes
    output wire [28:0] cap_address,
    output wire [7:0] cap_burstcount,
    output wire cap_write,
    output wire [63:0] cap_writedata,
    input wire cap_waitrequest,
    // Completed capture buffers, for the presenter
    output wire [1:0] frame_buffer,
    output wire [9:0] frame_width, frame_height,
    output wire [15:0] frame_sequence,
    input wire [1:0] present_buffer,
    // Trace and counters
    output wire frame_start, frame_done, start_latched,
    output wire [15:0] frame_count,
    output wire [31:0] scanout_underflows, capture_drops
);
    // ---- Registers -----------------------------------------------------------
    reg [7:0] misc, feature;
    reg video_enable;
    reg crtc_written;  // a CRTC register written since reset
    reg [7:0] seq_index;
    reg [1:0] seq_reset;
    reg [7:0] seq_clocking;
    reg [3:0] map_mask;
    reg [5:0] char_map;
    reg seq_extended, odd_even_disable, chain_four;
    reg [7:0] gc_index;
    reg [3:0] set_reset, enable_set_reset, color_compare, color_dont_care;
    reg [2:0] rotate;
    reg [1:0] raster_op, read_map, write_mode, shift_mode, memory_map;
    reg read_mode, gc_odd_even, graphics, chain_odd_even;
    reg [7:0] bit_mask;
    reg [5:0] crtc_index;
    reg [7:0] crtc [0:24];
    reg [4:0] attr_index;
    reg attr_pas, attr_flip;
    reg [7:0] attr_mode;     // bit 4 is not stored
    reg [5:0] overscan;
    reg [3:0] plane_enable, pel_pan, color_select;
    reg [7:0] pel_mask, dac_read_index, dac_write_index;
    reg [1:0] dac_read_cycle, dac_write_cycle, dac_state;
    reg [7:0] dac_red, dac_green;   // 8 bits a component; 6-bit mode keeps them shifted left by 2
    reg [31:0] latch;
    // The palette and the CRTC's readback copy are small RAMs, read
    // asynchronously: the palette by the scanout's pixel path and by register
    // reads, the CRTC copy by register reads (the scanout reads its CRTC
    // registers from crtc). A RAM is not cleared by reset, so each entry
    // reads as zero, its reset value, until it is written after a reset.
    (* ramstyle = "MLAB" *) reg [7:0] palette_scan [0:15];
    (* ramstyle = "MLAB" *) reg [7:0] palette_cpu [0:15];
    (* ramstyle = "MLAB" *) reg [7:0] crtc_cpu [0:31];
    reg [15:0] palette_set;
    reg [24:0] crtc_set;

    // ---- Front FIFO --------------------------------------------------------------
    // {io, lfb, address[20:2] or port, byte enables, data}; a DISPI word has
    // byte enables 0011.
    localparam integer ENTRY = 1 + 1 + 19 + 4 + 32;
    wire fifo_full, fifo_empty;
    wire [4:0] fifo_count;
    wire [ENTRY-1:0] head;
    reg fifo_push, fifo_pop;
    reg [ENTRY-1:0] fifo_in;
    pc386_fifo #(.WIDTH(ENTRY), .DEPTH(16), .MLAB(1)) fifo (
        .clk(clk), .reset(reset), .push(fifo_push), .din(fifo_in), .full(fifo_full),
        .pop(fifo_pop), .dout(head), .empty(fifo_empty), .count(fifo_count)
    );
    wire head_io = head[ENTRY-1];
    wire head_lfb = head[ENTRY-2];
    wire [18:0] head_address = head[ENTRY-3 -: 19];
    wire [3:0] head_enables = head[35:32];
    wire [31:0] head_data = head[31:0];

    // ---- CPU request intake ---------------------------------------------------
    // A read (port or memory) parks here until the FIFO and coalescer drain.
    reg io_taken;
    reg read_pending, read_is_io, read_lfb;
    reg [15:0] read_port;
    reg [18:0] read_address;
    reg [3:0] read_enables;
    wire io_new = io_valid && !io_taken && !read_pending;
    wire io_write_take = io_new && io_write && !fifo_full;
    wire mem_write_take = mem_valid && mem_write && !fifo_full && !read_pending && !io_write_take;
    wire mem_read_take = mem_valid && !mem_write && !read_pending && !io_new;
    assign mem_ready = mem_write ? mem_write_take : mem_read_take;
    always @* begin
        fifo_push = io_write_take || mem_write_take;
        fifo_in = io_write_take ? {1'b1, 1'b0, 9'b0, io_port[9:0], io_word ? 4'b0011 : 4'b0001, 16'b0,
                                   io_word ? io_wdata : {8'b0, io_wdata[7:0]}}
                                : {1'b0, mem_lfb, mem_address, mem_byteenable, mem_wdata};
    end

    // ---- Planar translation --------------------------------------------------
    // A byte's planar offset from its offset in A0000h-BFFFFh, and in bit 0
    // whether it is inside the memory map and VRAM.
    function automatic [16:0] translate(input [16:0] a, input [1:0] map, input chain4, input odd_even);
        reg in_map;
        reg [16:0] offset;
        begin
            case (map)
                2'd0: begin in_map = 1'b1; offset = a; end
                2'd1: begin in_map = !a[16]; offset = {1'b0, a[15:0]}; end
                2'd2: begin in_map = a[16:15] == 2'b10; offset = {2'b0, a[14:0]}; end
                default: begin in_map = a[16:15] == 2'b11; offset = {2'b0, a[14:0]}; end
            endcase
            if (chain4) offset = {2'b0, offset[16:2]};
            else if (odd_even) offset = {offset[16:1], 1'b0};
            translate = {offset[15:0], in_map && !offset[16]};
        end
    endfunction

    // The four bytes of a dword share whether they are inside and offset bits
    // 15:2; bits 1:0 are byte 0's in chain-4, {b[1], 0} in odd/even and b in
    // planar mode. So one translation per dword serves all four bytes.
    function automatic [15:0] byte_at(input [15:0] dword_offset, input [1:0] b, input chain4, input odd_even);
        byte_at = chain4 ? dword_offset : odd_even ? {dword_offset[15:2], b[1], 1'b0} : {dword_offset[15:2], b};
    endfunction
    wire [15:0] head_dword, read_dword;
    wire head_inside, read_dword_inside;
    assign {head_dword, head_inside} = translate({head_address[14:0], 2'b00}, memory_map, chain_four, !odd_even_disable);
    assign {read_dword, read_dword_inside} = translate({read_address[14:0], 2'b00}, memory_map, chain_four, !odd_even_disable);

    // ---- VBE: DISPI and linear memory --------------------------------------------
    wire dispi_enabled, dispi_busy, dispi_clear, dispi_gran32, dispi_dac8, dispi_lfb;
    wire [5:0] dispi_bpp;
    wire [11:0] dispi_xres, dispi_yres;
    wire [20:0] dispi_line_offset, dispi_start;
    wire [8:0] dispi_write_bank, dispi_read_bank;
    wire [15:0] dispi_rdata;
    wire [9:0] head_port10 = head_address[9:0];
    wire head_dispi = VBE && head_io && (head_port10 == 10'h1ce || head_port10 == 10'h1cf);
    wire read_dispi = VBE && (read_port[9:0] == 10'h1ce || read_port[9:0] == 10'h1cf);
    wire dispi_write;   // the engine applies the head's DISPI write
    generate if (VBE) begin: dispi_unit
        pc386_dispi dispi (
            .clk(clk), .reset(reset),
            .write(dispi_write), .data_port(head_port10[0]), .wdata(head_data[15:0]), .busy(dispi_busy),
            .read_data_port(read_port[0]), .rdata(dispi_rdata),
            .enabled(dispi_enabled), .bpp(dispi_bpp), .xres(dispi_xres), .yres(dispi_yres),
            .line_offset(dispi_line_offset), .virtual_start(dispi_start),
            .write_bank(dispi_write_bank), .read_bank(dispi_read_bank),
            .granularity_32k(dispi_gran32), .dac_8bit(dispi_dac8), .lfb_enabled(dispi_lfb),
            .clear(dispi_clear)
        );
    end else begin: no_dispi
        assign {dispi_enabled, dispi_busy, dispi_clear, dispi_gran32, dispi_dac8, dispi_lfb} = 0;
        assign {dispi_bpp, dispi_xres, dispi_yres, dispi_line_offset, dispi_start} = 0;
        assign {dispi_write_bank, dispi_read_bank, dispi_rdata} = 0;
    end endgenerate
    wire linear = VBE && dispi_enabled && dispi_bpp != 6'd4;
    wire lfb_active = linear && dispi_lfb;
    // An access's VRAM word in linear memory, and whether it has one: an LFB
    // offset is the byte; A0000h-AFFFFh goes through the bank; past the
    // memory, B0000h-BFFFFh, or an LFB access unless DISPI and ENABLE bit 6 are active, it has none.
    function automatic [19:0] linear_word(input lfb, input [18:0] address, input [8:0] bank, input gran32,
                                          input on);
        reg [24:0] byte_address;
        begin
            byte_address = ({16'b0, bank} << (gran32 ? 15 : 16)) + {8'b0, address[13:0], 2'b00};
            if (lfb) linear_word = {on, address};
            else linear_word = {on && !address[14] && byte_address[24:21] == 4'd0, byte_address[20:2]};
        end
    endfunction
    wire head_linear_ok, read_linear_ok;
    wire [18:0] head_linear_word, read_linear_word;
    assign {head_linear_ok, head_linear_word} = linear_word(head_lfb, head_address, dispi_write_bank, dispi_gran32,
                                                            head_lfb ? lfb_active : linear);
    assign {read_linear_ok, read_linear_word} = linear_word(read_lfb, read_address, dispi_read_bank, dispi_gran32,
                                                            read_lfb ? lfb_active : linear);
    wire head_linear = linear || head_lfb;   // past the planar engine
    wire read_linear = linear || read_lfb;
    reg [15:0] read_offset [0:3];
    reg [3:0] byte_planes [0:3];
    wire [3:0] byte_inside = {4{head_inside}};
    wire [3:0] read_inside = {4{read_dword_inside}};
    integer b;
    always @* begin
        for (b = 0; b < 4; b = b + 1) begin
            byte_planes[b] = chain_four ? 4'b0001 << b[1:0] :
                             !odd_even_disable ? (b[0] ? 4'b1010 : 4'b0101) : 4'b1111;
            read_offset[b] = byte_at(read_dword, b[1:0], chain_four, !odd_even_disable);
        end
    end

    function automatic [7:0] alu(input [1:0] op, input [7:0] value, input [7:0] latched);
        case (op)
            2'd0: alu = value;
            2'd1: alu = value & latched;
            2'd2: alu = value | latched;
            default: alu = value ^ latched;
        endcase
    endfunction
    // One plane's new byte for a CPU byte under the write mode.
    function automatic [7:0] plane_value(input [1:0] mode, input [7:0] cpu, input [7:0] latched,
                                         input sr, input esr, input [2:0] rot, input [1:0] op, input [7:0] mask);
        reg [7:0] rotated, value, merge;
        begin
            rotated = (cpu >> rot) | (cpu << (4'd8 - {1'b0, rot}));
            merge = mask;
            case (mode)
                2'd0: value = esr ? {8{sr}} : rotated;
                2'd2: value = {8{cpu[0]}};   // the caller passes the plane's colour bit in bit 0
                2'd3: begin value = {8{sr}}; merge = mask & rotated; end
                default: value = latched;
            endcase
            plane_value = mode == 2'd1 ? latched : (alu(op, value, latched) & merge) | (latched & ~merge);
        end
    endfunction

    // ---- Planar engine -----------------------------------------------------------
    // Group: the first remaining enabled byte's offset and every remaining byte
    // at that offset (every live byte in chain-4, the first's pair in odd/even,
    // the first alone in planar mode). Each plane takes its byte from the
    // group member that targets it.
    reg [3:0] remaining;
    reg head_loaded;
    wire [3:0] pending_bytes = head_loaded ? remaining : head_enables;
    wire [3:0] live = head_linear ? pending_bytes & {4{head_linear_ok}} :
                      pending_bytes & byte_inside & {4{video_enable}};
    reg [1:0] first;
    reg [3:0] group;
    reg [3:0] group_planes;
    reg [7:0] plane_cpu [0:3];
    reg [31:0] group_word;
    integer g, p;
    always @* begin
        first = 0;
        for (g = 3; g >= 0; g = g - 1) if (live[g]) first = g[1:0];
        group = head_linear ? live :
                live & (chain_four ? 4'b1111 : !odd_even_disable ? (first[1] ? 4'b1100 : 4'b0011) :
                                                                   4'b0001 << first);
        group_planes = 0;
        for (p = 0; p < 4; p = p + 1) plane_cpu[p] = 0;
        for (g = 0; g < 4; g = g + 1)
            if (group[g]) begin
                group_planes = group_planes | byte_planes[g];
                for (p = 0; p < 4; p = p + 1)
                    if (byte_planes[g][p]) plane_cpu[p] = head_data[8 * g +: 8];
            end
        for (p = 0; p < 4; p = p + 1)
            group_word[8 * p +: 8] = plane_value(write_mode,
                write_mode == 2'd2 ? {7'b0, plane_cpu[p][p]} : plane_cpu[p],
                latch[8 * p +: 8], set_reset[p], enable_set_reset[p], rotate, raster_op, bit_mask);
    end
    // A linear dword is one word: its bytes are the planes.
    wire [31:0] write_word = head_linear ? head_data : group_word;
    wire [3:0] group_enables = head_linear ? live : group_planes & map_mask;

    // ---- Coalescer -----------------------------------------------------------------
    // Four 32-byte lines (eight VRAM words, four DDR beats) kept as a queue in
    // allocation order; the oldest drains first. A write that hits the draining
    // line waits for it.
    reg line_valid [0:3];
    reg [15:0] line_tag [0:3];
    reg [31:0] line_mask [0:3];
    reg [1:0] line_head, line_tail;
    reg [2:0] lines_used;
    reg draining;
    reg [1:0] drain_beat;
    reg drain_prepared;
    reg [6:0] idle;
    reg flush_all;
    wire word_valid;
    wire [18:0] word_offset = head_linear ? head_linear_word :
                              {3'b0, byte_at(head_dword, first, chain_four, !odd_even_disable)};
    wire [15:0] word_tag = word_offset[18:3];
    reg hit;
    reg [1:0] hit_line;
    integer l, n;   // each always block keeps its own loop variable
    always @* begin
        hit = 0;
        hit_line = 0;
        for (l = 0; l < 4; l = l + 1)
            if (line_valid[l] && line_tag[l] == word_tag) begin hit = 1; hit_line = l[1:0]; end
    end
    wire hit_draining = hit && draining && hit_line == line_tail;
    wire word_accept = word_valid && !hit_draining && (hit || lines_used != 3'd4);
    wire [1:0] word_line = hit ? hit_line : line_head;
    wire coalescer_empty = lines_used == 0 && !draining;

    // Line data: 16 entries of one beat, written a word at a time.
    wire [63:0] drain_data;
    wire drain_accept = p1_write && !p1_waitrequest;
    wire [1:0] drain_next = drain_beat + {1'b0, drain_accept};
    pc386_ram #(.WIDTH(64), .DEPTH(16), .BYTES(8)) line_data (
        .clk(clk), .write(word_accept), .waddress({word_line, word_offset[2:1]}),
        .wdata({write_word, write_word}),
        .wbyteenable(word_offset[0] ? {group_enables, 4'b0} : {4'b0, group_enables}),
        .read(1'b1), .raddress({line_tail, drain_prepared ? drain_next : 2'd0}), .rdata(drain_data)
    );

    // ---- Engine ----------------------------------------------------------------------
    localparam [2:0] E_RUN = 3'd0, E_READ_DRAIN = 3'd1, E_READ_ISSUE = 3'd2, E_READ_WAIT = 3'd3,
                     E_READ_ANSWER = 3'd4, E_IO_READ = 3'd5, E_CLEAR_DRAIN = 3'd6, E_CLEAR = 3'd7;
    reg [2:0] engine;
    assign dispi_write = engine == E_RUN && !fifo_empty && head_dispi && !dispi_busy;
    assign word_valid = engine == E_RUN && !fifo_empty && !head_io && live != 0;
    // The head retires when its last group is written, or at once for a
    // register write or an access entirely outside the window; a DISPI write
    // once pc386_dispi takes it.
    wire head_retire = engine == E_RUN && !fifo_empty &&
                       (head_io ? !head_dispi || dispi_write : live == 0 || (word_accept && (live & ~group) == 0));
    always @* fifo_pop = head_retire;
    reg [1:0] read_lowest, read_highest;
    integer r;
    always @* begin
        read_lowest = 0; read_highest = 0;
        for (r = 3; r >= 0; r = r - 1) if (read_enables[r] && read_inside[r]) read_lowest = r[1:0];
        for (r = 0; r < 4; r = r + 1) if (read_enables[r] && read_inside[r]) read_highest = r[1:0];
    end
    // The dword's bytes share offset bits 15:2, so a read is one beat, or two
    // when its enabled bytes straddle offset bit 1.
    wire read_low_bit = read_offset[read_lowest][1];
    wire [17:0] read_first_beat = read_linear ? read_linear_word[18:1] : {3'b0, read_dword[15:2], read_low_bit};
    wire [2:0] read_beat_count = read_linear ? 3'd1 : {2'b0, !read_low_bit && read_offset[read_highest][1]} + 3'd1;
    reg [2:0] read_received;
    wire cpu_read_data;
    reg [7:0] register_value;
    wire [7:0] status;

    // ---- Port 1 arbiter ----------------------------------------------------------
    // The scanout's single-beat reads go first; a drain burst, once started,
    // finishes. Read data returns in order, tagged by owner.
    wire scan_request;
    wire [17:0] scan_beat;
    reg clear_active, clear_wrapped;
    reg [17:0] clear_beat;
    reg [4:0] clear_left;
    wire clear_done = clear_beat == 18'd0 && clear_wrapped;
    wire scan_grant = scan_request && !p1_read && !p1_write && !draining_active && !clear_active;
    reg draining_active;
    wire cpu_read_issue = engine == E_READ_ISSUE && !p1_read && !p1_write && !scan_request;
    wire owner_full, owner_empty, owner_scan;
    wire [4:0] owner_fill;
    wire [2:0] owner_beats;
    reg [2:0] owner_count;
    pc386_fifo #(.WIDTH(4), .DEPTH(16)) owners (
        .clk(clk), .reset(reset),
        .push(scan_grant || cpu_read_issue),
        .din(scan_grant ? 4'b1001 : {1'b0, read_beat_count}),
        .full(owner_full), .pop(p1_readdatavalid && owner_count + 3'd1 == owner_beats),
        .dout({owner_scan, owner_beats}), .empty(owner_empty), .count(owner_fill)
    );
    wire scan_response = p1_readdatavalid && owner_scan;
    assign cpu_read_data = p1_readdatavalid && !owner_scan;

    always @(posedge clk) begin
        if (reset) begin
            p1_read <= 0; p1_write <= 0; p1_address <= 0; p1_burstcount <= 0; owner_count <= 0;
            draining <= 0; draining_active <= 0; drain_beat <= 0; drain_prepared <= 0;
            clear_active <= 0; clear_beat <= 0; clear_left <= 0;
        end else begin
            if (p1_readdatavalid) owner_count <= owner_count + 3'd1 == owner_beats ? 3'd0 : owner_count + 3'd1;
            if (p1_read && !p1_waitrequest) p1_read <= 0;
            if (scan_grant) begin
                p1_read <= 1; p1_address <= VRAM_BASE + {11'b0, scan_beat}; p1_burstcount <= 8'd1;
            end else if (cpu_read_issue) begin
                p1_read <= 1; p1_address <= VRAM_BASE + {11'b0, read_first_beat};
                p1_burstcount <= {5'b0, read_beat_count};
            end
            // Clear: 16-beat bursts of zeros over all 2 MiB, between scanout reads.
            if (engine == E_CLEAR && !clear_active && !p1_read && !p1_write && !scan_request && clear_left == 0 &&
                !clear_done) begin
                clear_active <= 1;
                p1_write <= 1;
                p1_address <= VRAM_BASE + {11'b0, clear_beat};
                p1_burstcount <= 8'd16;
                clear_left <= 5'd16;
            end else if (clear_active && !p1_waitrequest) begin
                clear_left <= clear_left - 5'd1;
                clear_beat <= clear_beat + 18'd1;
                if (clear_left == 5'd1) begin p1_write <= 0; clear_active <= 0; end
            end
            // Drain: a prepare clock reads beat 0, then four beats go out.
            if (!draining && lines_used != 0 &&
                (lines_used == 3'd4 && word_valid && !hit || flush_all || idle == 7'd64)) begin
                draining <= 1;
                drain_prepared <= 0;
                drain_beat <= 0;
            end else if (draining && !draining_active && !drain_prepared) begin
                drain_prepared <= 1;
            end else if (draining && !draining_active && drain_prepared && !p1_read && !p1_write && !scan_request &&
                         !clear_active) begin
                draining_active <= 1;
                p1_write <= 1;
                p1_address <= VRAM_BASE + {11'b0, line_tag[line_tail], 2'b00};
                p1_burstcount <= 8'd4;
            end else if (draining_active && drain_accept) begin
                drain_beat <= drain_next;
                if (drain_beat == 2'd3) begin
                    p1_write <= 0;
                    draining_active <= 0;
                    draining <= 0;
                    drain_prepared <= 0;
                end
            end
        end
    end
    // The RAM reads drain_next, so its output is the beat on the port: it
    // moves to the next beat in the clock after one is taken.
    // Every clear beat is zero with all bytes written.
    always @(posedge clk)
        if (reset || engine != E_CLEAR) clear_wrapped <= 0;
        else if (clear_active && !p1_waitrequest && clear_beat == 18'h3ffff) clear_wrapped <= 1;
    assign p1_writedata = clear_active ? 64'd0 : drain_data;
    assign p1_byteenable = clear_active ? 8'hff : line_mask[line_tail][8 * drain_beat +: 8];
    wire drain_retire = draining_active && drain_accept && drain_beat == 2'd3;

    always @(posedge clk) begin
        if (reset) begin
            for (n = 0; n < 4; n = n + 1) begin line_valid[n] <= 0; line_tag[n] <= 0; line_mask[n] <= 0; end
            line_head <= 0; line_tail <= 0; lines_used <= 0; idle <= 0;
        end else begin
            idle <= word_accept || lines_used == 0 ? 7'd0 : idle == 7'd64 ? idle : idle + 7'd1;
            if (word_accept && !hit) begin
                line_valid[line_head] <= 1;
                line_tag[line_head] <= word_tag;
                line_mask[line_head] <= {28'b0, group_enables} << {word_offset[2:0], 2'b00};
                line_head <= line_head + 1'b1;
            end else if (word_accept)
                line_mask[hit_line] <= line_mask[hit_line] | ({28'b0, group_enables} << {word_offset[2:0], 2'b00});
            if (drain_retire) begin
                line_valid[line_tail] <= 0;
                line_mask[line_tail] <= 0;
                line_tail <= line_tail + 1'b1;
            end
            lines_used <= lines_used + {2'b0, word_accept && !hit} - {2'b0, drain_retire};
        end
    end

    // ---- Engine and register file -----------------------------------------------
    wire [9:0] head_port = head_address[9:0];
    wire mono = !misc[0];
    // Ports Bochs's VGA claims; the rest of 3B0h-3DFh reads FFh.
    function automatic claimed(input [9:0] port, input mono_mode);
        claimed = ((port == 10'h3b4 || port == 10'h3b5 || port == 10'h3ba) && mono_mode) ||
                  (port >= 10'h3c0 && port <= 10'h3cf) ||
                  ((port == 10'h3d4 || port == 10'h3d5 || port == 10'h3da) && !mono_mode);
    endfunction
    wire [7:0] head_byte = head_data[7:0];
    wire head_claimed = claimed(head_port, mono) && (video_enable || head_port == 10'h3c3);
    wire crtc_protected = crtc[17][7] && crtc_index < 6'd8;
    integer i;

    // Register read value, with Bochs's masks; the read's side effects
    // (flip-flop, DAC read index) are applied with it.
    wire [7:0] dac_read_data;   // the component as stored, 8 bits
    wire [3:0] scan_palette_index;
    wire [7:0] scan_palette = palette_set[scan_palette_index] ? palette_scan[scan_palette_index] : 8'h00;
    wire [7:0] attr_read = attr_index < 5'd16 ? (palette_set[attr_index[3:0]] ? palette_cpu[attr_index[3:0]] : 8'h00) :
                           attr_index == 5'h10 ? attr_mode :
                           attr_index == 5'h11 ? {2'b0, overscan} :
                           attr_index == 5'h12 ? {4'b0, plane_enable} :
                           attr_index == 5'h13 ? {4'b0, pel_pan} :
                           attr_index == 5'h14 ? {4'b0, color_select} : 8'h00;
    reg [7:0] gc_read, seq_read;
    always @* begin
        case (gc_index)
            8'd0: gc_read = {4'b0, set_reset};
            8'd1: gc_read = {4'b0, enable_set_reset};
            8'd2: gc_read = {4'b0, color_compare};
            8'd3: gc_read = {3'b0, raster_op, rotate};
            8'd4: gc_read = {6'b0, read_map};
            8'd5: gc_read = {1'b0, shift_mode, gc_odd_even, read_mode, 1'b0, write_mode};
            8'd6: gc_read = {4'b0, memory_map, chain_odd_even, graphics};
            8'd7: gc_read = {4'b0, color_dont_care};
            8'd8: gc_read = bit_mask;
            default: gc_read = 8'h00;
        endcase
        case (seq_index)
            8'd0: seq_read = {6'b0, seq_reset};
            8'd1: seq_read = seq_clocking;
            8'd2: seq_read = {4'b0, map_mask};
            8'd3: seq_read = {2'b0, char_map};
            8'd4: seq_read = {4'b0, chain_four, odd_even_disable, seq_extended, 1'b0};
            default: seq_read = 8'h00;
        endcase
        register_value = 8'hff;
        if (claimed(read_port[9:0], mono) && (video_enable || read_port[9:0] == 10'h3c3))
            case (read_port[9:0])
                10'h3c0: register_value = {2'b0, attr_pas, attr_index};
                10'h3c1: register_value = attr_read;
                10'h3c2: register_value = 8'h00;
                10'h3c3: register_value = {7'b0, video_enable};
                10'h3c4: register_value = seq_index;
                10'h3c5: register_value = seq_read;
                10'h3c6: register_value = pel_mask;
                10'h3c7: register_value = {6'b0, dac_state};
                10'h3c8: register_value = dac_write_index;
                10'h3c9: register_value = dac_state == 2'd3 ? (dispi_dac8 ? dac_read_data : {2'b0, dac_read_data[7:2]}) :
                                                              8'h3f;
                10'h3ca: register_value = feature;
                10'h3cc: register_value = {misc[7:5], 1'b0, misc[3:0]};
                10'h3ce: register_value = gc_index;
                10'h3cf: register_value = gc_read;
                10'h3b4, 10'h3d4: register_value = {2'b0, crtc_index};
                10'h3b5, 10'h3d5: register_value = crtc_index <= 6'd24 ?
                                                       (crtc_set[crtc_index[4:0]] ? crtc_cpu[crtc_index[4:0]] : 8'h00) :
                                                   crtc_index == 6'h22 ? latch[8 * read_map +: 8] : 8'h00;
                10'h3ba, 10'h3da: register_value = status;
                default: register_value = 8'h00;
            endcase
    end

    // MMIO read result, a byte at a time as each byte's beat arrives: the
    // word at its offset, then read mode 1 sets a bit where every plane not in
    // colour don't care matches its colour compare bit. Bytes not read stay
    // FFh. The registers it uses cannot change while the read is out: the
    // engine applies no FIFO entry until it answers.
    reg [31:0] read_result;
    reg [31:0] word_of [0:3];
    reg [3:0] byte_arrives;
    reg [7:0] compare_byte [0:3];
    reg [7:0] result_byte [0:3];
    integer k;
    always @* begin
        for (k = 0; k < 4; k = k + 1) begin
            word_of[k] = read_offset[k][0] ? p1_readdata[63:32] : p1_readdata[31:0];
            byte_arrives[k] = cpu_read_data && read_enables[k] && read_inside[k] &&
                              read_received[0] == (read_offset[k][1] ^ read_low_bit);
            compare_byte[k] = ~(((word_of[k][7:0] ^ {8{color_compare[0]}}) & {8{color_dont_care[0]}}) |
                                ((word_of[k][15:8] ^ {8{color_compare[1]}}) & {8{color_dont_care[1]}}) |
                                ((word_of[k][23:16] ^ {8{color_compare[2]}}) & {8{color_dont_care[2]}}) |
                                ((word_of[k][31:24] ^ {8{color_compare[3]}}) & {8{color_dont_care[3]}}));
            if (read_mode) result_byte[k] = compare_byte[k];
            else if (chain_four) result_byte[k] = word_of[k][8 * {k[1:0]} +: 8];
            else if (!odd_even_disable) result_byte[k] = word_of[k][8 * {read_map[1], k[0]} +: 8];
            else result_byte[k] = word_of[k][8 * read_map +: 8];
        end
    end

    // A linear read: the dword's bytes from one VRAM word.
    wire [31:0] linear_read_word = read_linear_word[0] ? p1_readdata[63:32] : p1_readdata[31:0];
    integer q;
    // A register write the engine applies this clock, for the RAM copies.
    wire port_write = !reset && engine == E_RUN && !fifo_empty && head_io && head_claimed;
    wire palette_write = port_write && head_port == 10'h3c0 && attr_flip && attr_index < 5'd16;
    // CRTC 0-7 are write-protected by CRTC 11h bit 7, except CRTC 7's bit 4.
    wire crtc_write = (head_port == 10'h3b5 || head_port == 10'h3d5) && crtc_index <= 6'd24 &&
                      (!crtc_protected || crtc_index == 6'd7);
    wire [7:0] crtc_value = crtc_protected ? {crtc[7][7:5], head_byte[4], crtc[7][3:0]} : head_byte;
    always @(posedge clk) begin
        if (palette_write) begin
            palette_scan[attr_index[3:0]] <= head_byte;
            palette_cpu[attr_index[3:0]] <= head_byte;
        end
        if (port_write && crtc_write) crtc_cpu[crtc_index[4:0]] <= crtc_value;
    end
    wire dac_write = engine == E_RUN && !fifo_empty && head_io && head_claimed &&
                     head_port == 10'h3c9 && dac_write_cycle == 2'd2;
    // A component as the DAC keeps it: 8 bits, or 6 shifted left by 2.
    wire [7:0] dac_component = dispi_dac8 ? head_byte : {head_byte[5:0], 2'b00};
    always @(posedge clk) begin
        io_done <= 0;
        mem_rvalid <= 0;
        if (!io_valid) io_taken <= 0;
        if (reset) begin
            engine <= E_RUN; io_taken <= 0; read_pending <= 0; read_is_io <= 0;
            read_port <= 0; read_address <= 0; read_lfb <= 0; read_enables <= 0; read_received <= 0;
            io_rdata <= 0; mem_rdata <= 0; remaining <= 0; head_loaded <= 0; flush_all <= 0;
            misc <= 8'hc3; feature <= 0; video_enable <= 1; crtc_written <= 0;
            seq_index <= 0; seq_reset <= 2'b11; seq_clocking <= 0; map_mask <= 0; char_map <= 0;
            seq_extended <= 1; odd_even_disable <= 1; chain_four <= 0;
            gc_index <= 0; set_reset <= 0; enable_set_reset <= 0; color_compare <= 0; color_dont_care <= 0;
            rotate <= 0; raster_op <= 0; read_map <= 0; write_mode <= 0; shift_mode <= 0;
            memory_map <= 2'd2; read_mode <= 0; gc_odd_even <= 0; graphics <= 0; chain_odd_even <= 0;
            bit_mask <= 0;
            crtc_index <= 0;
            for (i = 0; i < 25; i = i + 1) crtc[i] <= 0;
            attr_index <= 0; attr_pas <= 1; attr_flip <= 0;
            palette_set <= 0; crtc_set <= 0;
            attr_mode <= 8'h04; overscan <= 0; plane_enable <= 4'hf; pel_pan <= 0; color_select <= 0;
            pel_mask <= 8'hff; dac_read_index <= 0; dac_write_index <= 0;
            dac_read_cycle <= 0; dac_write_cycle <= 0; dac_state <= 2'd1; dac_red <= 0; dac_green <= 0;
            latch <= 0;
        end else begin
            // Intake: a write posts at once; a read parks.
            if (io_write_take) begin io_done <= 1; io_rdata <= 16'hffff; io_taken <= 1; end
            if (io_new && !io_write) begin
                read_pending <= 1; read_is_io <= 1; read_port <= io_port; io_taken <= 1;
            end else if (mem_read_take) begin
                read_pending <= 1; read_is_io <= 0; read_address <= mem_address; read_lfb <= mem_lfb;
                read_enables <= mem_byteenable;
            end

            if (head_retire) head_loaded <= 0;
            else if (word_accept) begin head_loaded <= 1; remaining <= live & ~group; end

            case (engine)
                E_RUN: begin
                    // Register writes, in FIFO order with the memory writes.
                    if (!fifo_empty && head_io && head_claimed) case (head_port)
                        10'h3c0: begin
                            if (!attr_flip) begin attr_index <= head_byte[4:0]; attr_pas <= head_byte[5]; end
                            else if (attr_index < 5'd16) palette_set[attr_index[3:0]] <= 1'b1;
                            else case (attr_index)
                                5'h10: attr_mode <= {head_byte[7:5], 1'b0, head_byte[3:0]};
                                5'h11: overscan <= head_byte[5:0];
                                5'h12: plane_enable <= head_byte[3:0];
                                5'h13: pel_pan <= head_byte[3:0];
                                5'h14: color_select <= head_byte[3:0];
                                default: ;
                            endcase
                            attr_flip <= !attr_flip;
                        end
                        10'h3c2: misc <= head_byte;
                        10'h3c3: video_enable <= head_byte[0];
                        10'h3c4: seq_index <= head_byte;
                        10'h3c5: case (seq_index)
                            8'd0: begin
                                if (seq_reset[0] && !head_byte[0]) char_map <= 0;
                                seq_reset <= head_byte[1:0];
                            end
                            8'd1: seq_clocking <= head_byte & 8'h3d;
                            8'd2: map_mask <= head_byte[3:0];
                            8'd3: char_map <= head_byte[5:0];
                            8'd4: begin
                                seq_extended <= head_byte[1]; odd_even_disable <= head_byte[2]; chain_four <= head_byte[3];
                            end
                            default: ;
                        endcase
                        10'h3c6: pel_mask <= head_byte;
                        10'h3c7: begin dac_read_index <= head_byte; dac_read_cycle <= 0; dac_state <= 2'd3; end
                        10'h3c8: begin dac_write_index <= head_byte; dac_write_cycle <= 0; dac_state <= 2'd0; end
                        10'h3c9: begin
                            if (dac_write_cycle == 2'd0) dac_red <= dac_component;
                            if (dac_write_cycle == 2'd1) dac_green <= dac_component;
                            dac_write_cycle <= dac_write_cycle == 2'd2 ? 2'd0 : dac_write_cycle + 2'd1;
                            if (dac_write_cycle == 2'd2) dac_write_index <= dac_write_index + 8'd1;
                        end
                        10'h3ce: gc_index <= head_byte;
                        10'h3cf: case (gc_index)
                            8'd0: set_reset <= head_byte[3:0];
                            8'd1: enable_set_reset <= head_byte[3:0];
                            8'd2: color_compare <= head_byte[3:0];
                            8'd3: begin rotate <= head_byte[2:0]; raster_op <= head_byte[4:3]; end
                            8'd4: read_map <= head_byte[1:0];
                            8'd5: begin
                                write_mode <= head_byte[1:0]; read_mode <= head_byte[3];
                                gc_odd_even <= head_byte[4]; shift_mode <= head_byte[6:5];
                            end
                            8'd6: begin
                                graphics <= head_byte[0]; chain_odd_even <= head_byte[1]; memory_map <= head_byte[3:2];
                            end
                            8'd7: color_dont_care <= head_byte[3:0];
                            8'd8: bit_mask <= head_byte;
                            default: ;
                        endcase
                        10'h3b4, 10'h3d4: crtc_index <= head_byte[5:0];
                        10'h3b5, 10'h3d5:
                            if (crtc_index <= 6'd24) begin
                                crtc_written <= 1;
                                if (crtc_write) begin
                                    crtc[crtc_index[4:0]] <= crtc_value;
                                    crtc_set[crtc_index[4:0]] <= 1'b1;
                                end
                            end
                        10'h3ba, 10'h3da: feature <= head_byte & 8'h08;
                        default: ;
                    endcase
                    // Enabling DISPI without no-clear: drain, then zero VRAM.
                    if (dispi_write && dispi_clear) begin engine <= E_CLEAR_DRAIN; flush_all <= 1; end
                    else if (read_pending && fifo_empty && !dispi_busy) begin
                        if (read_is_io) engine <= E_IO_READ;
                        else begin engine <= E_READ_DRAIN; flush_all <= 1; end
                    end
                end
                E_CLEAR_DRAIN: if (coalescer_empty) begin flush_all <= 0; engine <= E_CLEAR; end
                E_CLEAR: if (clear_done && !clear_active) engine <= E_RUN;
                E_IO_READ: begin
                    io_rdata <= read_dispi ? dispi_rdata : {8'h00, register_value};
                    io_done <= 1;
                    read_pending <= 0;
                    engine <= E_RUN;
                    if (claimed(read_port[9:0], mono) && video_enable) begin
                        if (read_port[9:0] == 10'h3ba || read_port[9:0] == 10'h3da) attr_flip <= 0;
                        if (read_port[9:0] == 10'h3c9 && dac_state == 2'd3) begin
                            dac_read_cycle <= dac_read_cycle == 2'd2 ? 2'd0 : dac_read_cycle + 2'd1;
                            if (dac_read_cycle == 2'd2) dac_read_index <= dac_read_index + 8'd1;
                        end
                    end
                end
                E_READ_DRAIN: if (coalescer_empty) begin
                    flush_all <= 0;
                    read_received <= 0;
                    // A bank window hole (B0000h-BFFFFh) reads 0, Bochs's
                    // vbe_mem_read. An absent LFB reads FFh, including when
                    // DISPI is enabled without its LFB bit.
                    if (read_linear && !read_linear_ok) begin
                        mem_rdata <= read_lfb || !linear ? 32'hffffffff : 32'h0;
                        mem_rvalid <= 1;
                        read_pending <= 0;
                        engine <= E_RUN;
                    end else if (read_linear) begin
                        read_result <= 32'hffffffff;
                        engine <= E_READ_ISSUE;
                    // Nothing inside the window, or the VGA disabled: FFh, no latch load.
                    end else if (!video_enable || (read_enables & read_inside) == 0) begin
                        mem_rdata <= 32'hffffffff;
                        mem_rvalid <= 1;
                        read_pending <= 0;
                        engine <= E_RUN;
                    end else begin
                        read_result <= 32'hffffffff;
                        engine <= E_READ_ISSUE;
                    end
                end
                E_READ_ISSUE: if (cpu_read_issue) engine <= E_READ_WAIT;
                E_READ_WAIT: if (cpu_read_data && read_linear) begin
                    for (q = 0; q < 4; q = q + 1)
                        if (read_enables[q]) read_result[8 * q +: 8] <= linear_read_word[8 * q +: 8];
                    engine <= E_READ_ANSWER;
                end else if (cpu_read_data) begin
                    for (q = 0; q < 4; q = q + 1)
                        if (byte_arrives[q]) read_result[8 * q +: 8] <= result_byte[q];
                    // Every read loads the latches from the highest byte read.
                    if (byte_arrives[read_highest]) latch <= word_of[read_highest];
                    read_received <= read_received + 3'd1;
                    if (read_received + 3'd1 == read_beat_count) engine <= E_READ_ANSWER;
                end
                E_READ_ANSWER: begin
                    mem_rdata <= read_result;
                    mem_rvalid <= 1;
                    read_pending <= 0;
                    engine <= E_RUN;
                end
                default: engine <= E_RUN;
            endcase
        end
    end

    // ---- Scanout, DAC and capture ---------------------------------------------
    pc386_vga_scanout #(
        .NATIVE_CAPTURE(NATIVE_CAPTURE), .VBE(VBE), .CAPTURE_BASE(CAPTURE_BASE),
        .DOT0_N(DOT0_N), .DOT0_D(DOT0_D), .DOT1_N(DOT1_N), .DOT1_D(DOT1_D), .DOT2_N(DOT2_N), .DOT2_D(DOT2_D)
    ) scanout (
        .clk(clk), .reset(reset), .system_clocks(system_clocks),
        .misc(misc), .video_enable(video_enable), .crtc_written(crtc_written), .seq_reset(seq_reset),
        .seq_clocking(seq_clocking),
        .char_map(char_map), .shift_mode(shift_mode), .graphics(graphics),
        .crtc0(crtc[0]), .crtc1(crtc[1]), .crtc6(crtc[6]), .crtc7(crtc[7]), .crtc8(crtc[8]), .crtc9(crtc[9]),
        .crtc10(crtc[10]), .crtc11(crtc[11]), .crtc12(crtc[12]), .crtc13(crtc[13]), .crtc14(crtc[14]),
        .crtc15(crtc[15]), .crtc16(crtc[16]), .crtc17(crtc[17]), .crtc18(crtc[18]), .crtc19(crtc[19]),
        .crtc20(crtc[20]), .crtc23(crtc[23]), .crtc24(crtc[24]),
        .attr_pas(attr_pas), .attr_mode(attr_mode), .overscan(overscan), .plane_enable(plane_enable),
        .pel_pan(pel_pan), .color_select(color_select), .pel_mask(pel_mask),
        .palette_index(scan_palette_index), .palette_value(scan_palette),
        .dac_write(dac_write), .dac_write_index(dac_write_index),
        .dac_write_data({dac_red, dac_green, dac_component}), .dac_8bit(dispi_dac8),
        .vbe_enabled(linear), .vbe_bpp(dispi_bpp), .vbe_xres(dispi_xres), .vbe_yres(dispi_yres),
        .vbe_line_offset(dispi_line_offset), .vbe_start(dispi_start),
        .dac_read_index(dac_read_index), .dac_read_cycle(dac_read_cycle), .dac_read_data(dac_read_data),
        .status(status),
        .fetch_request(scan_request), .fetch_beat(scan_beat), .fetch_grant(scan_grant),
        .fetch_valid(scan_response), .fetch_data(p1_readdata),
        .cap_address(cap_address), .cap_burstcount(cap_burstcount), .cap_write(cap_write),
        .cap_writedata(cap_writedata), .cap_waitrequest(cap_waitrequest),
        .frame_buffer(frame_buffer), .frame_width(frame_width), .frame_height(frame_height),
        .frame_sequence(frame_sequence), .present_buffer(present_buffer),
        .frame_start(frame_start), .frame_done(frame_done), .start_latched(start_latched),
        .frame_count(frame_count), .underflows(scanout_underflows), .capture_drops(capture_drops)
    );
    wire unused = ^{owner_full, owner_empty, owner_fill, fifo_count, gc_odd_even, chain_odd_even, seq_extended, crtc_index,
                    crtc[2], crtc[3], crtc[4], crtc[5], crtc[21], crtc[22]};
endmodule
