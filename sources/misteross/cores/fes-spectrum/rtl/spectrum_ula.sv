// SPDX-License-Identifier: GPL-2.0-or-later
// ZX Spectrum ULA timing: T-state clock, frame interrupt, CPU contention,
// screen fetch, floating bus and the rendered picture.
//
// tick_p/tick_n are the free-running T-state edges. The CPU receives them as
// ce_p/ce_n unless the ULA holds its clock high: at tick_n of a contended T
// state, a contention request suppresses ce_n and the following ce_p, exactly
// as the real ULA stretches the high half of the CPU clock.
//
// A T state is 14 or 15 clocks at the model's speed, or 5 clocks in turbo:
// tick_p, two clocks, tick_n, one clock. That is the shortest exact T state:
// the CPU presents a new bus cycle two clocks after ce_p, the contention
// decision registers it a clock before tick_n, and ce_n and ce_p may not be
// on consecutive clocks. Turbo is chosen at each tick_p and changes only how
// many clocks a T state lasts. Screen memory reads and CPU writes keep their
// order in T states at either speed (see the screen port schedule), so the
// machine is the same in T states.
//
// Each model's frame, interrupt and first paper pixel follow Fuse's
// libspectrum timing table. hx/vy count T states within a line and lines
// within a frame such that the first paper pixel is at hx=32, vy=0. A paper
// chunk's bitmap and attribute are read two T states after the chunk begins,
// so a write whose T1 began in the chunk's first T state is shown and a later
// one is not; a chunk takes the border register as it was at its last T
// state, so an OUT whose T2 began by then is shown. This is Fuse's display
// model. The visible picture is 320x240: 32 border pixels left and right,
// 24 lines above and below the 256x192 paper.
module spectrum_ula (
    // 0 48K, 1 128K/+2, 2 +2A/+3, 3 Pentagon 128; changes only in reset.
    input  wire [1:0]  model,
    input  wire        clk,
    input  wire        reset,
    input  wire        turbo,
    output reg         tick_p = 1'b0,
    output reg         tick_n = 1'b0,
    // Contention: the CPU's presented cycle asks to be stretched in this slot.
    input  wire        contend_request,
    output wire        cpu_ce_p,
    output wire        cpu_ce_n,
    output wire        int_n,
    // Screen memory read port: a 14-bit offset read in banks 5 and 7 at once,
    // data three clocks after the address. screen7 is the 128K-class
    // shadow-screen select (port $7FFD bit 3).
    input  wire        screen7,
    output reg  [13:0] screen_addr = 14'd0,
    input  wire [7:0]  screen5_data,
    input  wire [7:0]  screen7_data,
    input  wire [2:0]  border,
    output reg  [7:0]  floating = 8'hff,
    // One 8-pixel chunk as the ULA sees it: {bitmap[7:0], ink[3:0],
    // paper[3:0]} with 4-bit {bright, green, red, blue} colours, FLASH
    // already resolved; a border chunk has bitmap 0 and the border as paper.
    output reg         pixel_we = 1'b0,
    output reg  [7:0]  pixel_row = 8'd0,
    output reg  [5:0]  pixel_chunk = 6'd0,
    output reg  [15:0] pixel_data = 16'd0,
    output reg         frame_done = 1'b0
);
    // Contention: 0 none, 1 Sinclair 6,5,4,3,2,1,0,0 from the T state before
    // the first paper pixel, 2 Amstrad 1,0,7,6,5,4,3,2 from four before it.
    wire [1:0] contention = model == 2'd3 ? 2'd0 : model == 2'd2 ? 2'd2 : 2'd1;
    // Floating bus: the Amstrad's is one T state later with bit 0 set; the
    // Pentagon's port $FF is the Sinclair pattern four T states later, from
    // its 36 T left border in Fuse's model.
    wire float_amstrad = model == 2'd2;
    wire float_pentagon = model == 2'd3;
    wire shadow = model != 2'd0;
    // Each model's frame, registered: a T state's rate as phase_add/phase_mod
    // of clk (48K and Pentagon 3.5 MHz, 128K/+2A 3.5469 MHz, from 52.224
    // MHz), the last T state of a line and of a frame, the last line, the
    // first line of the top border, the end of INT, and the counters at
    // frame T state 0, which put the first paper pixel at Fuse's T state
    // 14336, 14362, 14365 or 17988.
    reg [17:0] phase_add = 18'd875, phase_mod = 18'd13056;
    reg [8:0] line_t_last = 9'd223, line_last_y = 9'd311, top_y = 9'd288;
    reg [16:0] frame_t_last = 17'd69887, int_end = 17'd30;
    reg [8:0] hx0 = 9'd32, vy0 = 9'd248;
    always @(posedge clk) begin
        phase_add <= model == 2'd1 || model == 2'd2 ? 18'd11823 : 18'd875;
        phase_mod <= model == 2'd1 || model == 2'd2 ? 18'd174080 : 18'd13056;
        line_t_last <= model == 2'd1 || model == 2'd2 ? 9'd227 : 9'd223;
        int_end <= model == 2'd1 || model == 2'd3 ? 17'd34 : 17'd30;
        case (model)
            2'd0: begin   // 312 lines of 224
                line_last_y <= 9'd311; top_y <= 9'd288; frame_t_last <= 17'd69887;
                hx0 <= 9'd32; vy0 <= 9'd248;
            end
            2'd1: begin   // 311 lines of 228
                line_last_y <= 9'd310; top_y <= 9'd287; frame_t_last <= 17'd70907;
                hx0 <= 9'd34; vy0 <= 9'd248;
            end
            2'd2: begin   // 311 lines of 228
                line_last_y <= 9'd310; top_y <= 9'd287; frame_t_last <= 17'd70907;
                hx0 <= 9'd31; vy0 <= 9'd248;
            end
            default: begin   // 320 lines of 224
                line_last_y <= 9'd319; top_y <= 9'd296; frame_t_last <= 17'd71679;
                hx0 <= 9'd188; vy0 <= 9'd239;
            end
        endcase
    end

    // ---------------------------------------------------------------- clock
    // At the model's speed the rational rate is phase_add/phase_mod of clk and
    // tick_n comes 7 clocks after tick_p; in turbo it comes 3 after. The phase
    // holds through turbo T states, so the first T state after them is a full
    // one.
    reg [17:0] phase = 18'd0;
    reg [3:0] since_p = 4'd0;
    reg fast = 1'b0;
    wire [18:0] phase_sum = {1'b0, phase} + {1'b0, phase_add};
    wire wrap = phase_sum >= {1'b0, phase_mod};
    // The last clock of a T state; tick_p follows it.
    wire slot_end = fast ? since_p == 4'd4 : wrap;
    always @(posedge clk) begin
        tick_p <= 1'b0;
        tick_n <= 1'b0;
        if (reset) begin
            phase <= 18'd0;
            since_p <= 4'd0;
            fast <= 1'b0;
        end else begin
            if (!fast) phase <= wrap ? 18'(phase_sum - {1'b0, phase_mod}) : phase_sum[17:0];
            if (slot_end) begin
                since_p <= 4'd0;
                tick_p <= 1'b1;
                fast <= turbo;
            end else begin
                if (since_p == (fast ? 4'd2 : 4'd6)) tick_n <= 1'b1;
                if (since_p != 4'd15) since_p <= since_p + 4'd1;
            end
        end
    end

    // --------------------------------------------------------- frame timing
    reg [16:0] t = 17'd0;
    reg [8:0] hx = 9'd32;
    reg [8:0] vy = 9'd248;
    // FLASH swaps ink and paper every 16 frames.
    reg [4:0] flash_count = 5'd0;
    wire flash = flash_count[4];
    always @(posedge clk) begin
        if (reset) begin
            t <= 17'd0;
            hx <= hx0;
            vy <= vy0;
            flash_count <= 5'd0;
        end else if (tick_p) begin
            if (t == frame_t_last) begin
                t <= 17'd0;
                hx <= hx0;
                vy <= vy0;
                flash_count <= flash_count + 5'd1;
            end else begin
                t <= t + 17'd1;
                if (hx == line_t_last) begin
                    hx <= 9'd0;
                    vy <= vy == line_last_y ? 9'd0 : vy + 9'd1;
                end else begin
                    hx <= hx + 9'd1;
                end
            end
        end
    end
    // The counters of the next T state, before its tick_p updates them.
    wire frame_last = t == frame_t_last;
    wire line_last = hx == line_t_last;
    wire [8:0] hx_next = frame_last ? hx0 : line_last ? 9'd0 : hx + 9'd1;
    wire [8:0] vy_next = frame_last ? vy0 :
                         !line_last ? vy : vy == line_last_y ? 9'd0 : vy + 9'd1;
    // The CPU samples INT at the ce_p that starts an instruction's last T
    // state, when t still names the slot before it. Asserting INT two slots
    // early accepts it exactly at instruction boundaries 0..INT's length less 1, as
    // the hardware does and Fuse models.
    assign int_n = !(t >= frame_t_last - 17'd1 || t < int_end);

    // ----------------------------------------------------------- contention
    // A stretch is decided when the CPU first asks in a slot, from the slot's
    // place in the pattern, and then lasts its whole length even past the
    // end of the window (the +2A's last group), as Fuse charges it.
    wire paper_line = vy < 9'd192;
    wire [8:0] sinclair_x = hx - 9'd31;
    wire [8:0] amstrad_x = hx - 9'd28;
    reg [2:0] delay_now;
    always @* begin
        delay_now = 3'd0;
        if (contention == 2'd1 && paper_line && hx >= 9'd31 && hx < 9'd159)
            delay_now = sinclair_x[2:0] < 3'd6 ? 3'd6 - sinclair_x[2:0] : 3'd0;
        else if (contention == 2'd2 && paper_line && hx >= 9'd28 && hx < 9'd156)
            delay_now = 3'd1 - amstrad_x[2:0];  // 1, 0, 7, 6, 5, 4, 3, 2 modulo 8
    end
    // The CPU's presented cycle and the slot position are stable from ce_p to
    // the middle of the T state, so both are registered a clock ahead of
    // tick_n; ce_n then depends only on registers.
    reg request_q = 1'b0;
    reg [2:0] delay_q = 3'd0;
    always @(posedge clk) begin
        request_q <= contend_request;
        delay_q <= delay_now;
    end
    reg [2:0] stall = 3'd0;
    wire start_hold = stall == 3'd0 && request_q && delay_q != 3'd0;
    wire hold_now = stall != 3'd0 || start_hold;
    reg held = 1'b0;
    always @(posedge clk) begin
        if (reset) begin
            held <= 1'b0;
            stall <= 3'd0;
        end else if (tick_n) begin
            held <= hold_now;
            if (stall != 3'd0) stall <= stall - 3'd1;
            else if (start_hold) stall <= delay_q - 3'd1;
        end
    end
    assign cpu_ce_p = tick_p && !held;
    assign cpu_ce_n = tick_n && !hold_now;

    // ------------------------------------------------- screen and floating bus
    function [13:0] bitmap_offset(input [7:0] y, input [4:0] column);
        bitmap_offset = {1'b0, y[7:6], y[2:0], y[5:3], column};
    endfunction
    function [13:0] attr_offset(input [7:0] y, input [4:0] column);
        attr_offset = {4'b0110, y[7:3], column};
    endfunction

    // Floating bus position of the T state after next: d is its T state
    // relative to the paper start.
    wire line_last_next = hx_next == line_t_last;
    wire frame_last_next = t == frame_t_last - 17'd1;
    wire [8:0] hx_after = frame_last_next ? hx0 : line_last_next ? 9'd0 : hx_next + 9'd1;
    wire [8:0] vy_after = frame_last_next ? vy0 : !line_last_next ? vy_next :
                          vy_next == line_last_y ? 9'd0 : vy_next + 9'd1;
    wire [8:0] d = hx_after - 9'd32;
    wire [8:0] d_late = hx_after - 9'd33;   // Amstrad: one T state later
    wire in_paper_t = vy_after < 9'd192 && hx_after >= 9'd32 && hx_after < 9'd160;
    wire [2:0] float_phase = float_amstrad ? d_late[2:0] :
                             float_pentagon ? d[2:0] + 3'd4 : d[2:0];
    wire float_live = in_paper_t && float_phase >= 3'd2 && float_phase <= 3'd5;
    wire [4:0] float_column = {d[6:3], 1'b0} + {4'd0, float_phase >= 3'd4};
    wire float_attr = float_phase[0];

    // A chunk's bitmap and attribute are read at the start of the T state
    // two after the chunk begins (hx = 34 + 4c), so a write whose T1 began in
    // the chunk's first T state is seen and a later one is not. 128K-class
    // models read both screens then; the bank is chosen when the chunk ends,
    // so an OUT to $7FFD with T2 up to its last T state switches it.
    // Screen port schedule, one address per clock from tick_p, each read
    // landing a clock later: the floating-bus byte of the T state after this
    // one, then the bitmap and the attribute. A CPU write lands two clocks
    // after its T2's ce_n: clock 9 of that T state, or in turbo the end of
    // the next T state's tick_p clock. So the reads, at the ends of clocks 1
    // to 3, see memory as of the T state's start at either speed. The
    // floating byte is read a T state early, which no IN can tell: a write or
    // OUT is at least three T states before the IN samples the bus.
    wire [8:0] fetch_x = hx - 9'd34;
    wire fetch_now = vy < 9'd192 && hx >= 9'd34 && hx < 9'd162 && fetch_x[1:0] == 2'd0;
    localparam [1:0] R_NONE = 2'd0, R_BITMAP = 2'd1, R_ATTR = 2'd2, R_FLOAT = 2'd3;
    reg [1:0] issued_d1 = R_NONE, issued_d2 = R_NONE, issued_d3 = R_NONE;
    reg float7_d1 = 1'b0, float7_d2 = 1'b0, float7_d3 = 1'b0;
    reg tick_p_d = 1'b0;
    reg attr_due = 1'b0;
    reg [13:0] attr_addr = 14'd0;
    reg [7:0] bitmap5 = 8'd0, attr5 = 8'd0, bitmap7 = 8'd0, attr7 = 8'd0;
    reg [7:0] float_next = 8'hff;

    always @(posedge clk) begin
        tick_p_d <= tick_p;
        issued_d1 <= R_NONE;
        issued_d2 <= issued_d1;
        issued_d3 <= issued_d2;
        float7_d2 <= float7_d1;
        float7_d3 <= float7_d2;
        if (reset) begin
            attr_due <= 1'b0;
            floating <= 8'hff;
            float_next <= 8'hff;
        end else begin
            if (tick_p) begin
                // hx/vy still name the last T state until this edge.
                floating <= float_next;
                if (float_live) begin
                    screen_addr <= float_attr ? attr_offset(vy_after[7:0], float_column)
                                              : bitmap_offset(vy_after[7:0], float_column);
                    issued_d1 <= R_FLOAT;
                    float7_d1 <= shadow && screen7;
                end else float_next <= 8'hff;
            end else if (tick_p_d) begin
                attr_due <= fetch_now;
                attr_addr <= attr_offset(vy[7:0], fetch_x[6:2]);
                if (fetch_now) begin
                    screen_addr <= bitmap_offset(vy[7:0], fetch_x[6:2]);
                    issued_d1 <= R_BITMAP;
                end
            end else if (since_p == 4'd2 && attr_due) begin
                screen_addr <= attr_addr;
                issued_d1 <= R_ATTR;
            end
            // The address register, block read and output register take three
            // clocks; capture on the fourth edge.
            case (issued_d3)
                R_BITMAP: begin bitmap5 <= screen5_data; bitmap7 <= screen7_data; end
                R_ATTR: begin attr5 <= screen5_data; attr7 <= screen7_data; end
                R_FLOAT: float_next <= float_amstrad ? ((float7_d3 ? screen7_data : screen5_data) | 8'h01)
                                                     : (float7_d3 ? screen7_data : screen5_data);
                default: ;
            endcase
        end
    end

    // --------------------------------------------------------------- picture
    // Chunk k (0..39) of a visible line ends at hx = 20 + 4k; paper chunks are
    // k = 4..35. The border colour is the value before this tick_p.
    wire visible_line = vy < 9'd216 || vy >= top_y;
    wire [8:0] chunk_x = hx - 9'd20;
    wire chunk_end = visible_line && hx >= 9'd20 && hx <= 9'd176 && chunk_x[1:0] == 2'd0;
    wire [5:0] chunk = chunk_x[7:2];
    wire paper_chunk = paper_line && chunk >= 6'd4 && chunk < 6'd36;
    wire [7:0] row = vy >= top_y ? 8'(vy - top_y) : 8'(vy + 9'd24);
    reg [2:0] border_q = 3'd7;
    reg screen7_q = 1'b0;

    function [15:0] paper_word(input [7:0] bits, input [7:0] attr, input flash_on);
        reg swap;
        begin
            swap = attr[7] && flash_on;
            paper_word = {bits, attr[6], swap ? attr[5:3] : attr[2:0],
                          attr[6], swap ? attr[2:0] : attr[5:3]};
        end
    endfunction

    always @(posedge clk) begin
        pixel_we <= 1'b0;
        frame_done <= 1'b0;
        // The border register is sampled with the T-state edge.
        if (tick_p) begin
            border_q <= border;
            screen7_q <= shadow && screen7;
        end
        if (tick_p_d && chunk_end) begin
            pixel_we <= 1'b1;
            pixel_row <= row;
            pixel_chunk <= chunk;
            pixel_data <= paper_chunk ? paper_word(screen7_q ? bitmap7 : bitmap5,
                                                   screen7_q ? attr7 : attr5, flash)
                                      : {8'h00, 4'h0, 1'b0, border_q};
            frame_done <= row == 8'd239 && chunk == 6'd39;
        end
    end
endmodule
