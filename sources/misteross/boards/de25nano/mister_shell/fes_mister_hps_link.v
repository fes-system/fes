// SPDX-License-Identifier: GPL-3.0-or-later
// The HPS half of upstream MiSTer sys_top, on the core's I/O clock: the GP
// word decode, the io_strobe/io_ack handshake, the core magic and the subset
// of sys_top's own user-I/O replies that fes.mister-shell 1.0 answers. The
// bit layout of gp_out, gp_in and HPS_BUS is upstream's, so a fork's own
// hps_io.sv and Main_MiSTer-style host code see the bus they expect.
//
//   gp_out[15:0]  io_din        gp_in[15:0]  io_dout | sys reply
//   gp_out[17]    io_clk        gp_in[16]    io_wide
//   gp_out[18]    io_ss0        gp_in[17]    io_ack
//   gp_out[19]    io_ss1        gp_in[19:18] io_ver (1)
//   gp_out[20]    io_ss2        gp_in[31:20] 0 (no buttons, no HDMI interrupt)
//   gp_out[31]    0: gp_in reads the core magic {24'h5CA623, 8'hA4}
//
// From 1.6 fes_mister_file_burst drives io_din and io_clk in the host's place
// while it strobes a committed bank's words; the host keeps the file target,
// or from 1.11 the user target, selected with its own strobe low meanwhile
// (data_selected).
//
// From 1.12 the OSD target (io_ss1 without io_ss0) takes upstream osd.v's
// command 0x4x, whose bit 0 opens and closes the menu, and OSD_STATUS follows
// it. FES draws no menu here: an arcade core copies its high scores out of game
// RAM when the menu opens.
module fes_mister_hps_link (
    input  wire        clk,            // the core's clk_sys (HPS_BUS[36])
    input  wire [31:0] gp_out,         // whole words from fes_mister_gp_crossing
    output wire [31:0] gp_in,
    // The file burst's handshake (1.6).
    input  wire        file_active,
    input  wire        file_clk,
    input  wire [15:0] file_din,
    output wire        data_selected,
    output wire        io_ack_out,
    // HPS_BUS fields the shell drives.
    output wire [15:0] io_din,
    output wire        io_strobe,
    output wire        io_uio,
    output wire        io_fpga,
    // HPS_BUS fields the core's hps_io drives.
    input  wire [15:0] io_dout,
    input  wire        io_wide,
    input  wire        io_wait,
    output reg         osd_status = 1'b0,
    // Output-raster vertical sync (UIO 0x30 waits for its rising edge), and
    // the core's own vertical sync for the 0x42 frame counter.
    input  wire        out_vs,
    input  wire        core_vs
);
    localparam [31:0] CORE_MAGIC = {24'h5CA623, 8'hA4};
    localparam [1:0] IO_VER = 2'd1;

    wire io_clk = gp_out[17] | file_clk;
    wire io_ss0 = gp_out[18];
    wire io_ss1 = gp_out[19];
    wire io_ss2 = gp_out[20];
    assign io_din  = file_active ? file_din : gp_out[15:0];
    assign io_fpga = ~io_ss1 & io_ss0;
    assign io_uio  = ~io_ss1 & io_ss2;
    wire io_osd = io_ss1 & ~io_ss0;
    assign data_selected = (io_fpga | io_uio) & ~gp_out[17];

    reg rack = 1'b0;
    reg io_ack = 1'b0;
    assign io_ack_out = io_ack;
    reg vs_wait = 1'b0;
    assign io_strobe = ~rack & io_clk;
    always @(posedge clk)
        if (~(io_wait | vs_wait) | io_strobe) begin
            rack <= io_clk;
            io_ack <= rack;
        end

    // Bit 2 marks an info box and bit 3 a message, neither of them the menu.
    reg osd_has_cmd = 1'b0;
    always @(posedge clk)
        if (~io_osd) osd_has_cmd <= 1'b0;
        else if (io_strobe && !osd_has_cmd) begin
            osd_has_cmd <= 1'b1;
            if (io_din[7:4] == 4'h4) osd_status <= io_din[0] & ~io_din[2] & ~io_din[3];
        end

    // sys_top answers these user-I/O commands itself (OR-ed over the core's
    // io_dout). Video configuration writes are accepted and ignored: the
    // shell's output is fixed 720p60.
    (* async_reg = "true" *) reg [2:0] out_vs_sync = 3'd0;
    // The core's VGA_VS is on CLK_VIDEO, which a core with a second PLL (1.5)
    // runs apart from clk_sys.
    (* async_reg = "true" *) reg [2:0] core_vs_sync = 3'd0;
    reg [7:0] frame_cnt = 8'd0;
    reg [15:0] io_dout_sys = 16'd0;
    reg has_cmd = 1'b0;
    always @(posedge clk) begin
        out_vs_sync <= {out_vs_sync[1:0], out_vs};
        if (out_vs_sync[1] && !out_vs_sync[2]) vs_wait <= 1'b0;
        core_vs_sync <= {core_vs_sync[1:0], core_vs};
        if (core_vs_sync[1] && !core_vs_sync[2]) frame_cnt <= frame_cnt + 8'd1;
        if (~io_uio) begin
            has_cmd <= 1'b0;
            io_dout_sys <= 16'd0;
        end else if (io_strobe) begin
            io_dout_sys <= 16'd0;
            if (!has_cmd) begin
                has_cmd <= 1'b1;
                case (io_din[7:0])
                    8'h20, 8'h39: io_dout_sys <= 16'd3;
                    8'h2B:        io_dout_sys <= 16'b0000000_0_00_0111;
                    8'h2F, 8'h3E, 8'h44: io_dout_sys <= 16'd1;
                    8'h30:        vs_wait <= 1'b1;
                    8'h42:        io_dout_sys <= {7'd0, 1'b1, frame_cnt};
                    default: ;
                endcase
            end
        end
    end

    wire [31:0] word = {12'd0, IO_VER, io_ack, io_wide, io_dout | io_dout_sys};
    assign gp_in = gp_out[31] ? word : CORE_MAGIC;
endmodule
