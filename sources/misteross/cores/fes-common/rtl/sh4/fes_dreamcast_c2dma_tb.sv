module fes_dreamcast_c2dma_tb (input logic clk, output logic finished);
    logic reset = 1;
    logic reg_valid = 0, reg_selected, reg_rvalid;
    logic [28:2] reg_address;
    logic [3:0] reg_wstrb;
    logic [31:0] reg_wdata, reg_rdata;
    logic ddt_valid, ddt_ready = 0, device_valid = 0, device_last = 0, device_ready;
    logic [31:0] device_wdata;
    logic busy, pvr_valid, pvr_last, pvr_lmmode, pvr_ready = 0;
    logic [28:0] pvr_address;
    logic [31:0] pvr_data;
    logic complete, may_stage;
    fes_dreamcast_c2dma dut (.*);

    task automatic access(input logic [28:0] address, input logic write, input logic [31:0] value,
                          input logic accept_request = 0);
        @(negedge clk);
        reg_valid = 1;
        reg_address = address[28:2];
        assert (address[1:0] == 0);
        reg_wstrb = write ? 4'hf : 4'b0;
        reg_wdata = value;
        ddt_ready = accept_request;
        @(negedge clk);
        ddt_ready = 0;
        assert (reg_selected && reg_rvalid == !write);
        if (!write)
            assert (reg_rdata == value)
                else $fatal(1, "Holly register %h read %h expected %h", address, reg_rdata, value);
        reg_valid = 0;
    endtask

    task automatic unit_request;
        assert (ddt_valid);
        ddt_ready = 1;
        @(negedge clk);
        ddt_ready = 0;
        assert (busy && !ddt_valid);
    endtask

    task automatic send_unit(input logic [28:0] base, input logic staging = 0);
        for (int i = 0; i < 8; i++) begin
            device_valid = 1;
            device_last = i == 7;
            device_wdata = 32'(i);
            #1;
            assert (may_stage == staging);
            assert (pvr_valid && !device_ready && pvr_address == base + (29'(i) << 2) &&
                    pvr_data == 32'(i) && pvr_last == (i == 7) && pvr_lmmode);
            pvr_ready = 1;
            @(negedge clk);
            pvr_ready = 0;
        end
        device_valid = 0;
    endtask

    initial begin
        finished = 0;
        repeat (2) @(negedge clk);
        reset = 0;
        access('h5f6800, 1, 'h1340_0100);
        access('h5f6804, 1, 64);
        access('h5f6888, 1, 1);
        access('h5f6808, 1, 1);
        assert (busy && ddt_valid);
        access('h5f6808, 1, 0);
        assert (!busy && !ddt_valid && !complete);
        access('h5f6804, 0, 64);

        access('h5f6808, 1, 1);
        access('h5f6808, 1, 0, 1);
        access('h5f6808, 0, 1);
        send_unit('h1340_0100);
        assert (!busy && !ddt_valid && !complete);
        access('h5f6804, 0, 32);
        access('h5f6800, 0, 'h1340_0120);

        access('h5f6808, 1, 1);
        unit_request();
        send_unit('h1340_0120);
        assert (!busy && !ddt_valid && complete);
        access('h5f6804, 0, 0);
        access('h5f6800, 0, 'h1340_0140);
        // Only a non-terminal unit with no pending stop may stage.
        access('h5f6804, 1, 64);
        access('h5f6808, 1, 1);
        unit_request();
        send_unit('h1340_0140, 1);
        assert (!may_stage && ddt_valid && !complete);
        unit_request();
        send_unit('h1340_0160);
        assert (!busy && !may_stage && complete);
        finished = 1;
    end
endmodule
