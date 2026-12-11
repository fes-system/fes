// Build the next tile row while the shared VRAM port drains the queued row.
module fes_holly_framebuffer (
    input  logic clk, reset, isp_reset,
    input  logic reg_valid,
    input  logic [6:0] reg_word,
    input  logic [25:0] reg_data,
    input  logic frame_begin, frame_end,
    output logic frame_done,
    input  logic pixel_valid,
    output logic pixel_ready,
    input  logic [9:0] pixel_x,
    input  logic [8:0] pixel_y,
    input  logic [15:0] pixel_color,
    output logic write_valid,
    input  logic write_ready,
    output logic [28:0] write_address,
    output logic [4:0] write_last_lane,
    input  logic write_read,
    input  logic [1:0] write_read_beat,
    output logic [127:0] write_beat
);
    localparam logic [6:0] START_RENDER = 7'h05, LINESTRIDE = 7'h13,
                           FRAME_BASE = 7'h18, CLIP_X = 7'h1a, CLIP_Y = 7'h1b;
    typedef struct packed {
        logic [22:2] base;
        logic [8:0] stride;
        logic [9:0] x_min, x_max, y_min, y_max;
    } config_t;
    config_t programmed, pending, active;
    typedef enum logic [2:0] {EMPTY, OFFSET, FIRST_PIXEL, COLLECT, QUEUE_ROW} state_t;
    state_t state;
    logic end_pending, completed, inside_clip, single_pixel;
    logic [9:0] first_x;
    logic [15:0] first_color;
    (* multstyle = "dsp" *) logic [17:0] row_words;
    logic [22:1] first_address;
    logic [4:0] lane, last_lane;
    logic build_slot;
    wire row_store = !reset && !isp_reset &&
                     (state == FIRST_PIXEL || (state == COLLECT && pixel_valid));
    wire [4:0] row_lane = state == FIRST_PIXEL ? first_address[5:1] : lane;
    wire [15:0] row_color = state == FIRST_PIXEL ? first_color : pixel_color;
    wire [2:0] store_address = {build_slot, row_lane[4:3]};
    wire [2:0] read_address = {~build_slot, write_read_beat};
    wire row_load = !reset && write_read && write_valid;

    // The published row is always the opposite slot from the one being
    // built. Each RAM stores one physical AXI pixel lane for each beat.
    // Reads and writes never address the same slot, including on an edge
    // that retires the held row and publishes the completed build.
    for (genvar bank = 0; bank < 8; bank++) begin : row_lane_bank
        (* ramstyle = "M20K, no_rw_check" *) logic [15:0] words [0:7];
        always_ff @(posedge clk) begin
            if (row_store && row_lane[2:0] == 3'(bank))
                words[store_address] <= row_color;
            if (row_load)
                write_beat[16*bank+:16] <= words[read_address];
        end
    end
    wire row_end = (&pixel_x[4:0]) || pixel_x == active.x_max;

    assign frame_done = completed && !isp_reset;
    assign inside_clip = active.stride != 0 &&
                         pixel_x >= active.x_min && pixel_x <= active.x_max &&
                         {1'b0, pixel_y} >= active.y_min && {1'b0, pixel_y} <= active.y_max;
    assign pixel_ready = !reset && !isp_reset && (state == EMPTY || state == COLLECT);

    always_ff @(posedge clk) begin
        completed <= 0;
        if (reset) begin
            programmed <= '{base:0, stride:0, x_min:0, x_max:639, y_min:0, y_max:479};
            pending <= '0;
            active <= '0;
            state <= EMPTY;
            write_valid <= 0;
            build_slot <= 0;
            end_pending <= 0;
        end else begin
            if (write_valid && write_ready) write_valid <= 0;
            if (reg_valid) begin
                case (reg_word)
                    LINESTRIDE: programmed.stride <= reg_data[8:0];
                    FRAME_BASE: programmed.base <= reg_data[22:2];
                    CLIP_X: {programmed.x_max, programmed.x_min} <= {reg_data[25:16], reg_data[9:0]};
                    CLIP_Y: {programmed.y_max, programmed.y_min} <= {reg_data[25:16], reg_data[9:0]};
                    START_RENDER: pending <= programmed;
                    default: ;
                endcase
            end
            if (frame_begin)
                active <= pending;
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
                    row_words <= pixel_y * active.stride;
                    first_x <= pixel_x;
                    first_color <= pixel_color;
                    single_pixel <= row_end;
                    state <= OFFSET;
                end
                OFFSET: begin
                    first_address <= {active.base, 1'b0} + {2'b0, row_words, 2'b0} + 22'(first_x);
                    state <= FIRST_PIXEL;
                end
                FIRST_PIXEL: begin
                    lane <= first_address[5:1] + 1'b1;
                    last_lane <= first_address[5:1];
                    state <= single_pixel ? QUEUE_ROW : COLLECT;
                end
                COLLECT: if (pixel_valid) begin
                    lane <= lane + 1'b1;
                    last_lane <= lane;
                    if (row_end) state <= QUEUE_ROW;
                end
                QUEUE_ROW: if (!write_valid || write_ready) begin
                    write_address <= {6'h0a, first_address, 1'b0};
                    write_last_lane <= last_lane;
                    build_slot <= ~build_slot;
                    write_valid <= 1;
                    state <= EMPTY;
                end
                default: state <= EMPTY;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        write_valid && !write_ready |=> write_valid && $stable({write_address, write_last_lane, build_slot}));
    assert property (@(posedge clk) disable iff (reset)
        write_read |-> write_valid);
`endif
endmodule
