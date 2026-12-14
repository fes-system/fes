module fes_dreamcast_peripheral_bus_tb (input logic clk, output logic finished = 0);
    logic reset = 1, mem_valid = 0, dma_valid = 0, dma_last = 0, g2_ready = 0;
    logic mem_ready, mem_rvalid, dma_ready, g2_valid, g2_write, g2_pio, g2_last;
    logic [1:0] g2_channel;
    logic [3:0] g2_mask;
    logic [4:0] pio_timeout, dma_timeout;
    logic [28:0] dma_address = 29'h0080_0000, g2_address;
    logic [31:0] mem_rdata, g2_wdata;

    fes_dreamcast_peripheral_bus dut (
        .clk, .reset, .mem_valid, .mem_selected(1'b1), .mem_address(27'h0180001), .mem_rmask(4'h1),
        .mem_wstrb(4'b0), .mem_wdata(32'b0), .mem_ready, .mem_rvalid,
        .mem_rdata, .pio_timeout, .dma_valid, .dma_write(1'b1), .dma_last,
        .dma_channel(2'd2), .dma_address, .dma_wdata(32'h1234_abcd), .dma_ready, .dma_timeout,
        .port_valid(g2_valid), .port_write(g2_write), .port_pio(g2_pio), .port_last(g2_last), .port_channel(g2_channel), .port_address(g2_address), .port_mask(g2_mask), .port_wdata(g2_wdata),
        .port_ready(g2_ready), .port_rdata(32'h0000_0010), .port_retire_pending(1'b0),.port_retired(1'b0),.port_timeout(5'b0)
    );

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        dma_valid = 1;
        wait (g2_valid);
        @(negedge clk);
        mem_valid = 1;
        repeat (3) begin
            @(negedge clk);
            assert (g2_valid && !g2_pio && g2_mask == 4'hf && !g2_last &&
                    g2_address == 29'h0080_0000 && g2_channel == 2 &&
                    g2_write && g2_wdata == 32'h1234_abcd && !dma_ready && !mem_ready)
                else $fatal(1, "Programmed I/O preempted a stalled G2 DMA unit");
        end

        for (int word = 0; word < 8; word++) begin
            dma_last = word == 7;
            g2_ready = 1;
            @(posedge clk);
            assert (g2_valid && !g2_pio && dma_ready && !mem_ready &&
                    g2_address == 29'h0080_0000 + 29'(word * 4) && g2_last == (word == 7))
                else $fatal(1, "G2 DMA lost the transport before word %0d", word);
            @(negedge clk);
            dma_address = dma_address + 29'd4;
        end

        g2_ready = 0;
        dma_last = 0; // Present the next DMA unit while PIO has the port.
        repeat (2) begin
            @(negedge clk);
            assert (g2_valid && g2_pio && g2_last && !g2_write &&
                    g2_address == 29'h0060_0004 && g2_mask == 1 && !dma_ready && !mem_ready)
                else $fatal(1, "G2 programmed request failed after DMA retired");
        end
        g2_ready = 1;
        @(posedge clk);
        assert (mem_ready && !dma_ready && !mem_rvalid);
        @(negedge clk);
        mem_valid = 0;
        g2_ready = 0;
        assert (mem_rvalid && mem_rdata == 32'h10 && g2_valid && !g2_pio &&
                g2_address == 29'h0080_0020 && {pio_timeout, dma_timeout} == 0)
            else $fatal(1, "G2 did not return the programmed reply and resume DMA");
        finished = 1;
    end
endmodule
