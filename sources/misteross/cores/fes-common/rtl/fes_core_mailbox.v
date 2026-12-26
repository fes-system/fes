// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_core.vh"

// One-request-at-a-time HPS GPO/GPI mailbox for fes.core 2.0 (ADR 0016 Phase 2).
// Self-describing identity (words 0..15 + 4 capability words at 16..19),
// core-driven VideoInfo, generic gamepad/keypad/keyboard/pointer inputs,
// unified unit-indexed CRC-32 media transfers distinguishing held-reset-only
// rom-load units from hot-swappable removable units (#743), plus forwarding
// ports for overlay/blitter/host-audio and block/persist/wall-clock.
module fes_core_mailbox #(
    parameter bit ENABLE_OVERLAY = 0,
    parameter bit ENABLE_BLITTER = 0,
    parameter bit ENABLE_HPS_DDR = 0,
    parameter bit ENABLE_AUDIO = 0,
    parameter bit ENABLE_HOST_AUDIO = 0,
    parameter bit ENABLE_GAMEPAD = 0,
    parameter bit ENABLE_KEYPAD = 0,
    parameter bit ENABLE_KEYBOARD = 0,
    parameter bit ENABLE_POINTER = 0,
    parameter bit ENABLE_ROM_LOAD = 0,
    parameter bit ENABLE_REMOVABLE = 0,
    parameter bit ENABLE_BLOCK = 0,
    parameter bit ENABLE_PERSIST = 0,
    parameter bit ENABLE_WALL_CLOCK = 0,
    parameter [15:0] VIDEO_WIDTH = 16'd1280,
    parameter [15:0] VIDEO_HEIGHT = 16'd720,
    parameter [15:0] VIDEO_ASPECT_NUM = 16'd16,
    parameter [15:0] VIDEO_ASPECT_DEN = 16'd9,
    parameter [15:0] VIDEO_ROTATION = 16'd0,
    parameter [31:0] VIDEO_REFRESH_MHZ = 32'd60000,
    parameter [15:0] KEYBOARD_MODE = 16'd3,
    parameter bit    AUX_KEYBOARD_EVENTS = 0,
    parameter [7:0]  ROM_LOAD_UNIT_MASK = 8'h00,
    parameter [7:0]  REMOVABLE_UNIT_MASK = 8'h00,
    parameter [7:0]  WRITABLE_UNIT_MASK = 8'h00,
    parameter [31:0] UNIT0_MIN = 32'd1,
    parameter [31:0] UNIT0_MAX = 32'd16384,
    parameter [31:0] UNIT1_MIN = 32'd1,
    parameter [31:0] UNIT1_MAX = 32'd16384,
    parameter integer MEDIA_AW = 18
) (
    input  wire         clk,
    input  wire         reset,
    input  wire [31:0]  gpo,
    input  wire [127:0] build_id,
    output wire [31:0]  gpi,
    output reg          exec_reset,
    output reg  [63:0]  gamepad_buttons,
    output reg  [255:0] gamepad_analog,
    output reg  [63:0]  keypad_state,
    output reg  [143:0] keyboard_rows,
    output wire         keyboard_event_valid,
    output wire [7:0]   keyboard_event_usage,
    output wire         keyboard_event_pressed,
    output wire         pointer_valid,
    output wire         pointer_port,
    output wire [3:0]   pointer_buttons,
    output wire signed [15:0] pointer_dx,
    output wire signed [15:0] pointer_dy,
    output wire         pointer_abs_valid,
    output wire         pointer_abs_port,
    output wire [15:0]  pointer_abs_x,
    output wire [15:0]  pointer_abs_y,
    output wire [3:0]   pointer_abs_buttons,
    input  wire         video_ready,
    input  wire         video_interlaced,
    output wire [MEDIA_AW-1:0] media_write_addr,
    output wire [15:0]  media_write_data,
    output wire [1:0]   media_write_enable,
    output wire [2:0]   media_write_unit,
    output wire [15:0]  unit_state_flat,
    output reg          aux_request,
    output reg  [6:0]   aux_opcode,
    output reg  [7:0]   aux_index,
    output reg  [15:0]  aux_argument,
    input  wire         aux_response_valid,
    input  wire         aux_response_error,
    input  wire [15:0]  aux_response_data
);
    localparam [63:0] CAPABILITIES =
        `FES_CORE_INTERFACE_VIDEO_SCANOUT_CAPABILITY_MASK |
        (ENABLE_OVERLAY    ? `FES_CORE_INTERFACE_VIDEO_OVERLAY_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_BLITTER    ? `FES_CORE_INTERFACE_VIDEO_BLITTER_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_HPS_DDR    ? `FES_CORE_INTERFACE_MEMORY_HPS_DDR_CAPABILITY_MASK          : 64'd0) |
        (ENABLE_AUDIO      ? `FES_CORE_INTERFACE_AUDIO_PCM_S16_STEREO_48K_CAPABILITY_MASK : 64'd0) |
        (ENABLE_HOST_AUDIO ? `FES_CORE_INTERFACE_AUDIO_HOST_PCM_CAPABILITY_MASK          : 64'd0) |
        (ENABLE_GAMEPAD    ? `FES_CORE_INTERFACE_INPUT_GAMEPAD_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_KEYPAD     ? `FES_CORE_INTERFACE_INPUT_KEYPAD_CAPABILITY_MASK            : 64'd0) |
        (ENABLE_KEYBOARD   ? `FES_CORE_INTERFACE_INPUT_KEYBOARD_CAPABILITY_MASK          : 64'd0) |
        (ENABLE_POINTER    ? `FES_CORE_INTERFACE_INPUT_POINTER_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_ROM_LOAD   ? `FES_CORE_INTERFACE_STORAGE_ROM_LOAD_CAPABILITY_MASK        : 64'd0) |
        (ENABLE_REMOVABLE  ? `FES_CORE_INTERFACE_STORAGE_REMOVABLE_CAPABILITY_MASK       : 64'd0) |
        (ENABLE_BLOCK      ? `FES_CORE_INTERFACE_STORAGE_BLOCK_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_PERSIST    ? `FES_CORE_INTERFACE_PERSIST_STATE_CAPABILITY_MASK           : 64'd0) |
        (ENABLE_WALL_CLOCK ? `FES_CORE_INTERFACE_RTC_WALL_CLOCK_CAPABILITY_MASK          : 64'd0);

    localparam [15:0] E_OPCODE   = 16'(`FES_CORE_ERROR_INVALID_OPCODE);
    localparam [15:0] E_INDEX    = 16'(`FES_CORE_ERROR_INVALID_INDEX);
    localparam [15:0] E_ARGUMENT = 16'(`FES_CORE_ERROR_INVALID_ARGUMENT);
    localparam [15:0] E_STATE    = 16'(`FES_CORE_ERROR_INVALID_STATE);

    localparam [1:0] STATE_ABSENT  = 2'(`FES_CORE_MEDIA_STATE_ABSENT);
    localparam [1:0] STATE_EMPTY   = 2'(`FES_CORE_MEDIA_STATE_EMPTY);
    localparam [1:0] STATE_LOADING = 2'(`FES_CORE_MEDIA_STATE_LOADING);
    localparam [1:0] STATE_READY   = 2'(`FES_CORE_MEDIA_STATE_READY);

    localparam [31:0] CHUNK_MAX = `FES_CORE_MEDIA_CHUNK_MAX_BYTES;
    localparam [31:0] CRC_INIT  = `FES_CORE_MEDIA_CRC32_INITIAL;
    localparam [31:0] CRC_POLY  = `FES_CORE_MEDIA_CRC32_POLYNOMIAL;
    localparam [31:0] CRC_XOR   = `FES_CORE_MEDIA_CRC32_FINAL_XOR;

    function automatic bit unit_present(input [2:0] u);
        begin
            unit_present = (ENABLE_ROM_LOAD && ROM_LOAD_UNIT_MASK[u]) ||
                           (ENABLE_REMOVABLE && REMOVABLE_UNIT_MASK[u]);
        end
    endfunction

    function automatic bit unit_rom_load_only(input [2:0] u);
        begin
            unit_rom_load_only = ENABLE_ROM_LOAD && ROM_LOAD_UNIT_MASK[u];
        end
    endfunction

    function automatic bit unit_hot_swap(input [2:0] u);
        begin
            unit_hot_swap = ENABLE_REMOVABLE && REMOVABLE_UNIT_MASK[u];
        end
    endfunction

    function automatic [31:0] unit_min(input [2:0] u);
        begin
            case (u)
                3'd0: unit_min = UNIT0_MIN;
                3'd1: unit_min = UNIT1_MIN;
                default: unit_min = `FES_CORE_MEDIA_MIN_BYTES;
            endcase
        end
    endfunction

    function automatic [31:0] unit_max(input [2:0] u);
        begin
            case (u)
                3'd0: unit_max = UNIT0_MAX;
                3'd1: unit_max = UNIT1_MAX;
                default: unit_max = `FES_CORE_MEDIA_MAX_BYTES;
            endcase
        end
    endfunction

    function automatic [31:0] crc32_byte(input [31:0] crc, input [7:0] data);
        integer i;
        reg [31:0] c;
        begin
            c = crc ^ {24'd0, data};
            for (i = 0; i < 8; i = i + 1)
                c = c[0] ? ((c >> 1) ^ CRC_POLY) : (c >> 1);
            crc32_byte = c;
        end
    endfunction

    function automatic [15:0] identity_word(input [7:0] idx, input [127:0] id);
        begin
            case (idx)
                8'd0:  identity_word = 16'(`FES_CORE_IDENTITY_MAGIC0);
                8'd1:  identity_word = 16'(`FES_CORE_IDENTITY_MAGIC1);
                8'd2:  identity_word = 16'(`FES_CORE_TRANSPORT_MAJOR);
                8'd3:  identity_word = 16'(`FES_CORE_TRANSPORT_MINOR);
                8'd4:  identity_word = 16'(`FES_CORE_ABI_TAG);
                8'd5:  identity_word = 16'(`FES_CORE_ABI_MAJOR);
                8'd6:  identity_word = 16'(`FES_CORE_ABI_MINOR);
                8'd7:  identity_word = 16'(`FES_CORE_IDENTITY_CAP_WORD_COUNT);
                8'd8:  identity_word = {id[119:112], id[127:120]};
                8'd9:  identity_word = {id[103:96],  id[111:104]};
                8'd10: identity_word = {id[87:80],   id[95:88]};
                8'd11: identity_word = {id[71:64],   id[79:72]};
                8'd12: identity_word = {id[55:48],   id[63:56]};
                8'd13: identity_word = {id[39:32],   id[47:40]};
                8'd14: identity_word = {id[23:16],   id[31:24]};
                8'd15: identity_word = {id[7:0],     id[15:8]};
                8'd16: identity_word = CAPABILITIES[15:0];
                8'd17: identity_word = CAPABILITIES[31:16];
                8'd18: identity_word = CAPABILITIES[47:32];
                8'd19: identity_word = CAPABILITIES[63:48];
                default: identity_word = 16'd0;
            endcase
        end
    endfunction

    (* async_reg = "true" *) reg request_meta;
    (* async_reg = "true" *) reg request_sync;
    reg acknowledged_toggle;
    reg response_error;
    reg [15:0] response_data;

    wire request_toggle = (gpo & `FES_CORE_REQUEST_MASK) != 32'd0;
    wire [6:0]  opcode   = gpo[30:24];
    wire [7:0]  index    = gpo[23:16];
    wire [15:0] argument = gpo[15:0];
    wire request = (request_sync != acknowledged_toggle);

    assign gpi = `FES_CORE_SIGNATURE |
                 (acknowledged_toggle ? `FES_CORE_ACK_MASK : 32'd0) |
                 (response_error      ? `FES_CORE_ERROR_MASK : 32'd0) |
                 {16'd0, response_data};

    // Per-unit state and transfer staging.
    reg [1:0]  u_state [0:7];
    reg [15:0] u_epoch [0:7];
    reg [1:0]  u_begin_next [0:7];
    reg [1:0]  u_chunk_next [0:7];
    reg [15:0] u_begin0 [0:7];
    reg [15:0] u_begin1 [0:7];
    reg [15:0] u_begin2 [0:7];
    reg [15:0] u_chunk0 [0:7];
    reg [15:0] u_chunk1 [0:7];
    reg        u_active [0:7];
    reg [31:0] u_total [0:7];
    reg [31:0] u_expected_crc [0:7];
    reg [31:0] u_received [0:7];
    reg [31:0] u_crc [0:7];
    reg [31:0] u_chunk_len [0:7];
    reg [31:0] u_chunk_received [0:7];
    reg [8:0]  u_ordinal [0:7];

    genvar gi;
    generate
        for (gi = 0; gi < 8; gi = gi + 1) begin : gen_unit_flat
            assign unit_state_flat[gi*2 +: 2] = u_state[gi];
        end
    endgenerate

    // Find active chunk-data unit (at most one transfer writes at a time).
    reg        have_data_unit;
    reg [2:0]  data_unit;
    always @* begin
        integer k;
        have_data_unit = 1'b0;
        data_unit = 3'd0;
        for (k = 0; k < 8; k = k + 1) begin
            if (!have_data_unit && u_active[k] && u_chunk_len[k] != 32'd0) begin
                have_data_unit = 1'b1;
                data_unit = k[2:0];
            end
        end
    end

    reg [15:0] p_abs_x [0:1];
    reg [15:0] p_abs_y [0:1];

    wire pointer_ok = request && ENABLE_POINTER &&
                      opcode == 7'(`FES_CORE_OPCODE_POINTER_RELATIVE) &&
                      index[7:6] == 2'd0 && index[5:4] < 2'd2;
    assign pointer_valid   = !reset && !aux_request && pointer_ok;
    assign pointer_port    = index[4];
    assign pointer_buttons = index[3:0];
    assign pointer_dx      = {{8{argument[7]}}, argument[7:0]};
    assign pointer_dy      = {{8{argument[15]}}, argument[15:8]};

    wire pointer_abs_commit = request && ENABLE_POINTER &&
                              opcode == 7'(`FES_CORE_OPCODE_POINTER_ABSOLUTE) &&
                              index < 8'(`FES_CORE_POINTER_PORT_COUNT * `FES_CORE_POINTER_ABS_STRIDE) &&
                              index[1:0] == 2'(`FES_CORE_POINTER_ABS_COMMIT_FIELD) &&
                              (argument & ~16'(`FES_CORE_POINTER_BUTTON_MASK)) == 16'd0;
    assign pointer_abs_valid   = !reset && !aux_request && pointer_abs_commit;
    assign pointer_abs_port    = index[2];
    assign pointer_abs_x       = p_abs_x[index[2]];
    assign pointer_abs_y       = p_abs_y[index[2]];
    assign pointer_abs_buttons = argument[3:0];

    wire kbd_event_ok = request && ENABLE_KEYBOARD && KEYBOARD_MODE[1] && !AUX_KEYBOARD_EVENTS &&
                        opcode == 7'(`FES_CORE_OPCODE_KEYBOARD_EVENT) &&
                        index >= 8'd4 && index <= 8'he7 && argument <= 16'd1;
    assign keyboard_event_valid   = !reset && !aux_request && kbd_event_ok;
    assign keyboard_event_usage   = index;
    assign keyboard_event_pressed = argument[0];

    wire data_op = request && (ENABLE_ROM_LOAD || ENABLE_REMOVABLE) &&
                   opcode == 7'(`FES_CORE_OPCODE_MEDIA_DATA) &&
                   have_data_unit &&
                   (!unit_rom_load_only(data_unit) || exec_reset) &&
                   ({1'b0, index} == u_ordinal[data_unit]);
    wire [31:0] data_rem = u_chunk_len[data_unit] - u_chunk_received[data_unit];
    wire data_accept = data_op && !(data_rem == 32'd1 && argument[15:8] != 8'd0);

    assign media_write_addr   = u_received[data_unit][MEDIA_AW-1:0];
    assign media_write_data   = argument;
    assign media_write_unit   = data_unit;
    assign media_write_enable = {data_accept && data_rem > 32'd1, data_accept};

    task reject(input [15:0] code);
        begin
            response_error <= 1'b1;
            response_data  <= code;
        end
    endtask

    task accept(input [15:0] value);
        begin
            response_error <= 1'b0;
            response_data  <= value;
        end
    endtask

    task clear_unit_transfer(input [2:0] k);
        begin
            u_active[k]         <= 1'b0;
            u_begin_next[k]     <= 2'd0;
            u_chunk_next[k]     <= 2'd0;
            u_begin0[k]         <= 16'd0;
            u_begin1[k]         <= 16'd0;
            u_begin2[k]         <= 16'd0;
            u_chunk0[k]         <= 16'd0;
            u_chunk1[k]         <= 16'd0;
            u_total[k]          <= 32'd0;
            u_expected_crc[k]   <= 32'd0;
            u_received[k]       <= 32'd0;
            u_crc[k]            <= CRC_INIT;
            u_chunk_len[k]      <= 32'd0;
            u_chunk_received[k] <= 32'd0;
            u_ordinal[k]        <= 9'd0;
            if (unit_present(k) && u_state[k] == STATE_LOADING)
                u_state[k] <= STATE_EMPTY;
        end
    endtask

    wire aux_opcode_hit =
        (ENABLE_OVERLAY    && opcode >= 7'(`FES_CORE_OPCODE_OVERLAY_INFO) && opcode <= 7'(`FES_CORE_OPCODE_OVERLAY_SUBMIT)) ||
        (ENABLE_BLITTER    && opcode == 7'(`FES_CORE_OPCODE_BLIT_CONTROL)) ||
        (ENABLE_HOST_AUDIO && opcode == 7'(`FES_CORE_OPCODE_HOST_AUDIO)) ||
        (ENABLE_KEYBOARD   && AUX_KEYBOARD_EVENTS && KEYBOARD_MODE[1] &&
            ((opcode == 7'(`FES_CORE_OPCODE_KEYBOARD_EVENT) && index >= 8'd4 && index <= 8'he7 && argument <= 16'd1) ||
             (opcode == 7'(`FES_CORE_OPCODE_KEYBOARD_STATUS) && index == 8'd0 && argument == 16'd0))) ||
        (ENABLE_REMOVABLE  && (WRITABLE_UNIT_MASK != 8'h00) &&
            opcode >= 7'(`FES_CORE_OPCODE_MEDIA_SNAPSHOT_INFO) && opcode <= 7'(`FES_CORE_OPCODE_MEDIA_SNAPSHOT_DATA)) ||
        (ENABLE_BLOCK      && opcode >= 7'(`FES_CORE_OPCODE_BLOCK_INFO) && opcode <= 7'(`FES_CORE_OPCODE_BLOCK_DIRTY)) ||
        (ENABLE_PERSIST    && opcode >= 7'(`FES_CORE_OPCODE_PERSIST_INFO) && opcode <= 7'(`FES_CORE_OPCODE_PERSIST_WRITE)) ||
        (ENABLE_WALL_CLOCK && opcode == 7'(`FES_CORE_OPCODE_WALL_CLOCK));

    integer j;
    wire [2:0] m_unit  = index[5:3];
    wire [2:0] m_field = index[2:0];
    wire [2:0] h_unit  = index[4:2];
    wire [1:0] h_word  = index[1:0];
    wire       m_unit_in_range = (index[7:6] == 2'd0);
    wire       h_unit_in_range = (index[7:5] == 3'd0);

    wire [31:0] tmp_total  = {u_begin1[h_unit], u_begin0[h_unit]};
    wire [31:0] tmp_crc    = {argument, u_begin2[h_unit]};
    wire [31:0] tmp_offset = {u_chunk1[h_unit], u_chunk0[h_unit]};
    wire [31:0] tmp_len    = {16'd0, argument};
    wire [31:0] crc_step0  = crc32_byte(u_crc[data_unit], argument[7:0]);
    wire [31:0] crc_step1  = crc32_byte(crc_step0, argument[15:8]);
    wire [15:0] unit_flags = (unit_rom_load_only(m_unit) ? 16'(`FES_CORE_MEDIA_FLAG_ROM_LOAD_ONLY_MASK) : 16'd0) |
                             (unit_hot_swap(m_unit)      ? 16'(`FES_CORE_MEDIA_FLAG_HOT_SWAP_MASK)      : 16'd0) |
                             (WRITABLE_UNIT_MASK[m_unit] ? 16'(`FES_CORE_MEDIA_FLAG_WRITABLE_MASK)      : 16'd0);

    always @(posedge clk) begin
        if (reset) begin
            request_meta        <= 1'b0;
            request_sync        <= 1'b0;
            acknowledged_toggle <= 1'b0;
            response_error      <= 1'b0;
            response_data       <= 16'd0;
            exec_reset          <= 1'b1;
            gamepad_buttons     <= 64'd0;
            gamepad_analog      <= 256'd0;
            keypad_state        <= 64'd0;
            keyboard_rows       <= 144'd0;
            p_abs_x[0]          <= 16'd0;
            p_abs_x[1]          <= 16'd0;
            p_abs_y[0]          <= 16'd0;
            p_abs_y[1]          <= 16'd0;
            aux_request         <= 1'b0;
            aux_opcode          <= 7'd0;
            aux_index           <= 8'd0;
            aux_argument        <= 16'd0;
            for (j = 0; j < 8; j = j + 1) begin
                u_state[j] <= unit_present(j[2:0]) ? STATE_EMPTY : STATE_ABSENT;
                u_epoch[j] <= 16'd0;
                clear_unit_transfer(j[2:0]);
            end
        end else begin
            request_meta <= request_toggle;
            request_sync <= request_meta;

            if (aux_request) begin
                if (aux_response_valid) begin
                    aux_request         <= 1'b0;
                    response_error      <= aux_response_error;
                    response_data       <= aux_response_data;
                    acknowledged_toggle <= request_sync;
                end
            end else if (request) begin
                if (aux_opcode_hit) begin
                    aux_request  <= 1'b1;
                    aux_opcode   <= opcode;
                    aux_index    <= index;
                    aux_argument <= argument;
                end else begin
                    acknowledged_toggle <= request_sync;
                    case (opcode)
                        7'(`FES_CORE_OPCODE_IDENTITY): begin
                            if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (index >= 8'(`FES_CORE_IDENTITY_WORD_COUNT)) reject(E_INDEX);
                            else accept(identity_word(index, build_id));
                        end
                        7'(`FES_CORE_OPCODE_EXECUTION): begin
                            if (index != 8'd0) reject(E_INDEX);
                            else if (argument > 16'd1) reject(E_ARGUMENT);
                            else begin
                                if (argument == 16'd0) begin
                                    exec_reset      <= 1'b1;
                                    gamepad_buttons <= 64'd0;
                                    gamepad_analog  <= 256'd0;
                                    keypad_state    <= 64'd0;
                                    keyboard_rows   <= 144'd0;
                                    p_abs_x[0]      <= 16'd0;
                                    p_abs_x[1]      <= 16'd0;
                                    p_abs_y[0]      <= 16'd0;
                                    p_abs_y[1]      <= 16'd0;
                                    for (j = 0; j < 8; j = j + 1)
                                        clear_unit_transfer(j[2:0]);
                                end else begin
                                    exec_reset <= 1'b0;
                                end
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_VIDEO_INFO): begin
                            if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (index >= 8'(`FES_CORE_VIDEO_INFO_WORD_COUNT)) reject(E_INDEX);
                            else begin
                                case (index[2:0])
                                    3'd0: accept(VIDEO_WIDTH);
                                    3'd1: accept(VIDEO_HEIGHT);
                                    3'd2: accept(VIDEO_ASPECT_NUM);
                                    3'd3: accept(VIDEO_ASPECT_DEN);
                                    3'd4: accept(VIDEO_ROTATION & 16'(`FES_CORE_VIDEO_ROTATION_MASK));
                                    3'd5: accept(VIDEO_REFRESH_MHZ[15:0]);
                                    3'd6: accept(VIDEO_REFRESH_MHZ[31:16]);
                                    3'd7: accept({14'd0, video_interlaced, video_ready});
                                endcase
                            end
                        end
                        7'(`FES_CORE_OPCODE_GAMEPAD_BUTTONS): begin
                            if (!ENABLE_GAMEPAD) reject(E_OPCODE);
                            else if (index >= 8'(`FES_CORE_GAMEPAD_PORT_COUNT)) reject(E_INDEX);
                            else begin
                                gamepad_buttons[index[1:0]*16 +: 16] <= argument;
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_GAMEPAD_ANALOG): begin
                            if (!ENABLE_GAMEPAD) reject(E_OPCODE);
                            else if (index >= 8'(`FES_CORE_GAMEPAD_PORT_COUNT * `FES_CORE_GAMEPAD_AXIS_COUNT)) reject(E_INDEX);
                            else begin
                                gamepad_analog[index[3:0]*16 +: 16] <= argument;
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_KEYPAD_STATE): begin
                            if (!ENABLE_KEYPAD) reject(E_OPCODE);
                            else if (index >= 8'(`FES_CORE_KEYPAD_PORT_COUNT)) reject(E_INDEX);
                            else begin
                                keypad_state[index[1:0]*16 +: 16] <= argument;
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_KEYBOARD_HID): begin
                            if (!ENABLE_KEYBOARD || !KEYBOARD_MODE[0]) reject(E_OPCODE);
                            else if (index > 8'd8) reject(E_INDEX);
                            else if ((index == 8'd0 && (argument & 16'(`FES_CORE_KEYBOARD_RESERVED_ROW0_MASK)) != 16'd0) ||
                                     (index == 8'd8 && (argument & ~16'(`FES_CORE_KEYBOARD_MODIFIER_MASK)) != 16'd0))
                                reject(E_ARGUMENT);
                            else begin
                                keyboard_rows[index[3:0]*16 +: 16] <= argument;
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_KEYBOARD_EVENT): begin
                            if (!ENABLE_KEYBOARD || !KEYBOARD_MODE[1]) reject(E_OPCODE);
                            else if (index < 8'd4 || index > 8'he7) reject(E_INDEX);
                            else if (argument > 16'd1) reject(E_ARGUMENT);
                            else accept(16'(`FES_CORE_KEYBOARD_STATUS_ACCEPTED_MASK));
                        end
                        7'(`FES_CORE_OPCODE_KEYBOARD_STATUS): begin
                            if (!ENABLE_KEYBOARD) reject(E_OPCODE);
                            else if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (index == 8'd0) accept(16'd0);
                            else if (index == 8'd1) accept(KEYBOARD_MODE);
                            else reject(E_INDEX);
                        end
                        7'(`FES_CORE_OPCODE_POINTER_RELATIVE): begin
                            if (!ENABLE_POINTER) reject(E_OPCODE);
                            else if (index[7:6] != 2'd0 || index[5:4] >= 2'd2) reject(E_INDEX);
                            else accept(16'd0);
                        end
                        7'(`FES_CORE_OPCODE_POINTER_ABSOLUTE): begin
                            if (!ENABLE_POINTER) reject(E_OPCODE);
                            else if (index >= 8'(`FES_CORE_POINTER_PORT_COUNT * `FES_CORE_POINTER_ABS_STRIDE)) reject(E_INDEX);
                            else begin
                                case (index[1:0])
                                    2'd0: begin p_abs_x[index[2]] <= argument; accept(16'd0); end
                                    2'd1: begin p_abs_y[index[2]] <= argument; accept(16'd0); end
                                    2'd2: begin
                                        if ((argument & ~16'(`FES_CORE_POINTER_BUTTON_MASK)) != 16'd0) reject(E_ARGUMENT);
                                        else accept(16'd0);
                                    end
                                    default: reject(E_INDEX);
                                endcase
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_INFO): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (!m_unit_in_range) reject(E_INDEX);
                            else if (!unit_present(m_unit)) accept(16'd0);
                            else begin
                                case (m_field)
                                    3'd0: accept(unit_min(m_unit)[15:0]);
                                    3'd1: accept(unit_min(m_unit)[31:16]);
                                    3'd2: accept(unit_max(m_unit)[15:0]);
                                    3'd3: accept(unit_max(m_unit)[31:16]);
                                    3'd4: accept(CHUNK_MAX[15:0]);
                                    3'd5: accept({14'd0, u_state[m_unit]});
                                    3'd6: accept(unit_flags);
                                    3'd7: accept(u_epoch[m_unit]);
                                endcase
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_BEGIN): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (!h_unit_in_range || !unit_present(h_unit)) reject(E_INDEX);
                            else if (unit_rom_load_only(h_unit) && !exec_reset) reject(E_STATE);
                            else if (h_word != u_begin_next[h_unit]) reject(E_INDEX);
                            else begin
                                case (h_word)
                                    2'd0: begin u_begin0[h_unit] <= argument; u_begin_next[h_unit] <= 2'd1; accept(16'd0); end
                                    2'd1: begin u_begin1[h_unit] <= argument; u_begin_next[h_unit] <= 2'd2; accept(16'd0); end
                                    2'd2: begin u_begin2[h_unit] <= argument; u_begin_next[h_unit] <= 2'd3; accept(16'd0); end
                                    2'd3: begin
                                        u_begin_next[h_unit] <= 2'd0;
                                        if (tmp_total < unit_min(h_unit) || tmp_total > unit_max(h_unit)) begin
                                            reject(E_ARGUMENT);
                                        end else begin
                                            u_active[h_unit]         <= 1'b1;
                                            u_state[h_unit]          <= STATE_LOADING;
                                            u_total[h_unit]          <= tmp_total;
                                            u_expected_crc[h_unit]   <= tmp_crc;
                                            u_received[h_unit]       <= 32'd0;
                                            u_crc[h_unit]            <= CRC_INIT;
                                            u_chunk_next[h_unit]     <= 2'd0;
                                            u_chunk_len[h_unit]      <= 32'd0;
                                            u_chunk_received[h_unit] <= 32'd0;
                                            u_ordinal[h_unit]        <= 9'd0;
                                            accept(16'd0);
                                        end
                                    end
                                endcase
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_CHUNK): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (!h_unit_in_range || !unit_present(h_unit)) reject(E_INDEX);
                            else if (unit_rom_load_only(h_unit) && !exec_reset) reject(E_STATE);
                            else if (!u_active[h_unit] || u_chunk_len[h_unit] != 32'd0) reject(E_STATE);
                            else if (h_word != u_chunk_next[h_unit]) reject(E_INDEX);
                            else begin
                                case (h_word)
                                    2'd0: begin u_chunk0[h_unit] <= argument; u_chunk_next[h_unit] <= 2'd1; accept(16'd0); end
                                    2'd1: begin u_chunk1[h_unit] <= argument; u_chunk_next[h_unit] <= 2'd2; accept(16'd0); end
                                    2'd2: begin
                                        u_chunk_next[h_unit] <= 2'd0;
                                        if (tmp_offset != u_received[h_unit] || tmp_len == 32'd0 ||
                                            tmp_len > CHUNK_MAX || tmp_offset + tmp_len > u_total[h_unit]) begin
                                            reject(E_ARGUMENT);
                                        end else begin
                                            u_chunk_len[h_unit]      <= tmp_len;
                                            u_chunk_received[h_unit] <= 32'd0;
                                            u_ordinal[h_unit]        <= 9'd0;
                                            accept(16'd0);
                                        end
                                    end
                                    default: reject(E_INDEX);
                                endcase
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_DATA): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (!have_data_unit) reject(E_STATE);
                            else if (unit_rom_load_only(data_unit) && !exec_reset) reject(E_STATE);
                            else if ({1'b0, index} != u_ordinal[data_unit]) reject(E_INDEX);
                            else if (data_rem == 32'd1 && argument[15:8] != 8'd0) reject(E_ARGUMENT);
                            else begin
                                if (data_rem > 32'd1) begin
                                    u_received[data_unit] <= u_received[data_unit] + 32'd2;
                                    if (u_chunk_received[data_unit] + 32'd2 == u_chunk_len[data_unit]) begin
                                        u_chunk_len[data_unit]      <= 32'd0;
                                        u_chunk_received[data_unit] <= 32'd0;
                                        u_ordinal[data_unit]        <= 9'd0;
                                    end else begin
                                        u_chunk_received[data_unit] <= u_chunk_received[data_unit] + 32'd2;
                                        u_ordinal[data_unit]        <= u_ordinal[data_unit] + 9'd1;
                                    end
                                    u_crc[data_unit] <= crc_step1;
                                end else begin
                                    u_received[data_unit]       <= u_received[data_unit] + 32'd1;
                                    u_chunk_len[data_unit]      <= 32'd0;
                                    u_chunk_received[data_unit] <= 32'd0;
                                    u_ordinal[data_unit]        <= 9'd0;
                                    u_crc[data_unit]            <= crc_step0;
                                end
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_COMMIT): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (index >= 8'd8 || !unit_present(index[2:0])) reject(E_INDEX);
                            else if (unit_rom_load_only(index[2:0]) && !exec_reset) reject(E_STATE);
                            else if (!u_active[index[2:0]] || u_chunk_len[index[2:0]] != 32'd0 ||
                                     u_received[index[2:0]] != u_total[index[2:0]])
                                reject(E_STATE);
                            else if ((u_crc[index[2:0]] ^ CRC_XOR) != u_expected_crc[index[2:0]]) begin
                                u_active[index[2:0]] <= 1'b0;
                                u_state[index[2:0]]  <= STATE_EMPTY;
                                reject(E_ARGUMENT);
                            end else begin
                                u_active[index[2:0]] <= 1'b0;
                                u_state[index[2:0]]  <= STATE_READY;
                                u_epoch[index[2:0]]  <= u_epoch[index[2:0]] + 16'd1;
                                accept(16'd0);
                            end
                        end
                        7'(`FES_CORE_OPCODE_MEDIA_EJECT): begin
                            if (!ENABLE_ROM_LOAD && !ENABLE_REMOVABLE) reject(E_OPCODE);
                            else if (argument != 16'd0) reject(E_ARGUMENT);
                            else if (index >= 8'd8 || !unit_present(index[2:0])) reject(E_INDEX);
                            else if (unit_rom_load_only(index[2:0]) && !exec_reset) reject(E_STATE);
                            else begin
                                u_active[index[2:0]]         <= 1'b0;
                                u_begin_next[index[2:0]]     <= 2'd0;
                                u_chunk_next[index[2:0]]     <= 2'd0;
                                u_chunk_len[index[2:0]]      <= 32'd0;
                                u_chunk_received[index[2:0]] <= 32'd0;
                                u_ordinal[index[2:0]]        <= 9'd0;
                                u_state[index[2:0]]          <= STATE_EMPTY;
                                u_epoch[index[2:0]]          <= u_epoch[index[2:0]] + 16'd1;
                                accept(16'd0);
                            end
                        end
                        default: reject(E_OPCODE);
                    endcase
                end
            end
        end
    end
endmodule
