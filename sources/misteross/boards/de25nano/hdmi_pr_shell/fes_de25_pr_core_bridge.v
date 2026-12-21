// SPDX-License-Identifier: GPL-2.0-or-later
// Static PR-boundary bridge combining:
//   - computer Avalon-MM slave (0x10300): registered GP mailbox (gpo / gpi)
//   - win_ctrl Avalon-MM slave (0x10400): fes.fabric.de25-hps-window 1.0 (0x44325748)
//   - win Avalon-MM master (128-bit -> F2SDRAM) with registered freeze isolation
// Every wire crossing to/from the dynamic PR slot (slot_inst) is flop-registered.
module fes_de25_pr_core_bridge #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input  wire         clk,
    input  wire         reset_n,

    // Avalon-MM slave: GP mailbox + audio FIFOs (16 x 32-bit words, offset 0x00..0x3C)
    input  wire [5:0]   computer_address,
    input  wire         computer_read,
    input  wire         computer_write,
    input  wire [3:0]   computer_byteenable,
    input  wire [31:0]  computer_writedata,
    output wire [31:0]  computer_readdata,
    output reg          computer_readdatavalid = 1'b0,
    output reg          computer_writeresponsevalid = 1'b0,
    output reg  [1:0]   computer_response = 2'b00,
    output wire         computer_waitrequest,

    // Avalon-MM slave: 256 MiB DDR window control (16 x 32-bit words, offset 0x00..0x3C)
    input  wire [5:0]   win_ctrl_address,
    input  wire         win_ctrl_read,
    input  wire         win_ctrl_write,
    input  wire [3:0]   win_ctrl_byteenable,
    input  wire [31:0]  win_ctrl_writedata,
    output reg  [31:0]  win_ctrl_readdata = 32'd0,
    output reg          win_ctrl_readdatavalid = 1'b0,
    output reg          win_ctrl_writeresponsevalid = 1'b0,
    output reg  [1:0]   win_ctrl_response = 2'b00,
    output wire         win_ctrl_waitrequest,

    // Avalon-MM master -> F2SDRAM adapter
    output wire [31:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    input  wire [1:0]   win_response,

    // Static PR freeze signal from fes_pr_control diagnostic conduit
    input  wire         pr_frozen,

    // Flop-isolated dynamic PR slot conduit (100 MHz clock domain)
    (* preserve, dont_merge, noprune *) output reg  [31:0]  slot_gpo = 32'd0,
    input  wire [31:0]  slot_gpi,
    input  wire [27:0]  slot_win_address,
    input  wire [7:0]   slot_win_burstcount,
    input  wire         slot_win_read,
    input  wire         slot_win_write,
    input  wire [127:0] slot_win_writedata,
    input  wire [15:0]  slot_win_byteenable,
    (* preserve, dont_merge, noprune *) output reg          slot_win_waitrequest = 1'b1,
    (* preserve, dont_merge, noprune *) output reg  [127:0] slot_win_readdata = 128'd0,
    (* preserve, dont_merge, noprune *) output reg          slot_win_readdatavalid = 1'b0,
    (* preserve, dont_merge, noprune *) output reg          slot_win_writeresponsevalid = 1'b0,
    (* preserve, dont_merge, noprune *) output reg          slot_grant_valid = 1'b0,

    // Single-clock 48 kHz stereo PCM MENU UI sound FIFO (100 MHz clk domain),
    // paced by synchronized rising edges of the I2S serializer's LRCLK.
    input  wire         menu_audio_pop,
    output wire [15:0]  menu_audio_left,
    output wire [15:0]  menu_audio_right,
    output wire         menu_audio_active,

    // Single-clock 48 kHz stereo PCM audio capture FIFO input (100 MHz clk domain),
    // sampled on menu_audio_pop and read via computer offsets 0x28/0x2c.
    input  wire [15:0]  audio_cap_left,
    input  wire [15:0]  audio_cap_right
);
    assign computer_waitrequest = 1'b0;
    assign win_ctrl_waitrequest = 1'b0;

    wire [11:0] menu_audio_level;
    wire        menu_audio_full;
    wire        menu_audio_empty;
    wire        menu_audio_clear = (computer_write && computer_address[5:2] == 4'h2 && computer_writedata[0]) ||
                                   (pr_frozen_q && !pr_frozen);
    wire        menu_audio_push  = computer_write && computer_address[5:2] == 4'h3;

    fes_menu_audio_fifo #(
        .DEPTH(2048),
        .SAMPLE_INC(3),
        .SAMPLE_MOD(6250),
        .USE_EXT_POP(1'b1)
    ) menu_audio_fifo (
        .clk(clk),
        .rst(!reset_n),
        .clear(menu_audio_clear),
        .ext_pop(menu_audio_pop),
        .push_valid(menu_audio_push),
        .push_data(computer_writedata),
        .left_sample(menu_audio_left),
        .right_sample(menu_audio_right),
        .level(menu_audio_level),
        .full(menu_audio_full),
        .empty(menu_audio_empty),
        .active(menu_audio_active)
    );

    wire [31:0] audio_cap_pop_data;
    wire [11:0] audio_cap_level;
    wire        audio_cap_full;
    wire        audio_cap_empty;
    wire        audio_cap_overflow;
    wire        audio_cap_clear = (computer_write && computer_address[5:2] == 4'ha && computer_writedata[0]) ||
                                  (pr_frozen_q && !pr_frozen);
    wire        audio_cap_pop   = computer_read && computer_address[5:2] == 4'hb;

    fes_audio_capture_fifo #(
        .DEPTH(2048)
    ) audio_capture_fifo (
        .clk(clk),
        .rst(!reset_n),
        .clear(audio_cap_clear),
        .push_tick(menu_audio_pop),
        .left_sample(audio_cap_left),
        .right_sample(audio_cap_right),
        .pop_valid(audio_cap_pop),
        .pop_data(audio_cap_pop_data),
        .level(audio_cap_level),
        .full(audio_cap_full),
        .empty(audio_cap_empty),
        .overflow(audio_cap_overflow)
    );

    reg [31:0] computer_readdata_reg = 32'd0;
    reg        audio_cap_rd_d1 = 1'b0;
    assign computer_readdata = audio_cap_rd_d1 ? audio_cap_pop_data : computer_readdata_reg;

    localparam [31:0] WIN_IDENTITY  = 32'h44325748;
    localparam [31:0] WIN_VERSION   = 32'h00010000;
    localparam [31:0] WIN_SPAN      = 32'h10000000;
    localparam [31:0] WIN_ALIGN     = 32'h00001000;
    localparam [31:0] WIN_CMD_GRANT = 32'h00000001;
    localparam [31:0] WIN_CMD_CLEAR = 32'h00000002;

    wire unused_signals = ^{computer_address[1:0], win_ctrl_address[1:0], computer_byteenable,
                            win_response, slot_win_address[3:0]};

    // Control registers
    reg [31:0] reg_gpo = 32'd0;
    reg [31:0] reg_gpi_latched = 32'd0;
    reg [31:0] base_lo = 32'd0;
    reg [31:0] base_hi = 32'd0;
    reg [31:0] span_reg = 32'd0;
    reg [31:0] gen_lo = 32'd0;
    reg [31:0] gen_hi = 32'd0;
    reg        grant_valid = 1'b0;
    reg        fault_command = 1'b0;
    reg        fault_no_grant = 1'b0;
    reg        fault_outside = 1'b0;

    (* preserve, dont_merge, noprune *) reg pr_frozen_q = 1'b1;
    (* preserve, dont_merge, noprune *) reg [31:0] slot_gpi_q = 32'd0;

    // 4-entry registered ingress FIFO on PR slot Avalon-MM master commands
    reg [23:0]  in_addr_q   [0:3];
    reg [7:0]   in_burst_q  [0:3];
    reg         in_read_q   [0:3];
    reg         in_write_q  [0:3];
    reg [127:0] in_wdata_q  [0:3];
    reg [15:0]  in_byteen_q [0:3];
    reg [1:0]   in_wr_ptr = 2'd0;
    reg [1:0]   in_rd_ptr = 2'd0;
    reg [2:0]   in_count  = 3'd0;

    // 1-deep skid/output register toward F2SDRAM (byte-addressed 32-bit rebased)
    reg        cmd_valid_q = 1'b0;
    reg [31:0] cmd_addr_q = 32'd0;
    reg [7:0]  cmd_burst_q = 8'd1;
    reg        cmd_read_q = 1'b0;
    reg        cmd_write_q = 1'b0;
    reg [127:0] cmd_wdata_q = 128'd0;
    reg [15:0] cmd_byteen_q = 16'd0;

    reg [15:0] outstanding_reads = 16'd0;
    reg [15:0] outstanding_writes = 16'd0;
    reg [7:0]  write_beats_left = 8'd0;

    wire win_held = pr_frozen_q;
    wire window_idle = (in_count == 3'd0) && !cmd_valid_q && (write_beats_left == 8'd0) &&
                       (outstanding_reads == 16'd0) && (outstanding_writes == 16'd0);
    wire [32:0] grant_end = {1'b0, base_lo} + {1'b0, WIN_SPAN};
    wire win_acceptable = (span_reg == WIN_SPAN) && ((base_lo & (WIN_ALIGN - 32'd1)) == 32'd0) &&
                          (base_hi == 32'd0) && (grant_end <= 33'h1_0000_0000) &&
                          ((gen_lo | gen_hi) != 32'd0);
    wire win_fault_any = fault_command || fault_no_grant || fault_outside;
    wire [31:0] win_status_word = {28'd0, win_fault_any, win_held, window_idle, grant_valid};
    wire [31:0] win_fault_word = {21'd0, fault_command, fault_outside, fault_no_grant, 5'd0,
                                  (fault_no_grant || fault_outside) ? 3'd1 : 3'd0};

    wire         head_valid     = (in_count != 3'd0);
    wire [23:0]  head_addr      = in_addr_q[in_rd_ptr];
    wire [7:0]   head_burst     = in_burst_q[in_rd_ptr];
    wire         head_read      = in_read_q[in_rd_ptr];
    wire         head_write     = in_write_q[in_rd_ptr];
    wire [127:0] head_wdata     = in_wdata_q[in_rd_ptr];
    wire [15:0]  head_byteen    = in_byteen_q[in_rd_ptr];
    wire [7:0]   head_eff_burst = (head_burst == 8'd0) ? 8'd1 : head_burst;
    wire [28:0]  head_burst_end = {1'b0, head_addr, 4'd0} + {17'd0, head_eff_burst, 4'd0};
    wire         head_in_span   = (head_burst_end <= 29'h1000_0000);

    // Block new slot requests when frozen, ungranted, or faulted
    wire slot_blocked = pr_frozen_q || !grant_valid || fault_outside || fault_no_grant;

    assign win_address    = cmd_addr_q;
    assign win_burstcount = cmd_burst_q;
    assign win_read       = cmd_valid_q && cmd_read_q;
    assign win_write      = cmd_valid_q && cmd_write_q;
    assign win_writedata  = cmd_wdata_q;
    assign win_byteenable = cmd_byteen_q;

    wire cmd_slot_ready = !cmd_valid_q || !win_waitrequest;
    wire cmd_accepted   = cmd_valid_q && !win_waitrequest;
    wire [7:0] next_write_beats_left = (cmd_accepted && cmd_write_q) ?
        ((write_beats_left == 8'd0) ? (cmd_burst_q - 8'd1) : (write_beats_left - 8'd1)) :
        write_beats_left;
    wire head_new_cmd  = head_read || (head_write && (next_write_beats_left == 8'd0));
    wire head_outside  = cmd_slot_ready && !slot_blocked && head_valid && head_new_cmd && !head_in_span;
    wire in_push       = !slot_win_waitrequest && !slot_blocked && (slot_win_read ^ slot_win_write);
    wire in_pop        = cmd_slot_ready && !slot_blocked && head_valid && !head_outside;
    wire flush_in_fifo = pr_frozen_q || fault_outside || fault_no_grant || head_outside;
    wire [15:0] read_inc  = (cmd_accepted && cmd_read_q) ? {8'd0, cmd_burst_q} : 16'd0;
    wire [15:0] read_dec  = win_readdatavalid ? 16'd1 : 16'd0;
    wire        first_write_beat = cmd_accepted && cmd_write_q && (write_beats_left == 8'd0);
    wire [15:0] write_inc = first_write_beat ? 16'd1 : 16'd0;
    wire [15:0] write_dec = win_writeresponsevalid ? 16'd1 : 16'd0;

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            pr_frozen_q                <= 1'b1;
            reg_gpo                    <= 32'd0;
            reg_gpi_latched            <= 32'd0;
            slot_gpo                   <= 32'd0;
            slot_gpi_q                 <= 32'd0;
            base_lo                    <= 32'd0;
            base_hi                    <= 32'd0;
            span_reg                   <= 32'd0;
            gen_lo                     <= 32'd0;
            gen_hi                     <= 32'd0;
            grant_valid                <= 1'b0;
            fault_command              <= 1'b0;
            fault_no_grant             <= 1'b0;
            fault_outside              <= 1'b0;
            cmd_valid_q                <= 1'b0;
            cmd_addr_q                 <= 32'd0;
            cmd_burst_q                <= 8'd1;
            cmd_read_q                 <= 1'b0;
            cmd_write_q                <= 1'b0;
            cmd_wdata_q                <= 128'd0;
            cmd_byteen_q               <= 16'd0;
            slot_win_waitrequest       <= 1'b1;
            in_wr_ptr                  <= 2'd0;
            in_rd_ptr                  <= 2'd0;
            in_count                   <= 3'd0;
            outstanding_reads          <= 16'd0;
            outstanding_writes         <= 16'd0;
            write_beats_left           <= 8'd0;
            slot_win_readdata          <= 128'd0;
            slot_win_readdatavalid     <= 1'b0;
            slot_win_writeresponsevalid<= 1'b0;
            slot_grant_valid           <= 1'b0;
            computer_readdata_reg      <= 32'd0;
            audio_cap_rd_d1            <= 1'b0;
            computer_readdatavalid     <= 1'b0;
            computer_writeresponsevalid<= 1'b0;
            computer_response          <= 2'b00;
            win_ctrl_readdata          <= 32'd0;
            win_ctrl_readdatavalid     <= 1'b0;
            win_ctrl_writeresponsevalid<= 1'b0;
            win_ctrl_response          <= 2'b00;
        end else begin
            pr_frozen_q <= pr_frozen;
            slot_gpi_q  <= slot_gpi;
            slot_gpo    <= pr_frozen_q ? 32'd0 : reg_gpo;
            if (!pr_frozen_q) begin
                reg_gpi_latched <= slot_gpi_q;
            end else begin
                reg_gpi_latched <= 32'd0;
            end

            // Upstream F2SDRAM -> slot registers (masked cleanly when frozen)
            slot_win_readdata           <= pr_frozen_q ? 128'd0 : win_readdata;
            slot_win_readdatavalid      <= !pr_frozen_q && win_readdatavalid;
            slot_win_writeresponsevalid <= !pr_frozen_q && win_writeresponsevalid;
            slot_grant_valid            <= !pr_frozen_q && grant_valid;

            // Registered PR-slot ingress FIFO and flop-registered waitrequest
            slot_win_waitrequest <= pr_frozen || pr_frozen_q || !grant_valid || fault_outside ||
                                    head_outside || fault_no_grant || (in_count >= 3'd2);
            if (flush_in_fifo) begin
                in_wr_ptr <= 2'd0;
                in_rd_ptr <= 2'd0;
                in_count  <= 3'd0;
            end else begin
                if (in_push) begin
                    in_addr_q[in_wr_ptr]   <= slot_win_address[27:4];
                    in_burst_q[in_wr_ptr]  <= slot_win_burstcount;
                    in_read_q[in_wr_ptr]   <= slot_win_read;
                    in_write_q[in_wr_ptr]  <= slot_win_write;
                    in_wdata_q[in_wr_ptr]  <= slot_win_writedata;
                    in_byteen_q[in_wr_ptr] <= slot_win_byteenable;
                    in_wr_ptr              <= in_wr_ptr + 2'd1;
                end
                if (in_pop) begin
                    in_rd_ptr <= in_rd_ptr + 2'd1;
                end
                case ({in_push, in_pop})
                    2'b10:   in_count <= in_count + 3'd1;
                    2'b01:   in_count <= in_count - 3'd1;
                    default: in_count <= in_count;
                endcase
            end

            // Skid buffer toward F2SDRAM (with burst-safe dummy write padding on freeze)
            if (cmd_slot_ready) begin
                if ((pr_frozen_q || fault_outside || fault_no_grant || head_outside) &&
                    (next_write_beats_left != 8'd0)) begin
                    cmd_valid_q  <= 1'b1;
                    cmd_read_q   <= 1'b0;
                    cmd_write_q  <= 1'b1;
                    cmd_wdata_q  <= 128'd0;
                    cmd_byteen_q <= 16'h0000;
                end else if (in_pop) begin
                    cmd_valid_q  <= 1'b1;
                    cmd_addr_q   <= {base_lo[31:12] + {4'd0, head_addr[23:8]},
                                     head_addr[7:0], 4'd0};
                    cmd_burst_q  <= head_eff_burst;
                    cmd_read_q   <= head_read;
                    cmd_write_q  <= head_write;
                    cmd_wdata_q  <= head_wdata;
                    cmd_byteen_q <= head_byteen;
                end else begin
                    cmd_valid_q <= 1'b0;
                end
            end

            // Outstanding burst counters
            outstanding_reads  <= outstanding_reads + read_inc - read_dec;
            outstanding_writes <= outstanding_writes + write_inc - write_dec;
            write_beats_left   <= next_write_beats_left;

            // Flag illegal slot DDR attempts (ungranted or burst exceeding 256 MiB span; never forwards to F2SDRAM)
            if (!pr_frozen_q && !grant_valid && (slot_win_read || slot_win_write)) begin
                fault_no_grant <= 1'b1;
            end
            if (head_outside) begin
                fault_outside <= 1'b1;
            end

            // computer Avalon-MM slave
            computer_readdatavalid      <= computer_read;
            computer_writeresponsevalid <= computer_write;
            computer_response           <= 2'b00;
            audio_cap_rd_d1             <= audio_cap_pop;
            if (computer_write && computer_address[5:2] == 4'h0) begin
                reg_gpo <= computer_writedata;
            end
            if (computer_read) begin
                case (computer_address[5:2])
                    4'h0: computer_readdata_reg <= reg_gpo;
                    4'h1: computer_readdata_reg <= reg_gpi_latched;
                    4'h2: computer_readdata_reg <= {29'd0, window_idle, grant_valid, !pr_frozen_q};
                    4'h3: computer_readdata_reg <= {16'h4d41, 2'd0, menu_audio_full, menu_audio_empty, menu_audio_level};
                    4'h4: computer_readdata_reg <= BUILD_ID[127:96];
                    4'h5: computer_readdata_reg <= BUILD_ID[95:64];
                    4'h6: computer_readdata_reg <= BUILD_ID[63:32];
                    4'h7: computer_readdata_reg <= BUILD_ID[31:0];
                    4'ha: computer_readdata_reg <= {16'h4143, 1'b0, audio_cap_overflow, audio_cap_full, audio_cap_empty, audio_cap_level};
                    default: computer_readdata_reg <= 32'd0;
                endcase
            end

            // win_ctrl Avalon-MM slave (fes.fabric.de25-hps-window 1.0, 0x44325748)
            win_ctrl_readdatavalid      <= win_ctrl_read;
            win_ctrl_writeresponsevalid <= win_ctrl_write;
            win_ctrl_response           <= 2'b00;
            if (win_ctrl_write) begin
                if (win_ctrl_byteenable != 4'b1111) begin
                    win_ctrl_response <= 2'b10;
                end else case (win_ctrl_address)
                    6'h0c: begin
                        if (win_ctrl_writedata == WIN_CMD_GRANT && !grant_valid && win_held &&
                            window_idle && win_acceptable && !win_fault_any) begin
                            grant_valid <= 1'b1;
                        end else if (win_ctrl_writedata == WIN_CMD_CLEAR && win_held && window_idle) begin
                            grant_valid    <= 1'b0;
                            fault_command  <= 1'b0;
                            fault_no_grant <= 1'b0;
                            fault_outside  <= 1'b0;
                        end else begin
                            win_ctrl_response <= 2'b10;
                            fault_command     <= 1'b1;
                        end
                    end
                    6'h10: if (grant_valid) win_ctrl_response <= 2'b10; else base_lo <= win_ctrl_writedata;
                    6'h14: if (grant_valid) win_ctrl_response <= 2'b10; else base_hi <= win_ctrl_writedata;
                    6'h18: if (grant_valid) win_ctrl_response <= 2'b10; else span_reg <= win_ctrl_writedata;
                    6'h1c: if (grant_valid) win_ctrl_response <= 2'b10; else gen_lo <= win_ctrl_writedata;
                    6'h20: if (grant_valid) win_ctrl_response <= 2'b10; else gen_hi <= win_ctrl_writedata;
                    default: win_ctrl_response <= 2'b10;
                endcase
            end
            if (win_ctrl_read) begin
                case (win_ctrl_address)
                    6'h00: win_ctrl_readdata <= WIN_IDENTITY;
                    6'h04: win_ctrl_readdata <= WIN_VERSION;
                    6'h08: win_ctrl_readdata <= win_status_word;
                    6'h10: win_ctrl_readdata <= base_lo;
                    6'h14: win_ctrl_readdata <= base_hi;
                    6'h18: win_ctrl_readdata <= span_reg;
                    6'h1c: win_ctrl_readdata <= gen_lo;
                    6'h20: win_ctrl_readdata <= gen_hi;
                    6'h24: win_ctrl_readdata <= win_fault_word;
                    default: win_ctrl_readdata <= 32'd0;
                endcase
            end
        end
    end
endmodule
