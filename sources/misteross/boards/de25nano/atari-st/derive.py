"""DE25 derivations of the unchanged DE10 Atari ST sources."""
import hashlib

# The shared SDRAM controller forwards its clock through a Cyclone V DDR
# output cell: the pin rises on the fabric falling edge. The same relation
# here is the inverted clock itself, as the DE25 ramtest controller drives it.
CLOCK_BEGIN = b"    altddio_out #(\n"
CLOCK_END = (b"        .oe_out()\n"
             b"        /* verilator lint_on PINCONNECTEMPTY */\n"
             b"    );\n")
CLOCK_AFTER = b"    assign sdram_clk = ~clk_pin;\n"
# The ROM lives in the SDRAM above RAM and the floppy region, at halfword
# c0000. The CPU fetches it through its own memory port, so a ROM read gets the
# CPU's phase slot like a RAM read; cpu_rom selects the region.
MEMORY_PORT_BEFORE = b"    input wire [18:1] cpu_addr,\n"
MEMORY_PORT_AFTER = b"    input wire [18:1] cpu_addr,\n    input wire cpu_rom,\n"
MEMORY_MAP_BEFORE = b"            offer_addr = {8'd0, cpu_addr};\n"
MEMORY_MAP_AFTER = b"            offer_addr = {6'd0, cpu_rom, cpu_rom, cpu_addr};\n"


def retarget_memory(source):
    """Give st_memory's CPU port the ROM region; nothing else changes."""
    if (source.count(MEMORY_PORT_BEFORE) != 1 or source.count(MEMORY_MAP_BEFORE) != 1 or
            source.count(b"cpu_addr") != 2 or b"cpu_rom" in source or
            b"// Physical words 00000-3ffff hold 512 KiB ST RAM; 40000-a67ff hold the\n" not in source):
        raise ValueError("ST memory ROM region adaptation contract changed")
    result = source.replace(MEMORY_PORT_BEFORE, MEMORY_PORT_AFTER).replace(MEMORY_MAP_BEFORE, MEMORY_MAP_AFTER)
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "changes": [{"before": MEMORY_PORT_BEFORE.decode(), "after": MEMORY_PORT_AFTER.decode()},
                                {"before": MEMORY_MAP_BEFORE.decode(), "after": MEMORY_MAP_AFTER.decode()}]}


TRANSPORT_MARKER = b"// Atomic register transport shared by the bring-up and standard-core wrappers.\n"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def retarget_sdram(source):
    """Replace only the forwarded-clock DDR cell of sdram_addon_port."""
    if source.count(CLOCK_BEGIN) != 1 or source.count(CLOCK_END) != 1:
        raise ValueError("SDRAM controller clock adaptation contract changed")
    begin = source.index(CLOCK_BEGIN)
    end = source.index(CLOCK_END) + len(CLOCK_END)
    removed = source[begin:end]
    if (end < begin or b'.intended_device_family("Cyclone V")' not in removed or
            b".outclock(clk_pin)" not in removed or b".dataout(sdram_clk)" not in removed or
            removed.count(b"altddio_out") != 1 or b"altddio" in source[:begin] + source[end:]):
        raise ValueError("SDRAM controller clock adaptation contract changed")
    result = source[:begin] + CLOCK_AFTER + source[end:]
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "removed_sha256": sha(removed), "after": CLOCK_AFTER.decode()}


CACHE_BEFORE = b'(* ramstyle = "M10K" *) reg [15:0] words [0:80];'
# 81 words fill a twentieth of an M20K; the line caches are LUT RAM here.
CACHE_AFTER = b'(* ramstyle = "MLAB" *) reg [15:0] words [0:80];'

NATIVE_STREAM_EDITS = (
    (b"    input wire clk_sys, clk_pixel, reset_sys, reset_pixel, hold,\n",
     b"    input wire clk_sys, reset_sys, hold,\n"),
    (b"    input wire output_sof,\n"
     b"    input wire [16:0] output_address,\n"
     b"    output wire [8:0] output_rgb, output_border, output_raster_rgb,\n"
     b"    input wire [8:0] output_border_row, output_border_x,\n"
     b"    input wire output_border_line_start, output_border_ce,\n"
     b"    output reg output_raster_border, output_pal,\n"
     b"    output reg output_valid,\n"
     b"    output reg [8:0] output_height,\n"
     b"    output reg [31:0] debug_frames, debug_skipped, debug_underruns\n",
     b"    output reg stream_we,\n"
     b"    output reg [8:0] stream_x, stream_y, stream_rgb,\n"
     b"    output reg stream_pal,\n"
     b"    output reg stream_frame_done,\n"
     b"    output reg [31:0] debug_frames, debug_skipped, debug_underruns\n"),
    (b"    reg [1:0] write_bank;\n", b""),
    (b"    reg frame_write, frame_write_black;\n"
     b"    reg [1:0] frame_write_bank;\n"
     b"    reg [16:0] frame_write_address;\n"
     b"    reg [8:0] frame_write_rgb;\n"
     b"    always @(posedge clk_sys) begin\n"
     b"        if (reset_sys || hold || native_vblank) begin\n"
     b"            output_tick <= 1'b0; output_token <= '0;\n"
     b"            for (integer i = 0; i < OUTPUT_DELAY; i = i + 1) output_pipe[i] <= '0;\n"
     b"            frame_write <= 1'b0; frame_write_black <= 1'b1;\n"
     b"            frame_write_bank <= 2'd0; frame_write_address <= 17'd0; frame_write_rgb <= 9'd0;\n"
     b"        end else begin\n"
     b"            if (lookup_ce) output_tick <= 1'b0;\n"
     b"            if (pixel_due) begin\n"
     b"                output_tick <= 1'b1;\n"
     b"                output_pipe[0] <= {prepare_pixel, owned && border_enabled && prepared_visible,\n"
     b"                    native_display, frame_pal, sample_valid, native_blank, word_offset,\n"
     b"                    write_bank,\n"
     b"                    native_line, native_cycle, sample_x, row, 4'd0};\n"
     b"                for (integer i = 1; i < OUTPUT_DELAY; i = i + 1)\n"
     b"                    output_pipe[i] <= output_pipe[i-1];\n"
     b"                output_pipe[FETCH_RESOLVE_DELAY] <= resolved_token;\n"
     b"                output_token <= output_pipe[OUTPUT_DELAY-1];\n"
     b"            end\n"
     b"            frame_write <= write_pixel;\n"
     b"            frame_write_bank <= output_token.bank;\n"
     b"            frame_write_address <= 17'(output_row) * 17'd320 + 17'(output_x);\n"
     b"            frame_write_rgb <= pixel_rgb;\n"
     b"            frame_write_black <= !output_token.valid;\n"
     b"        end\n"
     b"    end\n",
     b"    always @(posedge clk_sys) begin\n"
     b"        if (reset_sys || hold || native_vblank) begin\n"
     b"            output_tick <= 1'b0; output_token <= '0;\n"
     b"            for (integer i = 0; i < OUTPUT_DELAY; i = i + 1) output_pipe[i] <= '0;\n"
     b"            stream_we <= 1'b0; stream_x <= 9'd0; stream_y <= 9'd0;\n"
     b"            stream_rgb <= 9'd0; stream_pal <= 1'b1;\n"
     b"        end else begin\n"
     b"            if (lookup_ce) output_tick <= 1'b0;\n"
     b"            if (pixel_due) begin\n"
     b"                output_tick <= 1'b1;\n"
     b"                output_pipe[0] <= {prepare_pixel, owned && border_enabled && prepared_visible,\n"
     b"                    native_display, frame_pal, sample_valid, native_blank, word_offset,\n"
     b"                    2'd0,\n"
     b"                    native_line, native_cycle, sample_x, row, 4'd0};\n"
     b"                for (integer i = 1; i < OUTPUT_DELAY; i = i + 1)\n"
     b"                    output_pipe[i] <= output_pipe[i-1];\n"
     b"                output_pipe[FETCH_RESOLVE_DELAY] <= resolved_token;\n"
     b"                output_token <= output_pipe[OUTPUT_DELAY-1];\n"
     b"            end\n"
     b"            stream_we <= lookup_due && output_token.visible && !lookup_hold;\n"
     b"            stream_x <= output_token.cycle_number - (output_token.pal ? 9'd8 : 9'd4);\n"
     b"            stream_y <= output_token.line_number - (output_token.pal ? 9'd34 : 9'd5);\n"
     b"            stream_rgb <= output_token.pixel ? (output_token.valid ? pixel_rgb : 9'd0) :\n"
     b"                (output_token.blank ? 9'd0 : lookup_palette[8:0]);\n"
     b"            stream_pal <= output_token.pal;\n"
     b"        end\n"
     b"    end\n"),
    (b"    wire border_start = native_vblank && bank_free && !hold;\n"
     b"    wire missing_row = display_rise && owned && enabled && active_row && !hold && !row_ready;\n"
     b"    wire border_failed = border_overflow && !border_overflow_reported;\n"
     b"    st_native_border borders (\n"
     b"        .clk_sys(clk_sys), .clk_pixel(clk_pixel), .reset_sys(reset_sys), .reset_pixel(reset_pixel),\n"
     b"        .capture_start(border_start), .capture_active(output_token.visible && !lookup_hold),\n"
     b"        .capture_pal(output_token.pal), .capture_tick(lookup_due), .capture_display(output_token.active),\n"
     b"        .capture_bank(border_start ? free_bank : output_token.bank), .native_line(output_token.line_number),\n"
     b"        .native_cycle(output_token.cycle_number), .palette_zero(output_token.blank ? 9'd0 : lookup_palette[8:0]),\n"
     b"        .capture_overflow(border_overflow), .raster_banks(raster_banks),\n"
     b"        .output_bank(output_sof && choose_valid ? choose_bank : front_bank),\n"
     b"        .output_consume_bank(front_bank),\n"
     b"        .output_sof(output_sof), .output_line_start(output_border_line_start), .output_ce(output_border_ce),\n"
     b"        .output_row(output_border_row), .output_x(output_border_x), .output_rgb(output_raster_rgb)\n"
     b"    );\n",
     b"    wire border_start = native_vblank && bank_free && !hold;\n"
     b"    wire missing_row = display_rise && owned && enabled && active_row && !hold && !row_ready;\n"
     b"    wire border_failed = border_overflow && !border_overflow_reported;\n"),
    (b"            release_meta <= 3'd0; release_sync <= 3'd0; published <= 3'd0;\n"
     b"            publication_counter <= 3'd0;\n"
     b"            owned <= 1'b0; enabled <= 1'b0; base_valid <= 1'b0;\n"
     b"            good_frame <= 1'b0; previous_display <= 1'b0; line_valid <= 1'b0;\n"
     b"            frame_pal <= 1'b1; bottom_seen <= 1'b0; border_enabled <= 1'b0; border_overflow_reported <= 1'b0; pal_banks <= 3'b111;\n"
     b"            write_bank <= 2'd0; frame_top <= 9'd63; frame_top_minus_one <= 9'd62; expected_row <= 9'd0;\n",
     b"            owned <= 1'b0; enabled <= 1'b0; base_valid <= 1'b0;\n"
     b"            good_frame <= 1'b0; previous_display <= 1'b0; line_valid <= 1'b0;\n"
     b"            frame_pal <= 1'b1; bottom_seen <= 1'b0; border_enabled <= 1'b0; border_overflow_reported <= 1'b0;\n"
     b"            frame_top <= 9'd63; frame_top_minus_one <= 9'd62; expected_row <= 9'd0;\n"
     b"            stream_frame_done <= 1'b0;\n"),
    (b"            for (b = 0; b < 3; b = b + 1) begin\n"
     b"                sequence_number[b] <= 32'd0; publication_number[b] <= 3'd0; border[b] <= 9'd0; height[b] <= 9'd200;\n"
     b"            end\n",
     b""),
    (b"            release_meta <= released; release_sync <= release_meta;\n"
     b"            previous_display <= native_display;\n",
     b"            previous_display <= native_display;\n"
     b"            stream_frame_done <= 1'b0;\n"),
    (b"                write_bank <= free_bank;\n", b""),
    (b"                    if (row == 9'd0) border[write_bank] <= palette[8:0];\n", b""),
    (b"            if (!native_vblank && owned && enabled && !hold &&\n"
     b"                native_line == frame_top + maximum_height && !output_pending && !frame_write) begin\n"
     b"                owned <= 1'b0;\n"
     b"                if (good_frame && !border_overflow && expected_row == (bottom_seen ? maximum_height : 9'd200) &&\n"
     b"                    pixels == (bottom_seen ? (frame_pal ? 17'd79040 : 17'd72320) : 17'd64000)) begin\n"
     b"                    height[write_bank] <= expected_row;\n"
     b"                    pal_banks[write_bank] <= frame_pal;\n"
     b"                    sequence_number[write_bank] <= epoch;\n"
     b"                    publication_number[write_bank] <= publication_counter;\n"
     b"                    publication_counter <= publication_counter + 3'd1;\n"
     b"                    published[write_bank] <= !published[write_bank];\n"
     b"                    debug_frames <= debug_frames + 32'd1;\n"
     b"                end\n"
     b"            end\n",
     b"            if (!native_vblank && owned && enabled && !hold &&\n"
     b"                native_line == frame_top + maximum_height && !output_pending && !stream_we) begin\n"
     b"                owned <= 1'b0;\n"
     b"                if (good_frame && !border_overflow && expected_row == (bottom_seen ? maximum_height : 9'd200) &&\n"
     b"                    pixels == (bottom_seen ? (frame_pal ? 17'd79040 : 17'd72320) : 17'd64000)) begin\n"
     b"                    stream_frame_done <= 1'b1;\n"
     b"                    debug_frames <= debug_frames + 32'd1;\n"
     b"                end\n"
     b"            end\n"),
    (b"    wire unused_input_bits = ^{front_sequence, sample_rgb, output_token.margin, sync_mode[7:2], sync_mode[0], screen_base[7:0]};\n",
     b"    wire unused_input_bits = ^{write_pixel, output_row, output_x, sample_rgb, output_token.active, output_token.bank, output_token.margin, sync_mode[7:2], sync_mode[0], screen_base[7:0]};\n"),
)

STREAM_STORE_BEGIN = b"    // Explicit shallow chunks avoid the mapper selecting ninety 8192x1\n"
STREAM_STORE_END = b"    wire bank_free = |free_banks;\n    wire [1:0] free_bank = free_banks[0] ? 2'd0 : free_banks[1] ? 2'd1 : 2'd2;\n"
STREAM_CHUNKS_BEGIN = b"    generate for (genvar chunk = 0; chunk < FRAME_CHUNKS; chunk = chunk + 1) begin : frame_chunks\n"
STREAM_CHUNKS_END = b"                endcase\n            end\n        end\n    end endgenerate\n"


def _region(source, begin, end, after, label):
    if source.count(begin) != 1 or source.count(end) < 1:
        raise ValueError("ST native video " + label + " adaptation contract changed")
    start = source.index(begin)
    stop = source.index(end, start) + len(end)
    return source[:start] + after + source[stop:], source[start:stop]


def _edits(source, edits, label):
    """Apply exact single-occurrence replacements, in order; refuse any drift."""
    result, changes = source, []
    for before, after in edits:
        if result.count(before) != 1:
            raise ValueError(label + " adaptation contract changed: " + before.decode().strip().splitlines()[0])
        result = result.replace(before, after)
        changes.append({"before": before.decode(), "after": after.decode()})
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result), "changes": changes}


def retarget_native_low_stream(source):
    """Stream calibrated clk_sys Low-res picture and border directly for Option 2 capture."""
    if source.count(CACHE_BEFORE) != 1 or source.count(b"ramstyle") != 1:
        raise ValueError("ST native video adaptation contract changed")
    result = source.replace(CACHE_BEFORE, CACHE_AFTER)
    removed = {}
    result, removed["store"] = _region(
        result, STREAM_STORE_BEGIN, STREAM_STORE_END,
        b"    wire border_overflow = 1'b0;\n    wire bank_free = 1'b1;\n", "store")
    result, removed["chunks"] = _region(result, STREAM_CHUNKS_BEGIN, STREAM_CHUNKS_END, b"", "chunk")
    result, edits = _edits(result, NATIVE_STREAM_EDITS, "ST native low stream")
    for name in (b"FRAME_CHUNKS", b"chunk_read", b"group_read", b"frame_chunks", b"st_native_border"):
        if name in result:
            raise ValueError("ST native video stream adaptation left " + name.decode())
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "removed_sha256": {name: sha(data) for name, data in removed.items()},
                    "changes": edits["changes"]}


def transport(source):
    """Only the shared atomic transport from the ZX81 computer file, unchanged."""
    if source.count(TRANSPORT_MARKER) != 1:
        raise ValueError("DE25 computer transport boundary changed")
    result = (b'`include "fes_computer.vh"\n`include "generated/fes_de25_computer.vh"\n' +
              source[source.index(TRANSPORT_MARKER):])
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "selection": "fes_de25_computer_transport and its two includes"}


# One reset register reaching the whole machine through logic is a signoff
# finding (TMC-20602: its endpoints are too far apart to place well). The
# DE25 core gives the 68000, the bus, the I/O decode, the keyboard and serial
# chips, the sound chip, and the memory and video raster a reset register
# each, loaded from the same logic on the same clock. The RESET instruction's
# output needs the same split, so the processor keeps a copy of that register
# for each peripheral group, and the system, machine and I/O block take the
# group resets as ports instead of the one net the machine combines for the
# expansion bus. No reset moves by a clock.
CPU_RESET_COPIES = ("reset_out_raster", "reset_out_input", "reset_out_sound")


def _reset_copies(pattern):
    """The edit that repeats one reset_out statement for every copy."""
    return pattern % b"reset_out", b"".join(
        pattern % name.encode() for name in ("reset_out",) + CPU_RESET_COPIES)


CPU_RESET_EDITS = (
    (b"    uaddr_t      upc;\n",
     b"".join(b"    (* preserve, dont_merge *) logic " + name.encode() + b";\n" for name in CPU_RESET_COPIES) +
     b"    uaddr_t      upc;\n"),
    _reset_copies(b"            %s <= 1'b0;\n"),
    (b"                SP_RESETON: begin cnt <= 6'd62; reset_out <= 1'b1; end\n",
     b"                SP_RESETON: begin\n                    cnt <= 6'd62; reset_out <= 1'b1;\n" + b"".join(
         b"                    " + name.encode() + b" <= 1'b1;\n" for name in CPU_RESET_COPIES) +
     b"                end\n"),
    _reset_copies(b"                    if (cnt == 6'd1) %s <= 1'b0;\n"),
)
GROUP_PORTS = b"io_reset, input_reset, sound_reset, video_reset"
GROUP_PINS = (b".reset(io_reset), .input_reset(input_reset), .sound_reset(sound_reset), "
              b".video_reset(video_reset)")
SYSTEM_RESET_EDITS = (
    (b"    output wire exp_reset, exp_phi1, exp_phi2,\n",
     b"    input wire cpu_reset, " + GROUP_PORTS + b",\n    output wire exp_reset, exp_phi1, exp_phi2,\n"),
    (b"        .clk_sys(clk_sys), .reset(reset),\n        .rom_req(rom_req),",
     b"        .clk_sys(clk_sys), .reset(reset), .cpu_reset(cpu_reset),\n        .rom_req(rom_req),"),
    (b"        .clk(clk_sys), .reset(exp_reset), .cold_reset(cold_reset), .cpu_cycle_ce(exp_phi2),\n",
     b"        .clk(clk_sys), " + GROUP_PINS + b",\n"
     b"        .cold_reset(cold_reset), .cpu_cycle_ce(exp_phi2),\n"),
)
MACHINE_RESET_EDITS = (
    (b"    input  wire reset,\n", b"    input  wire reset,\n    input  wire cpu_reset,\n"),
    (b"        .clk(clk_sys), .reset(reset), .addr(cpu_addr), .wdata(cpu_wdata),\n",
     b"        .clk(clk_sys), .reset(cpu_reset), .addr(cpu_addr), .wdata(cpu_wdata),\n"),
)
IO_RESET_EDITS = (
    (b"    input wire clk, reset, cold_reset,\n",
     b"    input wire clk, reset, input_reset, sound_reset, video_reset, cold_reset,\n"),
    (b"horizontal_cycle == line_last && !reset;\n", b"horizontal_cycle == line_last && !video_reset;\n"),
    (b"horizontal_cycle == hbl_irq_last && !reset;\n", b"horizontal_cycle == hbl_irq_last && !video_reset;\n"),
    (b"    assign native_display = !reset && active_line && active_cycle;\n",
     b"    assign native_display = !video_reset && active_line && active_cycle;\n"),
    (b".reset(reset), .bus_req(req && kbd_select", b".reset(input_reset), .bus_req(req && kbd_select"),
    (b".reset(reset), .bus_req(req && midi_select", b".reset(input_reset), .bus_req(req && midi_select"),
    (b".reset(reset), .command_valid(kbd_tx_valid)", b".reset(input_reset), .command_valid(kbd_tx_valid)"),
    (b".reset(reset), .bus_req(psg_bus_req", b".reset(sound_reset), .bus_req(psg_bus_req"),
)


def retarget_cpu(source):
    """Keep a RESET output register for each peripheral group."""
    return _edits(source, CPU_RESET_EDITS, "68000 reset")


def retarget_system(source):
    """Pass each group's reset through as a port of its own."""
    return _edits(source, SYSTEM_RESET_EDITS, "ST system reset")


# The DE10's st_rom answers in five clocks from its request, inside a CPU
# cycle. Here the ROM is in SDRAM and a read waits for the CPU's phase slot.
# A RAM read launches on the edge that sees the address strobe; a ROM read
# launched a clock later, from the latched transaction, and missed that slot,
# costing every ROM word a whole four-cycle bus slot (#2437). A ROM read now
# launches on the same edge and completes as a RAM read does, so ROM and RAM
# reads take the same time, as on the ST. The early decode is the normal
# decoder's ROM branch: the supervisor reset-vector overlay and fc0000-feffff.
MACHINE_ROM_EDITS = (
    (b"    assign rom_req = state == WAITING && target == ROM && !reset;\n"
     b"    assign rom_addr = address < 24'd8 ? address[17:1] :\n"
     b"                     17'((address - 24'hfc0000) >> 1);\n", b""),
    (b"        live_bank0 && (supervisor || (|live_address[23:11])) &&\n"
     b"        !(supervisor && (~|live_address[23:3]));\n",
     b"        live_bank0 && (supervisor || (|live_address[23:11])) &&\n"
     b"        !(supervisor && (~|live_address[23:3]));\n"
     b"    wire early_rom_read = state == IDLE && !reset && !cpu_as_n && cpu_rw &&\n"
     b"        (!cpu_uds_n || !cpu_lds_n) && cpu_fc != 3'b111 &&\n"
     b"        ((supervisor && (~|live_address[23:3])) ||\n"
     b"         (live_address >= 24'hfc0000 && live_address < 24'hff0000));\n"
     b"    assign completion_rdata = target == ROM ? rom_rdata : ram_rdata;\n"
     b"    wire [23:0] rom_address = early_rom_read ? live_address : address;\n"
     b"    assign rom_req = !reset && (early_rom_read || (state == WAITING && target == ROM));\n"
     b"    assign rom_addr = rom_address < 24'd8 ? rom_address[17:1] :\n"
     b"                     17'((rom_address - 24'hfc0000) >> 1);\n"),
    (b"        target == RAM && (!writing || EARLY_RAM_WRITE_COMPLETION) && ram_ready &&\n",
     b"        ((target == RAM && (!writing || EARLY_RAM_WRITE_COMPLETION) && ram_ready) ||\n"
     b"         (target == ROM && rom_ready)) &&\n"),
    # The processor's port list precedes the bus state's declarations, so the
    # early completion's word is a wire declared there and assigned below them.
    (b"    wire ram_completion;\n", b"    wire ram_completion;\n    wire [15:0] completion_rdata;\n"),
    (b"        .rdata(ram_completion ? ram_rdata : cpu_rdata),\n",
     b"        .rdata(ram_completion ? completion_rdata : cpu_rdata),\n"),
)


def retarget_machine(source):
    """Reset the processor from a port of its own, and launch ROM reads in the CPU's phase slot."""
    result, record = _edits(source, MACHINE_RESET_EDITS, "ST machine reset")
    result, rom = _edits(result, MACHINE_ROM_EDITS, "ST machine ROM read")
    record["changes"] += rom["changes"]
    record["derived_sha256"] = rom["derived_sha256"]
    return result, record


def retarget_io(source):
    """Reset the raster timing, the keyboard and serial chips and the sound chip from ports of their own."""
    return _edits(source, IO_RESET_EDITS, "ST I/O reset")
