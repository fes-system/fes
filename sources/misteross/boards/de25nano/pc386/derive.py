"""DE25 derivations of the unchanged DE10 pc386 machine sources.

The DE10 machine carries its own session-display plane (fes_display_plane
behind pc386_plane_bridge), which reads the launcher slots from window offset
0 on DDR port 2. A DE25 machine shows its picture through the board's
fes_de25_session_display instead, which owns the scanout's own grant. So the
plane comes out of pc386_machine: video is the presenter's 720p word, the
plane's port-2 requester is idle, and pc386_system carries the mailbox's
display opcodes out to the board in place of into the machine.

The DE25 package exposes only the ATA disk. Keep its unit-zero storage
endpoint and hard-disk boot, with no floppy drives fitted.

For the 486DX model, retarget_system_cpu then points pc386_system's CPU at the
DE25's i486DX, fes_i486dx_cpu (i486dx/derive.py); the 486SX keeps fes_i386_cpu.
Both models space presenter LOADED reports by at least eight machine clocks
(retarget_presenter_loaded).

Each derivation fails if its anchor moves. A removed block is pinned by its
SHA-256, so a change inside it fails too.
"""
import hashlib

PLANE_START = b"    wire plane_hold, plane_ddr_reset"
PLANE_END = b"    pc386_port2 port2 (\n"
PLANE_SHA256 = "82cf4a29b9c26d4a57803219896a57407a4cf41394451ecbbc602f67787c982a"
PLANE_AFTER = (b"    // DE25: the board's fes_de25_session_display blends the launcher over\n"
               b"    // this word, so the machine's video is the presenter's, and the plane's\n"
               b"    // port-2 requester is idle.\n"
               b"    assign video = presenter_video;\n"
               b"    assign plane_underflows = 32'd0;\n"
               b"    assign {display_response_valid, display_response_error, display_response_data} = 18'd0;\n"
               b"    assign display_quiesced = 1'b1;\n"
               b"    wire [28:0] bridge_address = 29'd0;\n"
               b"    wire [7:0] bridge_burstcount = 8'd0;\n"
               b"    wire bridge_read = 1'b0;\n"
               b"    wire bridge_waitrequest, bridge_readdatavalid;\n"
               b"\n")
MACHINE = (
    (PLANE_START, PLANE_END, PLANE_SHA256, PLANE_AFTER),
)
MACHINE_PAGED = (
    (b"    input wire [5:0] disk_spt,\n",
     b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"    output wire [23:0] disk_address,\n",
     b"    output wire [33:0] disk_address,\n", 1),
    (b"    input wire disk_ready, disk_rvalid,\n",
     b"    input wire disk_ready, disk_rvalid, disk_error,\n", 1),
    (b"        .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
     b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation),\n", 1),
    (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
     b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 1),
)

SYSTEM_WIRES_BEFORE = (b"    wire display_request, display_response_valid, display_response_error, display_quiesced;\n"
                       b"    wire [6:0] display_opcode;\n"
                       b"    wire [7:0] display_index;\n"
                       b"    wire [15:0] display_argument, display_response_data;\n")
SYSTEM_PORTS_BEFORE = (b"    // The plane's output, in pixel_clk\n"
                       b"    output wire [27:0] video,\n")
SYSTEM_PORTS_AFTER = (b"    // The presenter's 720p word, in pixel_clk; the board blends the launcher\n"
                      b"    // over it (fes_de25_session_display)\n"
                      b"    output wire [27:0] video,\n"
                      b"    // The mailbox's session-display opcodes, to the board's display\n"
                      b"    output wire display_request,\n"
                      b"    output wire [6:0] display_opcode,\n"
                      b"    output wire [7:0] display_index,\n"
                      b"    output wire [15:0] display_argument,\n"
                      b"    input wire display_response_valid, display_response_error,\n"
                      b"    input wire [15:0] display_response_data,\n"
                      b"    input wire display_quiesced,\n"
                      b"    input wire suppress_presenter,\n"
                      b"    input wire beacon_valid,\n"
                      b"    input wire [31:0] beacon_word,\n")
SYSTEM_MACHINE_BEFORE = (b"        .display_request(display_request), .display_opcode(display_opcode), .display_index(display_index),\n"
                         b"        .display_argument(display_argument), .display_response_valid(display_response_valid),\n"
                         b"        .display_response_error(display_response_error), .display_response_data(display_response_data),\n"
                         b"        .display_quiesced(display_quiesced), .video(video),\n")
SYSTEM_MACHINE_AFTER = (b"        .display_request(1'b0), .display_opcode(7'd0), .display_index(8'd0),\n"
                        b"        /* verilator lint_off PINCONNECTEMPTY */\n"
                        b"        .display_argument(16'd0), .display_response_valid(),\n"
                        b"        .display_response_error(), .display_response_data(),\n"
                        b"        .display_quiesced(),\n"
                        b"        /* verilator lint_on PINCONNECTEMPTY */\n"
                        b"        .suppress_presenter(suppress_presenter),\n"
                        b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n"
                        b"        .video(video),\n")
# With no plane its underflow count is zero, so the counter snapshot takes only
# the two live counts: a constant field would split its copy and snapshot
# registers into auto-named parts, and the board's constraints name them.
SYSTEM_SNAPSHOT_BEFORE = (b"    pc386_snapshot #(.W(96)) pixel_counts (\n"
                          b"        .source_clk(pixel_clk), .value({frames_shown, plane_underflows, present_underflows}),\n"
                          b"        .clk(clk), .snapshot({frames_shown_sys, plane_underflows_sys, present_underflows_sys})\n"
                          b"    );\n")
SYSTEM_SNAPSHOT_AFTER = (b"    pc386_snapshot #(.W(64)) pixel_counts (\n"
                         b"        .source_clk(pixel_clk), .value({frames_shown, present_underflows}),\n"
                         b"        .clk(clk), .snapshot({frames_shown_sys, present_underflows_sys})\n"
                         b"    );\n"
                         b"    assign plane_underflows_sys = 32'd0;\n")
SYSTEM_FLOPPY_CAPABILITY = (b".ENABLE_WALL_CLOCK(1),\n"
                            b"        .ENABLE_PC_FLOPPY(1)\n")
SYSTEM_FLOPPY_TYPES = (b"    // The floppy drives (docs/design/pc386-removable-media.md, slice F3, as\n"
                       b'    // decided on #1694): A: is a 3.5" 1.44M drive and B: a 5.25" 1.2M one\n'
                       b"    // (CMOS types 4 and 2), and the machine boots like an AT, A: then C:\n"
                       b"    // (boot device 1: CMOS 3Dh=21h, 38h=30h, 2Dh bit 5).\n"
                       b"    localparam [5:0] FLOPPY_TYPES = {3'd2, 3'd4};   // {B:, A:}\n")
SYSTEM_FLOPPY_PORTS = (b"        .floppy_type(FLOPPY_TYPES), .boot_device(2'd1),\n"
                       b"        .floppy_present(floppy_present), .floppy_write_protect(floppy_write_protect),\n"
                       b"        .floppy_two_sided(floppy_two_sided), .floppy_cylinders(floppy_cylinders), .floppy_spt(floppy_spt),\n"
                       b"        .fdc_frozen(fdc_frozen), .fdc_busy(fdc_busy), .fdc_fenced(fdc_fenced), .fdc_written(fdc_written),\n"
                       b"        .floppy_verify(floppy_verify), .floppy_sectors(floppy_sectors), .floppy_crc(floppy_crc),\n"
                       b"        .floppy_verify_done(floppy_verify_done), .floppy_verify_match(floppy_verify_match),\n")
SYSTEM_ATA_ONLY_PORTS = (b"        .floppy_type(6'd0), .boot_device(2'd0),\n"
                         b"        .floppy_present(2'd0), .floppy_write_protect(2'd0),\n"
                         b"        .floppy_two_sided(2'd0), .floppy_cylinders(14'd0), .floppy_spt(12'd0),\n"
                         b"        /* verilator lint_off PINCONNECTEMPTY */\n"
                         b"        .fdc_frozen(1'b0), .fdc_busy(fdc_busy), .fdc_fenced(fdc_fenced), .fdc_written(),\n"
                         b"        .floppy_verify(2'd0), .floppy_sectors(26'd0), .floppy_crc(64'd0),\n"
                         b"        .floppy_verify_done(), .floppy_verify_match(),\n"
                         b"        /* verilator lint_on PINCONNECTEMPTY */\n")
SYSTEM_STORAGE_START = b"    // The floppy drives A: and B: (fes.media.pc-floppy, units 1 and 2) take\n"
SYSTEM_STORAGE_END = (b"        .exec_reset(exec_reset), .execution_accepted(execution_accepted),\n"
                      b"        .disk_state")
SYSTEM_STORAGE_SHA256 = "c83af7ac25b76ee8f26c56d328f87fa665256b555814dab0b33734bd6e718051"
SYSTEM_STORAGE_AFTER = (b"    wire [1:0] disk_translation;\n"
                        b"    fes_computer_storage #(.ENABLE_ATA_DISK(1), .ENABLE_DATA(1), .ENABLE_WALL_CLOCK(1)) storage (\n"
                        b"        .clk(clk), .request(storage_request), .opcode(storage_opcode), .index(storage_index),\n"
                        b"        .argument(storage_argument), .response_valid(storage_response_valid),\n"
                        b"        .response_error(storage_response_error), .response_data(storage_response_data),\n")
SYSTEM = ((SYSTEM_WIRES_BEFORE, b"", 1), (SYSTEM_PORTS_BEFORE, SYSTEM_PORTS_AFTER, 1),
          (SYSTEM_MACHINE_BEFORE, SYSTEM_MACHINE_AFTER, 1), (SYSTEM_SNAPSHOT_BEFORE, SYSTEM_SNAPSHOT_AFTER, 1),
          (SYSTEM_FLOPPY_CAPABILITY, b".ENABLE_WALL_CLOCK(1)\n", 1),
          (SYSTEM_FLOPPY_TYPES, b"    wire fdc_busy, fdc_fenced;\n", 1),
          (SYSTEM_FLOPPY_PORTS, SYSTEM_ATA_ONLY_PORTS, 1),
          (b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_crc(disk_crc),\n",
           b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation), .disk_crc(disk_crc),\n", 1),
          (b"    wire [23:0] disk_address;\n",
           b"    wire [33:0] disk_address;\n", 1),
          (b"    wire disk_valid, disk_write, disk_ready, disk_rvalid;\n",
           b"    wire disk_valid, disk_write, disk_ready, disk_rvalid, disk_error;\n", 1),
          (b"        .disk_heads(disk_heads), .disk_spt(disk_spt),\n",
           b"        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation),\n", 1),
          (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
           b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 2),
          (b"    pc386_disk disk (\n",
           b"    pc386_de25_ata_paged disk (\n", 1),
          (b"        ddr_hold <= drained && !verifying && !(|floppy_verify);\n",
           b"        ddr_hold <= drained && !verifying;\n", 1))

AT_CORE = (
    (b"    input wire [5:0] disk_spt,\n",
     b"    input wire [5:0] disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"    output wire [23:0] disk_address,\n",
     b"    output wire [33:0] disk_address,\n", 1),
    (b"    input wire disk_ready, disk_rvalid,\n",
     b"    input wire disk_ready, disk_rvalid, disk_error,\n", 1),
    (b"        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}),\n",
     b"        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}), .disk_translation(disk_translation),\n", 1),
    (b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),\n",
     b"        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),\n", 1),
)

STORAGE_PAGED = (
    (b'`include "fes_computer.vh"\n',
     b'`include "fes_computer.vh"\n`include "fes_de25_ata_paged.vh"\n', 1),
    (b"    output reg  [5:0]   disk_spt,\n",
     b"    output reg  [5:0]   disk_spt,\n    output reg  [1:0]   disk_translation,\n", 1),
    (b"    localparam [31:0] MAX_BYTES = `FES_COMPUTER_ATA_DISK_MAX_BYTES;\n",
     b"    localparam [31:0] MAX_BYTES = `FES_DE25_ATA_PAGED_MAX_BYTES;\n", 1),
    (b"    localparam [31:0] MAX_SECTORS = `FES_COMPUTER_ATA_DISK_MAX_SECTORS;\n",
     b"    localparam [31:0] MAX_SECTORS = `FES_DE25_ATA_PAGED_MAX_SECTORS;\n", 1),
    (b"    reg [15:0] staged_size_lo, staged_size_hi, staged_cylinders, staged_heads, staged_spt, staged_crc_lo;\n",
     b"    reg [15:0] staged_size_lo, staged_size_hi, staged_cylinders, staged_heads, staged_spt, staged_crc_lo;\n"
     b"    reg [1:0] staged_translation;\n", 1),
    (b"        disk_state = EMPTY; disk_sectors = 32'd0; disk_cylinders = 16'd0; disk_heads = 5'd0; disk_spt = 6'd0;\n",
     b"        disk_state = EMPTY; disk_sectors = 32'd0; disk_cylinders = 16'd0; disk_heads = 5'd0; disk_spt = 6'd0;\n"
     b"        disk_translation = 2'd0; staged_translation = 2'd0;\n", 1),
    (b"                disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0; disk_spt <= 6'd0;\n",
     b"                disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0; disk_spt <= 6'd0;\n"
     b"                disk_translation <= 2'd0;\n", 1),
    (b"                                    disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0;\n"
     b"                                    disk_spt <= 6'd0;\n",
     b"                                    disk_sectors <= 32'd0; disk_cylinders <= 16'd0; disk_heads <= 5'd0;\n"
     b"                                    disk_spt <= 6'd0; disk_translation <= 2'd0;\n", 1),
    (b"                                    disk_heads <= staged_heads[4:0];\n"
     b"                                    disk_spt <= staged_spt[5:0];\n",
     b"                                    disk_heads <= staged_heads[4:0];\n"
     b"                                    disk_spt <= staged_spt[5:0];\n"
     b"                                    disk_translation <= staged_translation;\n", 1),
    (b"                                // Word 7, reserved; Commit takes all eight.\n"
     b"                                if (argument != 16'd0) reply(1'b1, E_ARGUMENT);\n"
     b"                                else begin staged_count <= 4'd8; reply(1'b0, 16'd0); end\n",
     b"                                // Word 7 bits 1:0 carry CMOS 39h BIOS translation (fes.fabric.de25-ata-paged).\n"
     b"                                if (argument[15:2] != 14'd0) reply(1'b1, E_ARGUMENT);\n"
     b"                                else begin staged_translation <= argument[1:0]; staged_count <= 4'd8; reply(1'b0, 16'd0); end\n", 1),
)

ATA_DIRTY_BEFORE = (
    b"    // Dirty map: a sector store marks its chunk in two clocks, ahead of dirty_index.\n"
    b"    reg mark_read, mark_write;\n"
    b"    reg clearing = 1'b1;                 // from configuration, and after dirty_clear\n"
    b"    reg host_read;                       // last clock's map read was dirty_index's, with no write\n"
    b"    reg [6:0] mark_index;\n"
    b"    reg [6:0] clear_index = 7'd0;\n"
    b"    reg [3:0] mark_bit;\n"
    b"    wire [15:0] dirty_read;\n"
    b"    wire dirty_write = clearing || mark_write;\n"
    b"    assign dirty_clearing = clearing;\n"
    b"    assign writer_busy = queued != 2'b00 || store_state != ENGINE_IDLE || mark_read || mark_write;\n"
    b"    assign fenced = frozen && !writer_busy && !(phase == WRITE && drq);\n"
    b"    assign written = mark_write;\n"
    b"    pc386_ram #(.WIDTH(16), .DEPTH(128)) dirty (\n"
    b"        .clk(clk), .write(dirty_write), .waddress(clearing ? clear_index : mark_index),\n"
    b"        .wdata(clearing ? 16'h0000 : dirty_read | (16'h0001 << mark_bit)), .wbyteenable(1'b1),\n"
    b"        .read(1'b1), .raddress(mark_read ? mark_index : dirty_index), .rdata(dirty_read)\n"
    b"    );\n"
)
ATA_DIRTY_AFTER = (
    b"    // DE25 demand-paged ATA: the runtime tracks dirty 64 KiB chunks in software.\n"
    b"    reg sector_written;\n"
    b"    assign dirty_clearing = 1'b0;\n"
    b"    assign writer_busy = queued != 2'b00 || store_state != ENGINE_IDLE || sector_written;\n"
    b"    assign fenced = frozen && !writer_busy && !(phase == WRITE && drq);\n"
    b"    assign written = sector_written;\n"
)
ATA_DIRTY_TICK_BEFORE = (
    b"        host_read <= !mark_read && !dirty_write;\n"
    b"        if (clearing) dirty_word <= 16'h0000;\n"
    b"        else if (host_read) dirty_word <= dirty_read;\n"
    b"        if (clearing) begin\n"
    b"            clear_index <= clear_index + 1'b1;\n"
    b"            if (clear_index == 7'd127) clearing <= 0;\n"
    b"        end\n"
    b"        if (dirty_clear) begin clearing <= 1; clear_index <= 0; end\n"
)
ATA_DIRTY_TICK_AFTER = b"        dirty_word <= 16'h0000;\n"
ATA_PAGED = (
    (b"    output reg [23:0] disk_address,\n",
     b"    output reg [33:0] disk_address,\n", 1),
    (b"    input wire disk_rvalid,\n",
     b"    input wire disk_rvalid,\n    input wire disk_error,\n", 1),
    (b"    localparam [7:0] ABRT = 8'h04, IDNF = 8'h10;\n",
     b"    localparam [7:0] ABRT = 8'h04, IDNF = 8'h10, UNC = 8'h40;\n", 1),
    (b"    reg [1:0] loaded, queued;            // per half: fetched for reading / waiting to be stored\n",
     b"    reg [1:0] loaded, queued;            // per half: fetched for reading / waiting to be stored\n"
     b"    reg [1:0] fetch_err;\n"
     b"    reg write_err;\n", 1),
    (ATA_DIRTY_BEFORE, ATA_DIRTY_AFTER, 1),
    (ATA_DIRTY_TICK_BEFORE, ATA_DIRTY_TICK_AFTER, 1),
    (b"            loaded <= 0; queued <= 0; fetch_left <= 0; fetch_lba <= 0; store_lba <= 0;\n",
     b"            loaded <= 0; queued <= 0; fetch_err <= 2'b00; write_err <= 1'b0;\n"
     b"            fetch_left <= 0; fetch_lba <= 0; store_lba <= 0;\n", 1),
    (b"            mark_read <= 0; mark_write <= 0; mark_index <= 0; mark_bit <= 0;\n",
     b"            sector_written <= 0;\n", 1),
    (b"            mark_write <= mark_read;\n"
     b"            mark_read <= 0;\n",
     b"            sector_written <= 0;\n", 1),
    (b"                    disk_address <= {fetch_lba[17:0], fetch_word};\n",
     b"                    disk_address <= {fetch_lba, fetch_word};\n", 1),
    (b"                    if (disk_rvalid) begin\n"
     b"                        fetch_word <= fetch_word + 1'b1;\n",
     b"                    if (disk_error) begin\n"
     b"                        fetch_err[fetch_half] <= 1'b1;\n"
     b"                        fetch_left <= 0;\n"
     b"                        fetch_word <= 0;\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                    end else if (disk_rvalid) begin\n"
     b"                        fetch_word <= fetch_word + 1'b1;\n", 1),
    (b"                    if (disk_rvalid) begin\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                        fetch_word <= 0;\n"
     b"                    end\n",
     b"                    if (disk_rvalid || disk_error) begin\n"
     b"                        fetch_state <= ENGINE_IDLE;\n"
     b"                        fetch_word <= 0;\n"
     b"                    end\n", 1),
    (b"                ENGINE_IDLE: if (store_start) begin\n",
     b"                ENGINE_IDLE: if (store_start && !write_err) begin\n", 1),
    (b"                    disk_address <= {store_lba[17:0], store_word};\n",
     b"                    disk_address <= {store_lba, store_word};\n", 1),
    (b"                default: if (disk_valid && disk_ready) begin\n"
     b"                    disk_valid <= 0;\n"
     b"                    store_word <= store_word + 1'b1;\n"
     b"                    if (store_word == 6'd63) begin\n"
     b"                        queued[store_half] <= 0;\n"
     b"                        mark_read <= 1; mark_index <= store_lba[17:11]; mark_bit <= store_lba[10:7];\n"
     b"                        store_half <= !store_half;\n"
     b"                        store_lba <= store_lba + 1'b1;\n"
     b"                        store_state <= ENGINE_IDLE;\n"
     b"                    end else store_state <= ENGINE_ISSUE;\n"
     b"                end\n",
     b"                default: if (disk_valid && disk_ready) begin\n"
     b"                    disk_valid <= 0;\n"
     b"                    if (disk_error) begin\n"
     b"                        queued <= 2'b00;\n"
     b"                        store_word <= 0;\n"
     b"                        store_state <= ENGINE_IDLE;\n"
     b"                        write_err <= 1'b1;\n"
     b"                    end else begin\n"
     b"                        store_word <= store_word + 1'b1;\n"
     b"                        if (store_word == 6'd63) begin\n"
     b"                            queued[store_half] <= 0;\n"
     b"                            sector_written <= 1;\n"
     b"                            store_half <= !store_half;\n"
     b"                            store_lba <= store_lba + 1'b1;\n"
     b"                            store_state <= ENGINE_IDLE;\n"
     b"                        end else store_state <= ENGINE_ISSUE;\n"
     b"                    end\n"
     b"                end\n", 1),
    (b"                    if (left == 1) begin\n"
     b"                        drq <= 0; phase <= IDLE; pending_interrupt <= 1;\n"
     b"                    end else if (block_left == 1 || queued[!half]) begin\n",
     b"                    if (left == 1) begin\n"
     b"                        drq <= 0; busy <= 1;\n"
     b"                    end else if (block_left == 1 || queued[!half] || write_err) begin\n", 1),
    (b"                DRAIN: if (queued == 0 && store_state == ENGINE_IDLE) phase <= ADDRESS;\n",
     b"                DRAIN: if (queued == 0 && store_state == ENGINE_IDLE) begin\n"
     b"                    if (opcode == 8'he7) begin\n"
     b"                        busy <= 0; pending_interrupt <= 1; phase <= IDLE;\n"
     b"                    end else phase <= ADDRESS;\n"
     b"                end\n", 1),
    (b"                        loaded <= 0; fetch_half <= 0; store_half <= 0;\n",
     b"                        loaded <= 0; fetch_err <= 2'b00; write_err <= 1'b0; fetch_half <= 0; store_half <= 0;\n", 1),
    (b"                READ: if (busy && loaded[half]) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n",
     b"                READ: if (busy && fetch_err[half]) begin\n"
     b"                    busy <= 0; drq <= 0; err <= 1; error <= UNC; pending_interrupt <= 1;\n"
     b"                    phase <= IDLE; fetch_err <= 2'b00;\n"
     b"                end else if (busy && loaded[half]) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n", 1),
    (b"                WRITE: if (busy && !queued[half] && !frozen) begin\n"
     b"                    busy <= 0; drq <= 1;\n"
     b"                    if (announce) pending_interrupt <= 1;\n"
     b"                end\n",
     b"                WRITE: if (busy && write_err) begin\n"
     b"                    queued <= 2'b00; busy <= 0; drq <= 0; err <= 1; error <= ABRT;\n"
     b"                    pending_interrupt <= 1; phase <= IDLE; write_err <= 0;\n"
     b"                end else if (busy && queued == 0 && store_state == ENGINE_IDLE) begin\n"
     b"                    if (left == 0) begin\n"
     b"                        busy <= 0; pending_interrupt <= 1; phase <= IDLE;\n"
     b"                    end else if (!frozen) begin\n"
     b"                        busy <= 0; drq <= 1;\n"
     b"                        if (announce) pending_interrupt <= 1;\n"
     b"                    end\n"
     b"                end\n", 1),
    (b"                    else begin busy <= 0; err <= 0; phase <= IDLE; end\n",
     b"                    else if (store_state == ENGINE_IDLE) begin\n"
     b"                        busy <= 0; err <= 0; write_err <= 0; phase <= IDLE;\n"
     b"                    end\n", 1),
    (b"                        fetch_left <= 0; loaded <= 0;\n",
     b"                        fetch_left <= 0; loaded <= 0; fetch_err <= 2'b00; write_err <= 1'b0;\n", 1),
    (b"                            8'b0001????, 8'b0111????, 8'hef, 8'he7,\n",
     b"                            8'he7: begin busy <= 1; phase <= DRAIN; end\n"
     b"                            8'b0001????, 8'b0111????, 8'hef,\n", 1),
    (b"                loaded <= 0;\n                fetch_left <= 0;\n",
     b"                loaded <= 0;\n                fetch_err <= 2'b00;\n                fetch_left <= 0;\n", 1),
    (b"                        if (disk_rvalid) begin\n"
     b"                            // The response already arrived this cycle.\n",
     b"                        if (disk_rvalid || disk_error) begin\n"
     b"                            // The response already arrived this cycle.\n", 1),
    (b"                    ENGINE_ABORT: if (disk_rvalid) begin\n",
     b"                    ENGINE_ABORT: if (disk_rvalid || disk_error) begin\n", 1),
    (b"    wire unused = ^{features, word, wdata[15:8], sectors[31:28], left[8], guest_lba};\n",
     b"    wire unused = ^{features, word, wdata[15:8], sectors[31:28], left[8], guest_lba, dirty_index, dirty_clear};\n", 1),
)

RTC_PAGED = (
    (b"    input wire [7:0] disk_heads, disk_spt,\n",
     b"    input wire [7:0] disk_heads, disk_spt,\n    input wire [1:0] disk_translation,\n", 1),
    (b"            7'd24: begin config_address = 8'h39; config_value = 8'h00; end          // ATA translation: none\n",
     b"            7'd24: begin config_address = 8'h39; config_value = disk_present ? {6'd0, disk_translation} : 8'h00; end\n", 1),
)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def _record(source, result, changes):
    return {"source_sha256": sha(source), "derived_sha256": sha(result), "changes": changes}


MACHINE_EXTRA = (
    (b"    output wire [27:0] presenter_video\n);",
     b"    output wire [27:0] presenter_video,\n"
     b"    input wire suppress_presenter,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word\n);", 1),
    (b"        .cap_writedata(capture_writedata), .cap_waitrequest(capture_waitrequest),\n",
     b"        .cap_writedata(capture_writedata), .cap_waitrequest(capture_waitrequest),\n"
     b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n", 1),
    (b"        .frame_sequence(frame_sequence), .present_buffer(present_buffer),\n"
     b"        .ddr_address(present_address),",
     b"        .frame_sequence(frame_sequence), .present_buffer(present_buffer),\n"
     b"        .suppress_ddr(suppress_presenter),\n"
     b"        .ddr_address(present_address),", 1),
)


def retarget_machine(source):
    """pc386_machine without its display plane, with 28-bit paged ATA disk ports."""
    result, changes = source, []
    for start, end, pinned, after in MACHINE:
        if result.count(start) != 1 or result.count(end) != 1:
            raise ValueError("pc386 machine plane boundary changed")
        first, last = result.index(start), result.index(end)
        removed = result[first:last]
        if first > last or sha(removed) != pinned:
            raise ValueError("pc386 machine plane block changed")
        result = result[:first] + after + result[last:]
        changes.append({"removed_sha256": pinned, "removed_bytes": len(removed), "after": after.decode()})
    for before, after, count in (*MACHINE_PAGED, *MACHINE_EXTRA):
        if result.count(before) != count:
            raise ValueError("pc386 machine anchor changed")
        result = result.replace(before, after)
        changes.append({"before": before.decode(), "after": after.decode(), "count": count})
    return result, _record(source, result, changes)


def retarget_system(source):
    """pc386_system with board display opcodes and the ATA-only media contract."""
    result = source
    for before, after, count in SYSTEM:
        if result.count(before) != count:
            raise ValueError("pc386 system adaptation contract changed")
        result = result.replace(before, after)
    if result.count(SYSTEM_STORAGE_START) != 1 or result.count(SYSTEM_STORAGE_END) != 1:
        raise ValueError("pc386 system storage boundary changed")
    first, last = result.index(SYSTEM_STORAGE_START), result.index(SYSTEM_STORAGE_END)
    removed = result[first:last]
    if first >= last or sha(removed) != SYSTEM_STORAGE_SHA256:
        raise ValueError("pc386 system storage block changed")
    result = result[:first] + SYSTEM_STORAGE_AFTER + result[last:]
    changes = [{"before": before.decode(), "after": after.decode(), "count": count}
               for before, after, count in SYSTEM]
    changes.append({"removed_sha256": SYSTEM_STORAGE_SHA256, "removed_bytes": len(removed),
                    "after": SYSTEM_STORAGE_AFTER.decode()})
    return result, _record(source, result, changes)


def retarget_at_core(source):
    """pc386_at_core with DE25 demand-paged ATA wiring."""
    return _apply_replacements(source, AT_CORE, "DE25 pc386 AT core")


def _apply_replacements(source, replacements, label):
    result = source
    for before, after, count in replacements:
        if result.count(before) != count:
            raise ValueError(f"{label} anchor changed: {before!r}")
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode(), "count": n}
                                            for b, a, n in replacements])


def retarget_storage(source):
    """fes_computer_storage for DE25 demand-paged ATA (up to 2 GiB and CMOS 39h translation)."""
    return _apply_replacements(source, STORAGE_PAGED, "DE25 pc386 storage")


def retarget_ata(source):
    """pc386_ata with full 28-bit LBA disk_address and no 128 MiB dirty-map M10K."""
    return _apply_replacements(source, ATA_PAGED, "DE25 pc386 ATA")


def retarget_rtc(source):
    """pc386_rtc writing CMOS 39h from committed ATA translation mode."""
    return _apply_replacements(source, RTC_PAGED, "DE25 pc386 RTC")


def retarget_window_guard(source):
    """Discard an old bus epoch when the DE25 response path is reset."""
    pinned = "583572b89a4b4a645981e57e7af3c7ae7e29fe7386814452a1dab150523d8ebf"
    if sha(source) != pinned:
        raise ValueError("review the DE25 reset against the changed DDR guard")
    changes = (
        (b"    input  wire                hold,", b"    input  wire                reset, hold,"),
        (b"    localparam integer BE_W = DATA_W / 8;\n",
         b"    localparam integer BE_W = DATA_W / 8;\n"
         b"\n"
         b"    // The PLL may stop across the entire HPS reset pulse. Hold the\n"
         b"    // guard in reset through the first two local clock edges.\n"
         b"    (* async_reg = \"true\" *) reg [1:0] reset_pipe = 2'b11;\n"
         b"    always @(posedge clk or posedge reset)\n"
         b"        if (reset) reset_pipe <= 2'b11;\n"
         b"        else reset_pipe <= {reset_pipe[0], 1'b0};\n"
         b"    wire reset_pending = reset_pipe[1];\n"),
        (b"assign m_read = present", b"assign m_read = ~reset_pending & present"),
        (b"assign m_write = present", b"assign m_write = ~reset_pending & present"),
        (b"assign waitrequest = skid", b"assign waitrequest = reset_pending | skid"),
        (b"wire filler = finishing", b"wire filler = ~reset_pending & finishing"),
        (b"        readdatavalid <= returned & ~hold & ~draining;\n",
         b"        readdatavalid <= returned & ~hold & ~draining;\n"
         b"        // The bridge also resets, so this epoch will never receive its responses.\n"
         b"        if (reset_pending) begin\n"
         b"            head <= 1'b0; tail <= 1'b0; present <= 1'b0; skid <= 1'b0;\n"
         b"            beats_owed <= 8'd0; owed_zero <= 1'b1; owed_one <= 1'b0;\n"
         b"            reads_owed <= 12'd0; finishing <= 1'b0; draining <= 1'b0;\n"
         b"            returned <= 1'b0; readdatavalid <= 1'b0;\n"
         b"        end\n"),
    )
    result = source
    for before, after in changes:
        if result.count(before) != 1:
            raise ValueError("DE25 DDR guard reset anchor changed")
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode()} for b, a in changes])


# The 486DX model's CPU is the DE25's i486DX (i486dx/derive.py), fes_i386_cpu's DE25-only
# derivation, which keeps its parameters and ports.
SYSTEM_CPU_BEFORE = b"    fes_i386_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"
SYSTEM_CPU_AFTER = b"    fes_i486dx_cpu #(.GOV_N(GOV_N), .GOV_D(GOV_D), .I486(I486)) cpu (\n"


# The physical read cache sits after the firmware ROM and before the guarded
# DDR window. Both the ROM and cache must have delivered their final response
# before the machine may be held.
ROM_PORT = b"""        .m_address(p0_address), .m_burstcount(p0_burstcount), .m_read(p0_read), .m_write(p0_write),
        .m_writedata(p0_writedata), .m_byteenable(p0_byteenable), .m_waitrequest(p0_waitrequest),
        .m_readdata(p0_readdata), .m_readdatavalid(p0_readdatavalid), .idle(rom_idle)
    );"""
READ_CACHE_WIRES = b"""    wire [27:0] ram_address;
    wire [7:0] ram_burstcount;
    wire ram_read, ram_write, ram_waitrequest, ram_readdatavalid;
    wire [127:0] ram_writedata, ram_readdata;
    wire [15:0] ram_byteenable;
    wire rom_port_idle, read_cache_idle;
    assign rom_idle = rom_port_idle && read_cache_idle;

"""
READ_CACHE_PORT = b"""
    fes_i486dx_read_cache #(.INDEX_BITS(13), .MAX_BURST(2), .BANK_HIGH_INDEX(1'b1)) read_cache (
        .clk(clk), .reset(p0_reset), .invalidate(cpu_reset || flush_done),
        .address(ram_address), .burstcount(ram_burstcount), .read(ram_read), .write(ram_write),
        .writedata(ram_writedata), .byteenable(ram_byteenable), .waitrequest(ram_waitrequest),
        .readdata(ram_readdata), .readdatavalid(ram_readdatavalid),
""" + ROM_PORT.replace(b".idle(rom_idle)", b".idle(read_cache_idle)")


def retarget_system_cpu(source):
    """Use the private 486DX CPU and its guest RAM read cache."""
    rom = b"    pc386_rom #(.ROM_HEX(ROM_HEX)) rom ("
    changes = [(SYSTEM_CPU_BEFORE, SYSTEM_CPU_AFTER), (rom, READ_CACHE_WIRES + rom),
               (ROM_PORT, ROM_PORT.replace(b"(p0_", b"(ram_").replace(b".idle(rom_idle)", b".idle(rom_port_idle)")
                + READ_CACHE_PORT)]
    result = source
    for before, after in changes:
        if result.count(before) != 1:
            raise ValueError("DE25 DX system anchor changed: " + before.decode())
        result = result.replace(before, after)
    return result, _record(source, result, [{"before": b.decode(), "after": a.decode(), "count": 1}
                                          for b, a in changes])


PRESENTER_UPSTREAM = "cores/fes-pc386/rtl/pc386_presenter.sv"
PRESENTER_UPSTREAM_SHA256 = "aed6df2bcb71cf1d975d5591d20d3c35258a25839743f088f9a29bc028a251b3"
LOADED_REARM_CYCLES = 8
PRESENTER_LOADED = (
    (b"    input wire pixel_clk, pixel_reset, timing_reset,\n",
     b"    input wire pixel_clk, pixel_reset, timing_reset,\n"
     b"    input wire suppress_ddr,\n"),
    (b"            if (frame_setup) begin\n"
     b"                showing <= frame_ok;\n"
     b"                if (frame_ok) begin\n",
     b"            if (frame_setup) begin\n"
     b"                showing <= frame_ok && !suppress_ddr;\n"
     b"                if (frame_ok && !suppress_ddr) begin\n"),
    (b"            if (frame_setup) begin\n"
     b"                ry <= 0; sy <= 0;\n"
     b"                request_limit <= 10'd3;\n"
     b"                request_toggle <= !request_toggle;\n"
     b"            end else if (row_setup) begin\n",
     b"            if (frame_setup) begin\n"
     b"                ry <= 0; sy <= 0;\n"
     b"                if (frame_ok && !suppress_ddr) begin\n"
     b"                    request_limit <= 10'd3;\n"
     b"                    request_toggle <= !request_toggle;\n"
     b"                end\n"
     b"            end else if (row_setup) begin\n"),
    (b"    reg loaded_flag;",
     b"    reg loaded_flag;\n    reg [2:0] loaded_report_gap;"),
    (b"            loaded_flag <= 0;",
     b"            loaded_report_gap <= 3'd0;\n            loaded_flag <= 0;"),
    (b"            request_sync <= {request_sync[1:0], request_toggle};",
     b"            if (loaded_report_gap != 0) loaded_report_gap <= loaded_report_gap - 3'd1;\n"
     b"            request_sync <= {request_sync[1:0], request_toggle};"),
    (b"            if (f_busy && f_received == f_beats && f_issued == f_beats && !ddr_read) begin",
     b"            if (f_busy && f_received == f_beats && f_issued == f_beats && !ddr_read &&\n"
     b"                loaded_report_gap == 0) begin\n"
     + f"                loaded_report_gap <= 3'd{LOADED_REARM_CYCLES - 1};".encode()),
)


def retarget_presenter_loaded(source: bytes) -> tuple[bytes, dict]:
    """Hold the completed DX fetch until its LOADED report and allow session-display DDR suppression."""
    if sha(source) != PRESENTER_UPSTREAM_SHA256:
        raise ValueError("pc386 presenter upstream changed; review the LOADED re-arm")
    result = source
    changes = []
    for before, after in PRESENTER_LOADED:
        if result.count(before) != 1:
            raise ValueError("pc386 presenter LOADED completion anchor changed")
        result = result.replace(before, after)
        changes.append({"before": before.decode(), "after": after.decode(), "count": 1})
    return result, {**_record(source, result, changes), "loaded_rearm_cycles": LOADED_REARM_CYCLES}


VGA_UPSTREAM = "cores/fes-pc386/rtl/pc386_vga.sv"
VGA_UPSTREAM_SHA256 = "d80f6f1f9ab94c2cf53704efb577a484b284d5b21d541cda4af3f6a17520a1b3"
VGA_EDITS = (
    (b"    input wire cap_waitrequest,\n",
     b"    input wire cap_waitrequest,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word,\n", 1),
    (b"        .cap_writedata(cap_writedata), .cap_waitrequest(cap_waitrequest),\n",
     b"        .cap_writedata(cap_writedata), .cap_waitrequest(cap_waitrequest),\n"
     b"        .beacon_valid(beacon_valid), .beacon_word(beacon_word),\n", 1),
)


def retarget_vga(source: bytes) -> tuple[bytes, dict]:
    """pc386_vga forwarding HDMI raster beacon pulses into pc386_vga_scanout."""
    if sha(source) != VGA_UPSTREAM_SHA256:
        raise ValueError("pc386_vga upstream changed; review beacon pass-through")
    return _apply_replacements(source, VGA_EDITS, "DE25 pc386 VGA")


VGA_SCANOUT_UPSTREAM = "cores/fes-pc386/rtl/pc386_vga_scanout.sv"
VGA_SCANOUT_UPSTREAM_SHA256 = "e7600d87e8fb8fa024dbec60ad64f59f910b3ccd096228aa00fc9839a819bf1a"
VGA_SCANOUT_EDITS = (
    (b"    wire trailer_ready;\n"
     b"    wire source_sof = dot && line_end && vnext == 0;\n"
     b"    wire begin_capture = source_sof && writer_idle && !frame_open && !frame_end_pending && trailer_ready;\n",
     b"    wire trailer_ready;\n"
     b"    wire trailer_sof_ok;\n"
     b"    wire source_sof = dot && line_end && vnext == 0;\n"
     b"    wire begin_capture = source_sof && writer_idle && !frame_open && !frame_end_pending && trailer_sof_ok;\n", 1),
    (b"    input wire cap_waitrequest,\n",
     b"    input wire cap_waitrequest,\n"
     b"    input wire beacon_valid,\n"
     b"    input wire [31:0] beacon_word,\n", 1),
    (b"            if (frame_end_pending && writer_idle) begin\n",
     b"            if (frame_end_pending && writer_idle && trailer_ready) begin\n", 1),
    (b"    wire [8:0] burst = line_known ? (line_left > 9'd16 ? 9'd16 : line_left) : 9'd16;\n"
     b"    wire can_burst = !pixel_write && (line_known ? (line_left != 0 && ready_beats >= burst) : ready_beats >= 9'd16);\n",
     b"    wire trailer_want;\n"
     b"    wire [8:0] burst = line_known ? (line_left > 9'd16 ? 9'd16 : line_left) : 9'd16;\n"
     b"    wire can_burst = !pixel_write && !trailer_want && (line_known ? (line_left != 0 && ready_beats >= burst) : ready_beats >= 9'd16);\n", 1),
    (b"        localparam [2:0] CLEAR_SLOTS = 0, IDLE = 1, INVALIDATE = 2, STAMP = 3, SIGNATURE = 4, COMMIT = 5;\n"
     b"        reg [2:0] state;\n"
     b"        reg [1:0] slot;\n"
     b"        reg [31:0] token;\n"
     b"        reg [63:0] stamp;\n"
     b"        reg rectangular;\n"
     b"        reg [31:0] crc;\n",
     b"        localparam [3:0] CLEAR_SLOTS = 0, CLEAR_PROG = 1, CLEAR_BEACON = 2, IDLE = 3,\n"
     b"                         INVALIDATE = 4, INVALIDATE_PROG = 5, PROGRESS = 6, BEACON = 7,\n"
     b"                         STAMP = 8, SIGNATURE = 9, COMMIT = 10;\n"
     b"        reg [3:0] state;\n"
     b"        reg [1:0] slot;\n"
     b"        reg [31:0] token;\n"
     b"        reg [63:0] stamp;\n"
     b"        reg rectangular;\n"
     b"        reg [31:0] crc;\n"
     b"        reg [9:0] progress_line;\n"
     b"        reg beacon_pending;\n"
     b"        reg [31:0] beacon_latched;\n"
     b"        wire [9:0] vde_clamped = vde > 11'd600 ? 10'd600 : vde[9:0];\n"
     b"        wire progress_due = frame_open && !frame_end_pending && width_seen != 10'd0 &&\n"
     b"                            ((progress_line == 10'd0 && write_line >= 10'd1) ||\n"
     b"                             (write_line >= progress_line + 10'd16));\n"
     b"        assign trailer_want = progress_due || (beacon_pending && !frame_end_pending);\n"
     b"        // A source start-of-frame may begin capture while a 1-beat BEACON write is in flight;\n"
     b"        // the trailer then goes straight to INVALIDATE when that write completes.\n"
     b"        reg sof_invalidate;\n"
     b"        assign trailer_sof_ok = state == IDLE || state == BEACON;\n", 1),
    (b"        assign cap_address = trailer_ready ? pixel_address :\n"
     b"                             state == STAMP ? address + 29'd1 :\n"
     b"                             state == SIGNATURE ? address + 29'd2 : address;\n"
     b"        assign cap_writedata = trailer_ready ? beat_head :\n"
     b"                               state == STAMP ? stamp :\n"
     b"                               state == SIGNATURE ? {~crc, 32'h31435646} :\n"
     b"                               state == COMMIT ? {6'b0, frame_height, 6'b0, frame_width, token} : 64'b0;\n"
     b"\n"
     b"        always @(posedge clk) begin\n"
     b"            if (reset) begin\n"
     b"                state <= CLEAR_SLOTS;\n"
     b"                slot <= 0;\n"
     b"                stamp <= 0;\n"
     b"                rectangular <= 0;\n"
     b"                crc <= 32'hffffffff;\n"
     b"            end else begin\n"
     b"                if (begin_capture) begin\n"
     b"                    slot <= next_capture_buffer;\n"
     b"                    token <= token == 32'hffffffff ? 32'd1 : token + 32'd1;\n"
     b"                    stamp <= system_clocks;\n"
     b"                    crc <= 32'hffffffff;\n"
     b"                    rectangular <= 1;\n"
     b"                end else if (capture_pixel) crc <= next_crc;\n"
     b"                if (line_closing && frame_open && capture_line != 0 && line_capturing && pixel_x != width_seen)\n"
     b"                    rectangular <= 0;\n"
     b"                case (state)\n"
     b"                    CLEAR_SLOTS: if (!cap_waitrequest) begin\n"
     b"                        if (slot == 2) state <= IDLE;\n"
     b"                        else slot <= slot + 2'd1;\n"
     b"                    end\n"
     b"                    IDLE: if (begin_capture) state <= INVALIDATE;\n"
     b"                          else if (frame_end_pending && writer_idle && frame_valid && rectangular &&\n"
     b"                                   width_seen != 0 && capture_line != 0) state <= STAMP;\n"
     b"                    INVALIDATE: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    STAMP: if (!cap_waitrequest) state <= SIGNATURE;\n"
     b"                    SIGNATURE: if (!cap_waitrequest) state <= COMMIT;\n"
     b"                    COMMIT: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    default: state <= CLEAR_SLOTS;\n"
     b"                endcase\n"
     b"            end\n"
     b"        end\n"
     b"    end else begin: hdmi_capture_only\n",
     b"        assign cap_address = trailer_ready ? pixel_address :\n"
     b"                             (state == CLEAR_BEACON || state == BEACON) ? TRAILER + 29'd4 :\n"
     b"                             (state == CLEAR_PROG || state == INVALIDATE_PROG || state == PROGRESS) ? address + 29'd3 :\n"
     b"                             state == STAMP ? address + 29'd1 :\n"
     b"                             state == SIGNATURE ? address + 29'd2 : address;\n"
     b"        assign cap_writedata = trailer_ready ? beat_head :\n"
     b"                               state == PROGRESS ? {1'b1, frame_valid, vde_clamped, width_seen, write_line, token} :\n"
     b"                               state == BEACON ? {32'h52415354, beacon_latched} :\n"
     b"                               state == STAMP ? stamp :\n"
     b"                               state == SIGNATURE ? {~crc, 32'h31435646} :\n"
     b"                               state == COMMIT ? {6'b0, frame_height, 6'b0, frame_width, token} : 64'b0;\n"
     b"\n"
     b"        always @(posedge clk) begin\n"
     b"            if (reset) begin\n"
     b"                state <= CLEAR_SLOTS;\n"
     b"                slot <= 0;\n"
     b"                stamp <= 0;\n"
     b"                rectangular <= 0;\n"
     b"                crc <= 32'hffffffff;\n"
     b"                progress_line <= 10'd0;\n"
     b"                beacon_pending <= 1'b0;\n"
     b"                beacon_latched <= 32'd0;\n"
     b"                sof_invalidate <= 1'b0;\n"
     b"            end else begin\n"
     b"                if (beacon_valid) begin\n"
     b"                    beacon_pending <= 1'b1;\n"
     b"                    beacon_latched <= beacon_word;\n"
     b"                end else if (state == BEACON && !cap_waitrequest) begin\n"
     b"                    beacon_pending <= 1'b0;\n"
     b"                end\n"
     b"                if (begin_capture) begin\n"
     b"                    slot <= next_capture_buffer;\n"
     b"                    token <= token == 32'hffffffff ? 32'd1 : token + 32'd1;\n"
     b"                    stamp <= system_clocks;\n"
     b"                    crc <= 32'hffffffff;\n"
     b"                    rectangular <= 1;\n"
     b"                    progress_line <= 10'd0;\n"
     b"                end else if (capture_pixel) crc <= next_crc;\n"
     b"                if (line_closing && frame_open && capture_line != 0 && line_capturing && pixel_x != width_seen)\n"
     b"                    rectangular <= 0;\n"
     b"                case (state)\n"
     b"                    CLEAR_SLOTS: if (!cap_waitrequest) state <= CLEAR_PROG;\n"
     b"                    CLEAR_PROG: if (!cap_waitrequest) begin\n"
     b"                        if (slot == 2) begin slot <= 0; state <= CLEAR_BEACON; end\n"
     b"                        else begin slot <= slot + 2'd1; state <= CLEAR_SLOTS; end\n"
     b"                    end\n"
     b"                    CLEAR_BEACON: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    IDLE: if (begin_capture) state <= INVALIDATE;\n"
     b"                          else if (frame_end_pending && writer_idle && frame_valid && rectangular &&\n"
     b"                                   width_seen != 0 && capture_line != 0) state <= STAMP;\n"
     b"                          else if (progress_due && !pixel_write) state <= PROGRESS;\n"
     b"                          else if (beacon_pending && !pixel_write && !frame_end_pending && !source_sof) state <= BEACON;\n"
     b"                    INVALIDATE: if (!cap_waitrequest) state <= INVALIDATE_PROG;\n"
     b"                    INVALIDATE_PROG: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    PROGRESS: if (!cap_waitrequest) begin progress_line <= write_line; state <= IDLE; end\n"
     b"                    BEACON: begin\n"
     b"                        if (begin_capture) sof_invalidate <= 1'b1;\n"
     b"                        if (!cap_waitrequest) begin\n"
     b"                            state <= (sof_invalidate || begin_capture) ? INVALIDATE : IDLE;\n"
     b"                            sof_invalidate <= 1'b0;\n"
     b"                        end\n"
     b"                    end\n"
     b"                    STAMP: if (!cap_waitrequest) state <= SIGNATURE;\n"
     b"                    SIGNATURE: if (!cap_waitrequest) state <= COMMIT;\n"
     b"                    COMMIT: if (!cap_waitrequest) state <= IDLE;\n"
     b"                    default: state <= CLEAR_SLOTS;\n"
     b"                endcase\n"
     b"            end\n"
     b"        end\n"
     b"    end else begin: hdmi_capture_only\n"
     b"        wire unused_beacon = ^{beacon_valid, beacon_word};\n"
     b"        assign trailer_want = 1'b0;\n"
     b"        assign trailer_sof_ok = 1'b1;\n", 1),
)


def retarget_vga_scanout(source: bytes) -> tuple[bytes, dict]:
    """pc386_vga_scanout with DE25 stripe progress watermarks (TRAILER+3) and raster beacon (TRAILER+4)."""
    if sha(source) != VGA_SCANOUT_UPSTREAM_SHA256:
        raise ValueError("pc386_vga_scanout upstream changed; review trailer derivations")
    return _apply_replacements(source, VGA_SCANOUT_EDITS, "DE25 pc386 VGA scanout")
