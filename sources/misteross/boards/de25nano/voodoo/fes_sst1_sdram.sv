// One held 32-byte line crosses per toggle. Both BL8 bursts complete
// before ownership returns. Software replay holds never stop refresh.
module fes_sst1_sdram (
    output wire sdram_clk,
    output wire sdram_cke,
    output wire [12:0] sdram_addr,
    output wire [1:0] sdram_ba,
    output wire [1:0] sdram_cs_n,
    output wire [1:0] sdram_dqm,
    output wire sdram_ras_n,
    output wire sdram_cas_n,
    output wire sdram_we_n,
    input  wire [15:0] sdram_dq_i,
    output wire [15:0] sdram_dq_o,
    output wire sdram_dq_oe,
    input wire machine_clk, machine_reset_n, ram_clk, cap_clk, ram_locked,
    input wire tmu_valid, tmu_write,
    input wire [16:0] tmu_addr,
    input wire [255:0] tmu_data,
    input wire [31:0] tmu_be,
    output wire tmu_ready,
    output logic tmu_rvalid,
    (* preserve, dont_merge *) output logic [255:0] tmu_rdata
);
    (* preserve, dont_merge *) logic tag = 0, ack = 0;
    (* preserve, dont_merge *) logic [305:0] payload, command;
    (* preserve, dont_merge *) logic [255:0] reply;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    logic [1:0] tag_sync = 0, ack_sync = 0, lock_sync = 0;
    logic seen = 0;
    assign tmu_ready = tag == seen;
    always_ff @(posedge machine_clk) begin
        ack_sync <= {ack_sync[0],ack};
        seen <= ack_sync[1];
        tmu_rvalid <= 0;
        if (!machine_reset_n) begin
            tag <= 0;
            seen <= 0;
        end else begin
            if (ack_sync[1] != seen) begin
                tmu_rdata <= reply;
                tmu_rvalid <= !payload[305];
            end
            if (tmu_valid) begin
                tag <= !tag;
                payload <= {tmu_write,tmu_addr,tmu_be,tmu_data};
            end
        end
    end

    logic active, half_sent, sent, half_done;
    wire ready, accept, rd_valid, wr_ack, unused_busy;
    wire [3:0] unused_owed;
    wire [127:0] rd_data;
    wire issue = ready && active && !sent;
    wire reset = !lock_sync[1];
    always_ff @(posedge ram_clk or negedge ram_locked)
        if (!ram_locked) lock_sync <= 0;
        else lock_sync <= {lock_sync[0],1'b1};

    always_ff @(posedge ram_clk) begin
        tag_sync <= {tag_sync[0],tag};
        if (reset) begin
            ack <= 0;
            active <= 0;
        end else if (!active) begin
            if (tag_sync[1] != ack) begin
                command <= payload;
                active <= 1;
                half_sent <= 0;
                sent <= 0;
                half_done <= 0;
            end
        end else begin
            if (issue && accept) begin
                half_sent <= 1;
                sent <= half_sent;
            end
            if (rd_valid || wr_ack) begin
                if (rd_valid) reply[half_done*128 +: 128] <= rd_data;
                half_done <= 1;
                if (half_done) begin
                    ack <= tag_sync[1];
                    active <= 0;
                end
            end
        end
    end

    fes_sdram_de25 #(
        .CLK_PS(10000), .CAS(3), .BURST(8), .OPEN_ROW(1),
        .READ_SAMPLE_PS(15583), .CAPTURE_PS(583)
    ) phy (
        .clk(ram_clk), .cap_clk, .reset, .ready,
        .req_valid(issue), .req_ready(accept), .req_write(command[305]),
        .req_addr({5'b0,command[304:288],half_sent}),
        .req_wdata(half_sent ? command[255:128] : command[127:0]),
        .req_be(half_sent ? command[287:272] : command[271:256]),
        .rd_valid, .rd_data, .wr_ack, .stop(1'b0), .refresh_allow(1'b1),
        .refresh_owed(unused_owed), .busy(unused_busy),
        .dram_clk(sdram_clk),
        .dram_cke(sdram_cke),
        .dram_addr(sdram_addr),
        .dram_ba(sdram_ba),
        .dram_cs_n(sdram_cs_n),
        .dram_dqm(sdram_dqm),
        .dram_ras_n(sdram_ras_n),
        .dram_cas_n(sdram_cas_n),
        .dram_we_n(sdram_we_n),
        .dq_i(sdram_dq_i),
        .dq_o(sdram_dq_o),
        .dq_oe(sdram_dq_oe)
    );
endmodule
