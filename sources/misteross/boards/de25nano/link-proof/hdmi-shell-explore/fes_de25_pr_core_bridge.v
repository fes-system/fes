// SPDX-License-Identifier: GPL-2.0-or-later
// Static PR-boundary bridge combining:
//   - computer Avalon-MM slave (0x10300): registered GP mailbox (gpo / gpi)
//   - win_ctrl Avalon-MM slave (0x10500): 256 MiB HPS DDR grant control & counters
//   - win Avalon-MM master (128-bit -> F2SDRAM) with registered freeze isolation
// Every wire crossing to/from the dynamic PR slot (slot_inst) is flop-registered.
module fes_de25_pr_core_bridge #(
    parameter [127:0] BUILD_ID = 128'd0
) (
    input  wire         clk,
    input  wire         reset_n,

    // Avalon-MM slave: GP mailbox (8 x 32-bit words, offset 0x00..0x1C)
    input  wire [4:0]   computer_address,
    input  wire         computer_read,
    input  wire         computer_write,
    input  wire [3:0]   computer_byteenable,
    input  wire [31:0]  computer_writedata,
    output reg  [31:0]  computer_readdata = 32'd0,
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
    output wire         slot_win_waitrequest,
    (* preserve, dont_merge, noprune *) output reg  [127:0] slot_win_readdata = 128'd0,
    (* preserve, dont_merge, noprune *) output reg          slot_win_readdatavalid = 1'b0,
    (* preserve, dont_merge, noprune *) output reg          slot_win_writeresponsevalid = 1'b0,
    (* preserve, dont_merge, noprune *) output reg          slot_grant_valid = 1'b0
);
    assign computer_waitrequest = 1'b0;
    assign win_ctrl_waitrequest = 1'b0;

    wire unused_signals = ^{computer_address[1:0], win_ctrl_address[1:0], computer_byteenable, win_ctrl_byteenable, win_response, slot_win_address[3:0]};

    // Control registers
    reg [31:0] reg_gpo = 32'd0;
    reg [31:0] reg_gpi_latched = 32'd0;
    reg [31:0] grant_base = 32'd0;
    reg        grant_valid = 1'b0;
    reg        fault_no_grant = 1'b0;
    reg        fault_unaligned = 1'b0;

    (* preserve, dont_merge, noprune *) reg pr_frozen_q = 1'b1;
    (* preserve, dont_merge, noprune *) reg [31:0] slot_gpi_q = 32'd0;

    // 1-deep skid/output register toward F2SDRAM
    reg        cmd_valid_q = 1'b0;
    reg [27:0] cmd_addr_q = 28'd0;
    reg [7:0]  cmd_burst_q = 8'd1;
    reg        cmd_read_q = 1'b0;
    reg        cmd_write_q = 1'b0;
    reg [127:0] cmd_wdata_q = 128'd0;
    reg [15:0] cmd_byteen_q = 16'd0;

    reg [15:0] outstanding_reads = 16'd0;
    reg [15:0] outstanding_writes = 16'd0;
    reg [7:0]  write_beats_left = 8'd0;

    wire window_idle = !cmd_valid_q && (outstanding_reads == 16'd0) && (outstanding_writes == 16'd0);

    // Block new slot requests when frozen, ungranted, or while output buffer is stalled
    wire slot_blocked = pr_frozen_q || !grant_valid;
    assign slot_win_waitrequest = slot_blocked || (cmd_valid_q && win_waitrequest);

    assign win_address    = {grant_base[31:28], cmd_addr_q};
    assign win_burstcount = cmd_burst_q;
    assign win_read       = cmd_valid_q && cmd_read_q;
    assign win_write      = cmd_valid_q && cmd_write_q;
    assign win_writedata  = cmd_wdata_q;
    assign win_byteenable = cmd_byteen_q;

    wire cmd_accepted = cmd_valid_q && !win_waitrequest;
    wire slot_issuing = !slot_blocked && !(cmd_valid_q && win_waitrequest) && (slot_win_read ^ slot_win_write);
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
            grant_base                 <= 32'd0;
            grant_valid                <= 1'b0;
            fault_no_grant             <= 1'b0;
            fault_unaligned            <= 1'b0;
            cmd_valid_q                <= 1'b0;
            cmd_addr_q                 <= 28'd0;
            cmd_burst_q                <= 8'd1;
            cmd_read_q                 <= 1'b0;
            cmd_write_q                <= 1'b0;
            cmd_wdata_q                <= 128'd0;
            cmd_byteen_q               <= 16'd0;
            outstanding_reads          <= 16'd0;
            outstanding_writes         <= 16'd0;
            write_beats_left           <= 8'd0;
            slot_win_readdata          <= 128'd0;
            slot_win_readdatavalid     <= 1'b0;
            slot_win_writeresponsevalid<= 1'b0;
            slot_grant_valid           <= 1'b0;
            computer_readdata          <= 32'd0;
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

            // Skid buffer toward F2SDRAM
            if (!cmd_valid_q || !win_waitrequest) begin
                if (slot_issuing) begin
                    cmd_valid_q  <= 1'b1;
                    cmd_addr_q   <= {slot_win_address[27:4], 4'd0};
                    cmd_burst_q  <= (slot_win_burstcount == 8'd0) ? 8'd1 : slot_win_burstcount;
                    cmd_read_q   <= slot_win_read;
                    cmd_write_q  <= slot_win_write;
                    cmd_wdata_q  <= slot_win_writedata;
                    cmd_byteen_q <= slot_win_byteenable;
                end else begin
                    cmd_valid_q <= 1'b0;
                end
            end

            // Outstanding burst counters
            outstanding_reads  <= outstanding_reads + read_inc - read_dec;
            outstanding_writes <= outstanding_writes + write_inc - write_dec;
            if (cmd_accepted && cmd_write_q) begin
                if (write_beats_left == 8'd0) begin
                    write_beats_left <= cmd_burst_q - 8'd1;
                end else begin
                    write_beats_left <= write_beats_left - 8'd1;
                end
            end

            // Flag illegal slot DDR attempts while ungranted (never forwards to F2SDRAM)
            if (!pr_frozen_q && !grant_valid && (slot_win_read || slot_win_write)) begin
                fault_no_grant <= 1'b1;
            end

            // computer Avalon-MM slave
            computer_readdatavalid      <= computer_read;
            computer_writeresponsevalid <= computer_write;
            computer_response           <= 2'b00;
            if (computer_write && computer_address[4:2] == 3'd0) begin
                reg_gpo <= computer_writedata;
            end
            if (computer_read) begin
                case (computer_address[4:2])
                    3'd0: computer_readdata <= reg_gpo;
                    3'd1: computer_readdata <= reg_gpi_latched;
                    3'd2: computer_readdata <= {29'd0, window_idle, grant_valid, !pr_frozen_q};
                    3'd4: computer_readdata <= BUILD_ID[127:96];
                    3'd5: computer_readdata <= BUILD_ID[95:64];
                    3'd6: computer_readdata <= BUILD_ID[63:32];
                    3'd7: computer_readdata <= BUILD_ID[31:0];
                    default: computer_readdata <= 32'd0;
                endcase
            end

            // win_ctrl Avalon-MM slave
            win_ctrl_readdatavalid      <= win_ctrl_read;
            win_ctrl_writeresponsevalid <= win_ctrl_write;
            win_ctrl_response           <= 2'b00;
            if (win_ctrl_write) begin
                case (win_ctrl_address[5:2])
                    4'd0: begin
                        if (!grant_valid) grant_base <= win_ctrl_writedata;
                    end
                    4'd1: begin
                        if (win_ctrl_writedata[1]) begin
                            fault_no_grant  <= 1'b0;
                            fault_unaligned <= 1'b0;
                        end
                        if (win_ctrl_writedata[0]) begin
                            if (grant_base[27:0] == 28'd0) begin
                                grant_valid <= 1'b1;
                            end else begin
                                fault_unaligned <= 1'b1;
                                win_ctrl_response <= 2'b10;
                            end
                        end else if (window_idle) begin
                            grant_valid <= 1'b0;
                        end else begin
                            win_ctrl_response <= 2'b10;
                        end
                    end
                    default: ;
                endcase
            end
            if (win_ctrl_read) begin
                case (win_ctrl_address[5:2])
                    4'd0: win_ctrl_readdata <= grant_base;
                    4'd1: win_ctrl_readdata <= {31'd0, grant_valid};
                    4'd2: win_ctrl_readdata <= {26'd0, fault_unaligned, fault_no_grant, unused_signals & 1'b0, window_idle, grant_valid, pr_frozen_q};
                    4'd3: win_ctrl_readdata <= {outstanding_writes, outstanding_reads};
                    4'd4: win_ctrl_readdata <= BUILD_ID[127:96];
                    4'd5: win_ctrl_readdata <= BUILD_ID[95:64];
                    4'd6: win_ctrl_readdata <= BUILD_ID[63:32];
                    4'd7: win_ctrl_readdata <= BUILD_ID[31:0];
                    default: win_ctrl_readdata <= 32'd0;
                endcase
            end
        end
    end
endmodule
