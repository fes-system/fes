// Build the next tile row while the shared VRAM port drains the queued row.
module fes_holly_framebuffer (
    input  logic clk, reset, isp_reset,
    input  logic reg_valid,
    input  logic [6:0] reg_word,
    input  logic [25:0] reg_data,
    input  logic [18:0] scaler_control,
    input  logic frame_begin, frame_end,
    output logic frame_done,
    output logic [1:0] discard_parity,
    input  logic pixel_valid,
    output logic pixel_ready,
    input  logic [9:0] pixel_x,
    input  logic [8:0] pixel_y,
    input  logic [15:0] pixel_color,
    input  logic [23:0] pixel_rgb,
    output logic write_valid,
    input  logic write_ready,
    output logic [28:0] write_address,
    output logic [4:0] write_last_lane,
    output logic [1:0] write_trim,
    input  logic write_read,
    input  logic [1:0] write_read_beat,
    output logic [127:0] write_beat
);
    localparam logic [6:0] START_RENDER = 7'h05, FB_W_CTRL = 7'h12, LINESTRIDE = 7'h13,
                           FRAME_BASE = 7'h18, FIELD_BASE = 7'h19, CLIP_X = 7'h1a, CLIP_Y = 7'h1b;
    typedef struct packed {
        logic rgb24, texture_target;
        logic [22:2] base;
        logic [8:0] stride;
        logic [9:0] x_min, x_max, y_min, y_max;
    } config_t;
    config_t programmed, pending, active;
    logic [22:2] field_base, row_base;
    logic pending_fields, active_fields, pending_odd, active_odd;
    // Type B interlace stores one field per render. Select its base at
    // STARTRENDER and apply clipping in the original raster coordinates.
    wire field_mode = scaler_control[17:0] == 18'h20800;
    wire selected_row = !active_fields || pixel_y[0] == active_odd;
    // The writer selects its row parity from the latched render, never
    // from a register write during the current render.
    assign discard_parity = {active_fields && !active_odd, active_fields && active_odd};
    wire [8:0] row_index = active_fields ? {1'b0, pixel_y[8:1]} : pixel_y;
    typedef enum logic [2:0] {EMPTY, OFFSET, FIRST_PIXEL, COLLECT, QUEUE_ROW, QUEUE_OTHER} state_t;
    state_t state;
    logic end_pending, completed, inside_clip, single_pixel;
    logic [9:0] first_x;
    logic [23:0] first_color;
    logic [7:0] carry_red;
    logic trim_end;
    (* multstyle = "dsp" *) logic [17:0] row_words;
    logic [22:1] first_address;
    logic [4:0] last_lane;
    logic build_slot;
    // Texture targets interleave consecutive 32-bit words across the
    // two linear VRAM banks. A 32-pixel row occupies at most 16 lanes
    // per bank. Store each half in its own pair of beats in the same slot.
    wire interleave = active.texture_target && !active.rgb24;
    logic queued_texture, both_banks;
    logic [1:0][4:0] bank_last;
    wire [22:1] bank_start = {first_address[2],first_address[22:3],first_address[1]};
    wire [22:1] other_start = {~first_address[2],first_address[22:3]+20'(first_address[2]),1'b0};
    logic [5:0] physical_lane;
    wire [5:0] physical = state == FIRST_PIXEL ? first_address[6:1] : physical_lane;
    // A linear write can carry into bit 22. For a texture that bit
    // selects a bank, so end both requests before the 8 MiB wrap.
    wire texture_wrap = interleave && (&first_address[22:7]) && (&physical);
    wire [4:0] bank_lane = {physical[5:2],physical[0]};
    // A tile row is two 48-byte requests in RGB888, each fitting in the
    // existing 32 halfword lanes. Both can straddle a 64-byte boundary.
    wire row_end = (active.rgb24 ? &pixel_x[3:0] : &pixel_x[4:0]) || pixel_x == active.x_max;
    wire [23:0] incoming = active.rgb24 ? pixel_rgb : {8'b0,pixel_color};
    wire [23:0] color = state == FIRST_PIXEL ? first_color : incoming;
    wire odd_byte = active.rgb24 && (state == FIRST_PIXEL ? first_x[0] : pixel_x[0]);
    wire [4:0] current_lane = interleave ? {physical[1],bank_lane[3:0]} :
                              physical[4:0];
    wire [4:0] next_lane = current_lane + 1'b1;

    // A 24-bit pixel may update two adjacent halfwords. The even and
    // odd lanes always occupy different banks, also across beats 3 and 0.
    // Read one physical 128-bit beat from the opposite slot while the
    // writer fills this slot. A stalled request keeps the slot until B.
    wire row_store = !reset && !isp_reset && (state == FIRST_PIXEL || (state == COLLECT && pixel_valid));
    wire row_load = !reset && write_read && write_valid;
    wire [2:0] read_address = {~build_slot, queued_texture ? write_address[22] : write_read_beat[1],
                               write_read_beat[0]};
    wire [15:0] low_word = odd_byte ? {color[7:0],carry_red} : color[15:0];
    wire [15:0] high_word = odd_byte ? color[23:8] : {8'b0,color[23:16]};
    wire [15:0] even_word = current_lane[0] ? high_word : low_word;
    wire [15:0] odd_word = current_lane[0] ? low_word : high_word;
    // Pair lanes of like parity in each memory. At most one halfword
    // of each pair can be written by a single 16- or 24-bit pixel.
    for (genvar pair = 0; pair < 4; pair++) begin : row_lane_pair
        localparam int BANK = 4*(pair/2) + pair%2;
        (* ramstyle = "M20K, no_rw_check" *) logic [31:0] words [0:7];
        wire [4:1] target = pair % 2 == 0 ? next_lane[4:1] : current_lane[4:1];
        wire [15:0] data = pair % 2 == 0 ? even_word : odd_word;
        wire enable = active.rgb24 || current_lane[0] == 1'(pair);
        always_ff @(posedge clk) begin
            if (row_store && enable && target[2] == 1'(pair/2)) begin
                if (target[1])
                    words[{build_slot,target[4:3]}][31:16] <= data;
                else
                    words[{build_slot,target[4:3]}][15:0] <= data;
            end
            if (row_load) begin
                write_beat[16*BANK+:16] <= words[read_address][15:0];
                write_beat[16*(BANK+2)+:16] <= words[read_address][31:16];
            end
        end
    end

    assign frame_done = completed && !isp_reset;
    assign inside_clip = active.stride != 0 && selected_row &&
                         pixel_x >= active.x_min && pixel_x <= active.x_max &&
                         {1'b0, pixel_y} >= active.y_min && {1'b0, pixel_y} <= active.y_max;
    assign pixel_ready = !reset && !isp_reset && (state == EMPTY || state == COLLECT);

    always_ff @(posedge clk) begin
        completed <= 0;
        if (reset) begin
            programmed <= '{rgb24:0, texture_target:0, base:0, stride:0, x_min:0, x_max:639, y_min:0, y_max:479};
            pending <= '0;
            active <= '0;
            field_base <= 0;
            pending_odd <= 0;
            active_odd <= 0;
            pending_fields <= 0;
            active_fields <= 0;
            state <= EMPTY;
            write_valid <= 0;
            build_slot <= 0;
            end_pending <= 0;
        end else begin
            if (write_valid && write_ready) write_valid <= 0;
            if (reg_valid) begin
                case (reg_word)
                    FB_W_CTRL: programmed.rgb24 <= reg_data[2:0] == 4;
                    LINESTRIDE: programmed.stride <= reg_data[8:0];
                    FRAME_BASE: {programmed.texture_target,programmed.base} <= {reg_data[24],reg_data[22:2]};
                    FIELD_BASE: field_base <= reg_data[22:2];
                    CLIP_X: {programmed.x_max, programmed.x_min} <= {reg_data[25:16], reg_data[9:0]};
                    CLIP_Y: {programmed.y_max, programmed.y_min} <= {reg_data[25:16], reg_data[9:0]};
                    START_RENDER: begin
                        pending <= programmed;
                        if (field_mode && scaler_control[18]) pending.base <= field_base;
                        pending_fields <= field_mode;
                        pending_odd <= scaler_control[18];
                    end
                    default: ;
                endcase
            end
            if (frame_begin) begin
                active <= pending;
                active_fields <= pending_fields;
                active_odd <= pending_odd;
            end
            if (frame_end)
                end_pending <= 1;
            if ((frame_end || end_pending) && state == EMPTY && !write_valid && !(pixel_valid && inside_clip)) begin
                completed <= 1;
                end_pending <= 0;
            end

            // A previously offered full row belongs to the port until READY.
            // Drop only the partial row and any old completion event.
            if (isp_reset) begin
                state <= EMPTY;
                end_pending <= 0;
                completed <= 0;
            end else case (state)
                EMPTY: if (pixel_valid && inside_clip) begin
                    row_words <= row_index * active.stride;
                    row_base <= active.base;
                    first_x <= pixel_x;
                    first_color <= incoming;
                    single_pixel <= row_end;
                    state <= OFFSET;
                end
                OFFSET: begin
                    first_address <= {row_base, 1'b0} + {2'b0, row_words, 2'b0} +
                                     22'(first_x) + (active.rgb24 ? 22'(first_x[9:1]) : 22'd0);
                    state <= FIRST_PIXEL;
                end
                FIRST_PIXEL, COLLECT: if (state == FIRST_PIXEL || pixel_valid) begin
                    // Little-endian B,G,R. An odd pixel completes the halfword
                    // containing its neighbour's red byte. A clipped first or
                    // last byte is protected by the outgoing AXI strobes.
                    physical_lane <= physical + 1'b1 + 6'(odd_byte);
                    bank_last[physical[1]] <= bank_lane;
                    if (state == FIRST_PIXEL) both_banks <= 0;
                    else if (physical[1] != first_address[2]) both_banks <= 1;
                    carry_red <= color[23:16];
                    last_lane <= active.rgb24 ? next_lane : current_lane;
                    trim_end <= active.rgb24 && !odd_byte;
                    state <= (texture_wrap || (state == FIRST_PIXEL ? single_pixel : row_end))
                             ? QUEUE_ROW : COLLECT;
                end
                QUEUE_ROW: if (!write_valid || write_ready) begin
                    queued_texture <= interleave;
                    write_address <= {6'h0a, interleave ? bank_start : first_address, 1'b0};
                    write_last_lane <= interleave ? bank_last[first_address[2]] : last_lane;
                    write_trim <= {trim_end,active.rgb24 && first_x[0]};
                    build_slot <= ~build_slot;
                    write_valid <= 1;
                    state <= interleave && both_banks ? QUEUE_OTHER : EMPTY;
                end
                QUEUE_OTHER: if (write_ready) begin
                    // Retain the slot across the first response.
                    write_address <= {6'h0a,other_start,1'b0};
                    write_last_lane <= bank_last[~first_address[2]];
                    write_valid <= 1;
                    state <= EMPTY;
                end
                default: state <= EMPTY;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        write_valid && !write_ready |=> write_valid && $stable({write_address, write_last_lane, write_trim, build_slot}));
    assert property (@(posedge clk) disable iff (reset)
        write_read |-> write_valid);
`endif
endmodule
