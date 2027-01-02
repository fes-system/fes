// SPDX-License-Identifier: GPL-2.0-or-later
`include "generated/fes_de25_coherent_arena.vh"
// fes.fabric.de25-coherent-arena 1.0 control block, in the board's peripheral
// clock (clk_sys): the OS owner publishes the Normal-WB Inner-Shareable
// coherent arena grant here while the core is held and drained.
//
// Byte-addressed 64-byte Avalon-MM control slave (LWH2F offset 0x10800):
//   0x00 ID              ("D2CA", 0x44324341, RO)
//   0x04 VERSION         (0x00010000, RO)
//   0x08 STATUS          (bit 0=Granted, 1=Drained, 2=Held, 3=Fault, RO)
//   0x0c COMMAND         (1=Grant, 2=Clear, WO)
//   0x10 GRANT_LO        (RO while Granted)
//   0x14 GRANT_HI        (must be 0; RO while Granted)
//   0x18 GRANT_SPAN      (power-of-two in 256 KiB..2 MiB; RO while Granted)
//   0x1c GENERATION_LO   (nonzero 64-bit generation; RO while Granted)
//   0x20 GENERATION_HI   (RO while Granted)
//   0x24 FAULT           (0x100=NoGrant, 0x200=Outside, 0x400=Command, 0x800=Response, RO)
//   0x28 DOORBELL_COUNT  (completed coherent doorbell writes, RO)
module fes_de25_coherent_arena_control (
    input  wire        clk_sys,
    input  wire        reset_n,
    input  wire [5:0]  address,
    input  wire        read,
    input  wire        write,
    input  wire [3:0]  byteenable,
    input  wire [31:0] writedata,
    output reg  [31:0] readdata,
    output reg         readdatavalid,
    output reg         writeresponsevalid,
    output reg  [1:0]  response,
    output wire        waitrequest,
    // Core clock domain side.
    input  wire        core_clk,
    input  wire        core_reset_n,
    output wire        grant_valid,
    output wire [31:0] grant_base,
    output wire [31:0] grant_span,
    output wire        fault_clear,
    input  wire        core_drained,
    input  wire        core_held,
    input  wire        fault_no_grant,
    input  wire        fault_outside,
    input  wire        fault_response,
    input  wire        doorbell_pulse
);
    localparam [31:0] MIN_SPAN = `FES_DE25_COHERENT_ARENA_MIN_SPAN;
    localparam [31:0] MAX_SPAN = `FES_DE25_COHERENT_ARENA_MAX_SPAN;
    assign waitrequest = 1'b0;

    // ---- Core -> clk_sys: levels, one 2-FF synchronizer each
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] drained_sync;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] held_sync;
    (* preserve, dont_merge *) reg drained_source;
    (* preserve, dont_merge *) reg held_source;
    (* preserve, dont_merge *) reg db_toggle_core;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] db_toggle_sync;
    reg db_toggle_seen;
    reg [31:0] doorbell_count;

    always @(posedge core_clk or negedge core_reset_n) begin
        if (!core_reset_n) begin
            drained_source <= 1'b0;
            held_source    <= 1'b0;
            db_toggle_core <= 1'b0;
        end else begin
            drained_source <= core_drained;
            held_source    <= core_held;
            if (doorbell_pulse) begin
                db_toggle_core <= ~db_toggle_core;
            end
        end
    end

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            drained_sync   <= 2'b00;
            held_sync      <= 2'b00;
            db_toggle_sync <= 2'b00;
            db_toggle_seen <= 1'b0;
            doorbell_count <= 32'd0;
        end else begin
            drained_sync   <= {drained_sync[0], drained_source};
            held_sync      <= {held_sync[0], held_source};
            db_toggle_sync <= {db_toggle_sync[0], db_toggle_core};
            db_toggle_seen <= db_toggle_sync[1];
            if (db_toggle_sync[1] != db_toggle_seen) begin
                doorbell_count <= doorbell_count + 32'd1;
            end
        end
    end
    wire drained = drained_sync[1];
    wire held    = held_sync[1];

    // ---- Core -> clk_sys: sticky fault bundle via req/ack handshake
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] fault_req_sync;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] fault_ack_sync;
    (* preserve, dont_merge *) reg [2:0] fault_hold;
    (* preserve, dont_merge *) reg [2:0] fault_launch;
    (* preserve, dont_merge *) reg       fault_req;
    reg fault_req_pre;
    reg fault_req_seen;
    reg fault_ack;
    reg [2:0] core_fault;
    wire [2:0] fault_live = {fault_response, fault_outside, fault_no_grant};

    always @(posedge core_clk or negedge core_reset_n) begin
        if (!core_reset_n) begin
            fault_ack_sync <= 2'b00;
            fault_hold     <= 3'd0;
            fault_launch   <= 3'd0;
            fault_req_pre  <= 1'b0;
            fault_req      <= 1'b0;
        end else begin
            fault_ack_sync <= {fault_ack_sync[0], fault_ack};
            if (fault_ack_sync[1] == fault_req_pre && fault_live != fault_hold) begin
                fault_hold    <= fault_live;
                fault_req_pre <= ~fault_req_pre;
            end
            fault_launch <= fault_hold;
            fault_req    <= fault_req_pre;
        end
    end

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            fault_req_sync <= 2'b00;
            fault_req_seen <= 1'b0;
            fault_ack      <= 1'b0;
            core_fault     <= 3'd0;
        end else begin
            fault_req_sync <= {fault_req_sync[0], fault_req};
            fault_req_seen <= fault_req_sync[1];
            fault_ack      <= fault_req_seen;
            if (fault_req_sync[1] != fault_req_seen) begin
                core_fault <= fault_launch;
            end
        end
    end

    // ---- Registers & validation
    reg        granted;
    reg        command_fault;
    reg        clear_toggle;
    reg [31:0] base_lo;
    reg [31:0] base_hi;
    reg [31:0] span;
    reg [31:0] gen_lo;
    reg [31:0] gen_hi;

    wire span_pow2_ok = (span == MIN_SPAN) || (span == 32'h00080000) ||
                        (span == 32'h00100000) || (span == MAX_SPAN);
    wire [32:0] grant_end = {1'b0, base_lo} + {1'b0, span};
    wire base_aligned = (base_lo & (span - 32'd1)) == 32'd0;
    wire acceptable = span_pow2_ok && base_aligned && (base_hi == 32'd0) &&
                      (grant_end <= 33'h1_0000_0000) && ((gen_lo | gen_hi) != 32'd0);
    wire any_fault = command_fault || (core_fault != 3'd0);
    wire [31:0] status = {28'd0, any_fault, held, drained, granted};
    wire [31:0] fault_word = {
        20'd0,
        core_fault[2],  // FaultResponse (0x800)
        command_fault,  // FaultCommand  (0x400)
        core_fault[1],  // FaultOutside  (0x200)
        core_fault[0],  // FaultNoGrant  (0x100)
        8'd0
    };
    wire full = (byteenable == 4'b1111);

    always @(posedge clk_sys or negedge reset_n) begin
        if (!reset_n) begin
            granted            <= 1'b0;
            command_fault      <= 1'b0;
            clear_toggle       <= 1'b0;
            base_lo            <= 32'd0;
            base_hi            <= 32'd0;
            span               <= 32'd0;
            gen_lo             <= 32'd0;
            gen_hi             <= 32'd0;
            readdata           <= 32'd0;
            readdatavalid      <= 1'b0;
            writeresponsevalid <= 1'b0;
            response           <= 2'b00;
        end else begin
            readdatavalid      <= read;
            writeresponsevalid <= write;
            response           <= 2'b00;
            if (read) begin
                case (address)
                    6'h00: readdata <= `FES_DE25_COHERENT_ARENA_IDENTITY;
                    6'h04: readdata <= `FES_DE25_COHERENT_ARENA_VERSION;
                    6'h08: readdata <= status;
                    6'h10: readdata <= base_lo;
                    6'h14: readdata <= base_hi;
                    6'h18: readdata <= span;
                    6'h1c: readdata <= gen_lo;
                    6'h20: readdata <= gen_hi;
                    6'h24: readdata <= fault_word;
                    6'h28: readdata <= doorbell_count;
                    default: readdata <= 32'd0;
                endcase
            end
            if (write) begin
                if (!full) begin
                    response <= 2'b10;
                end else begin
                    case (address)
                        6'h0c: begin
                            if (writedata == `FES_DE25_COHERENT_ARENA_COMMAND_GRANT &&
                                !granted && held && drained && !any_fault && acceptable) begin
                                granted <= 1'b1;
                            end else if (writedata == `FES_DE25_COHERENT_ARENA_COMMAND_CLEAR &&
                                         held && drained) begin
                                granted       <= 1'b0;
                                command_fault <= 1'b0;
                                clear_toggle  <= ~clear_toggle;
                            end else begin
                                response      <= 2'b10;
                                command_fault <= 1'b1;
                            end
                        end
                        6'h10: if (granted) response <= 2'b10; else base_lo <= writedata;
                        6'h14: if (granted) response <= 2'b10; else base_hi <= writedata;
                        6'h18: if (granted) response <= 2'b10; else span    <= writedata;
                        6'h1c: if (granted) response <= 2'b10; else gen_lo  <= writedata;
                        6'h20: if (granted) response <= 2'b10; else gen_hi  <= writedata;
                        default: response <= 2'b10;
                    endcase
                end
            end
        end
    end

    // ---- clk_sys -> core_clk: granted level & held base/span bundle, clear toggle
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] granted_sync;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] clear_sync;
    reg        granted_prev;
    reg        clear_prev;
    reg        grant_valid_r;
    reg [31:0] grant_base_r;
    reg [31:0] grant_span_r;
    reg        fault_clear_r;

    always @(posedge core_clk or negedge core_reset_n) begin
        if (!core_reset_n) begin
            granted_sync  <= 2'b00;
            clear_sync    <= 2'b00;
            granted_prev  <= 1'b0;
            clear_prev    <= 1'b0;
            grant_valid_r <= 1'b0;
            grant_base_r  <= 32'd0;
            grant_span_r  <= 32'd0;
            fault_clear_r <= 1'b0;
        end else begin
            granted_sync  <= {granted_sync[0], granted};
            clear_sync    <= {clear_sync[0], clear_toggle};
            granted_prev  <= granted_sync[1];
            clear_prev    <= clear_sync[1];
            fault_clear_r <= (clear_sync[1] != clear_prev);
            if (!granted_sync[1]) begin
                grant_valid_r <= 1'b0;
            end else if (!granted_prev && granted_sync[1]) begin
                grant_base_r  <= base_lo;
                grant_span_r  <= span;
                grant_valid_r <= 1'b1;
            end
        end
    end

    assign grant_valid = grant_valid_r;
    assign grant_base  = grant_base_r;
    assign grant_span  = grant_span_r;
    assign fault_clear = fault_clear_r;
endmodule
