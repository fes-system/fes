module fes_dreamcast_root_bus_tb (input logic clk, output logic finished);
    logic reset = 1;
    logic reg_valid = 0, reg_selected, reg_rvalid;
    logic [28:2] reg_address;
    logic [3:0] reg_wstrb;
    logic [31:0] reg_wdata, reg_rdata;
    logic [4:0] g2_fifo_status = 0;
    logic [21:0] normal_event = 0;
    logic [3:0] external_level = 0, irq_level, c2_priority;
    logic [31:0] error_event = 0;
    logic [11:0] irq_event;
    logic dbreq_mask, root_bus_split, pvr_dma_trigger, g2_dma_trigger;
    logic [4:0] bavl_wait;
    logic [1:0] c2_max_burst;
    fes_dreamcast_root_bus dut (.*);

    task automatic access(input logic [28:0] address, input logic [3:0] mask, input logic [31:0] value);
        @(negedge clk);
        reg_valid = 1;
        reg_address = address[28:2];
        assert (address[1:0] == 0);
        reg_wstrb = mask;
        reg_wdata = value;
        @(negedge clk);
        assert (reg_selected && reg_rvalid == (mask == 0));
        if (mask == 0)
            assert (reg_rdata == value)
                else $fatal(1, "Holly root register %h read %h expected %h", address, reg_rdata, value);
        reg_valid = 0;
    endtask

    initial begin
        finished = 0;
        repeat (2) @(negedge clk);
        reset = 0;
        access('h5f689c, 0, 'hb);
        access('h5f688c, 0, 0);
        g2_fifo_status = 'h11;
        access('h5f688c, 0, 'h11);
        access('h5f688c, 4'hf, '1);
        access('h5f688c, 0, 'h11);
        g2_fifo_status = 0;
        access('h5f688c, 0, 0);
        access('h5f68a4, 4'hf, 0);
        access('h5f68ac, 4'hf, 0);
        access('h5f6840, 4'h1, '1); // The system bus only accepts longword writes.
        access('h5f6840, 0, 0);
        access('h5f6840, 4'hf, '1);
        access('h5f6844, 4'hf, '1);
        access('h5f6848, 4'hf, '1);
        access('h5f684c, 4'hf, '1);
        access('h5f68a0, 4'hf, '1);
        assert (dbreq_mask && bavl_wait == 31 && c2_priority == 15 && c2_max_burst == 3 && root_bus_split);
        access('h5f6840, 0, 1);
        access('h5f6844, 0, 31);
        access('h5f6848, 0, 15);
        access('h5f684c, 0, 3);
        access('h5f68a0, 0, 'h8000_0000);

        // A pending event becomes visible as soon as its IRQ or DMA mask is enabled.
        normal_event = 22'h080000;
        external_level = 4'h2;
        error_event = 32'h1000_0000;
        @(negedge clk);
        normal_event = 0;
        error_event = 0;
        assert (irq_level == 0 && !pvr_dma_trigger && !g2_dma_trigger);
        access('h5f6900, 0, 'hc008_0000);
        access('h5f6910, 4'hf, 'h0008_0000);
        access('h5f6924, 4'hf, 2);
        access('h5f6938, 4'hf, 'h1000_0000);
        access('h5f6940, 4'hf, 'h0008_0000);
        access('h5f6954, 4'hf, 2);
        assert (irq_level == 6 && irq_event == 'h320 && pvr_dma_trigger && g2_dma_trigger);
        access('h5f6908, 4'hf, 'h1000_0000);
        access('h5f6908, 0, 0);
        assert (irq_level == 4 && irq_event == 'h360);
        access('h5f6904, 4'hf, '1);
        access('h5f6904, 0, 2);
        assert (irq_level == 4 && g2_dma_trigger);
        external_level = 0;
        access('h5f6900, 0, 'h0008_0000);
        assert (irq_level == 2 && irq_event == 'h3a0 && !g2_dma_trigger);

        // A simultaneous new event survives acknowledgement of the old one.
        @(negedge clk);
        reg_valid = 1;
        reg_address = 27'h017da40;
        reg_wstrb = 4'hf;
        reg_wdata = 'h0008_0000;
        normal_event = 22'h080000;
        @(negedge clk);
        normal_event = 0;
        reg_valid = 0;
        access('h5f6900, 0, 'h0008_0000);
        access('h5f6900, 4'hf, 'h0008_0000);
        access('h5f6900, 0, 0);
        assert (irq_level == 0 && !pvr_dma_trigger);
        finished = 1;
    end
endmodule
