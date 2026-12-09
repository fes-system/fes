// SPDX-License-Identifier: GPL-2.0-or-later
// Idle launcher persona for Stage B2 real-core PR slot (hdmi_pr_realcore_slot_idle).
// Zero inline initializers (Avoids Critical Warning 19854). Preserves every PR
// boundary IPORT/OPORT cleanly while remaining silent in normal operation.
module hdmi_pr_realcore_slot_idle (
    input  wire         clk,
    input  wire         reset,
    input  wire         pixel_clk,
    input  wire         pixel_reset_n,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    output reg          pr_rsp_valid,
    output reg  [31:0]  pr_rsp_data,
    input  wire [31:0]  gpo,
    output reg  [31:0]  gpi,
    input  wire         win_grant_valid,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    output reg  [27:0]  machine_video,
    output reg          video_active,
    output reg  [15:0]  audio_sample
);
    localparam [31:0] PERSONA_ID = 32'hc0030001;

    (* ramstyle = "M20K" *) reg [31:0] scratch [0:255];
    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    (* preserve, dont_merge *) reg         diag_en_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] mem_q, counter;

    wire [31:0] win_rdata_fold = win_rdata_q[31:0] ^ win_rdata_q[63:32] ^
                                 win_rdata_q[95:64] ^ win_rdata_q[127:96];

    always @(posedge clk) begin
        req_q        <= pr_req;
        reset_q      <= reset;
        grant_q      <= win_grant_valid;
        addr_q       <= pr_address;
        gpo_q        <= gpo;
        win_wait_q   <= win_waitrequest;
        win_rvalid_q <= win_readdatavalid;
        win_wresp_q  <= win_writeresponsevalid;
        win_rdata_q  <= win_readdata;

        if (req_q) mem_q <= scratch[addr_q];

        if (reset_q) begin
            counter        <= 32'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            audio_sample   <= 16'd0;
            diag_en_q      <= 1'b0;
            win_address    <= 28'd0;
            win_burstcount <= 8'd0;
            win_read       <= 1'b0;
            win_write      <= 1'b0;
            win_writedata  <= 128'd0;
            win_byteenable <= 16'd0;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) begin
                counter         <= counter + 32'd1;
                scratch[addr_q] <= gpo_q ^ counter;
            end
            if (pipe1_valid) begin
                if (pipe1_addr == 8'd0) begin
                    pr_rsp_data <= PERSONA_ID;
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= mem_q ^ gpo_q ^ PERSONA_ID;
                end
            end
            gpi          <= gpo_q ^ counter ^ PERSONA_ID ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q} ^ win_rdata_fold;
            audio_sample <= (req_q && addr_q == 8'hff) ? gpo_q[15:0] : 16'd0;

            if (req_q && addr_q == 8'hff) begin
                diag_en_q      <= gpo_q[3];
                win_address    <= gpo_q[27:0] ^ counter[27:0];
                win_burstcount <= addr_q;
                win_read       <= grant_q && gpo_q[0];
                win_write      <= grant_q && gpo_q[1];
                win_writedata  <= {win_rdata_q[95:0], gpo_q};
                win_byteenable <= gpo_q[15:0] ^ counter[15:0];
            end else begin
                diag_en_q <= 1'b0;
                win_read  <= 1'b0;
                win_write <= 1'b0;
            end
        end
    end

    (* preserve, dont_merge, async_reg = "true",
       altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pix_diag_sync;
    (* preserve, dont_merge *) reg pix_rst_n_q;
    reg [23:0] pix_counter;

    always @(posedge pixel_clk) begin
        pix_rst_n_q   <= pixel_reset_n;
        pix_diag_sync <= {pix_diag_sync[0], diag_en_q};
        if (!pix_rst_n_q) begin
            pix_counter   <= 24'd0;
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            pix_counter <= pix_counter + 24'd1;
            if (pix_diag_sync[1]) begin
                video_active  <= 1'b1;
                machine_video <= {1'b1, pix_counter[2:0], pix_counter};
            end else begin
                video_active  <= 1'b0;
                machine_video <= 28'd0;
            end
        end
    end
endmodule
