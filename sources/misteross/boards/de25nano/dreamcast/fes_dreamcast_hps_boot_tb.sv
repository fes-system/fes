module fes_dreamcast_hps_boot_tb;
    logic clk = 0, reset = 1;
    always #5 clk <= ~clk;
    logic [5:0] address = 0;
    logic rd = 0, wr = 0;
    logic [3:0] mask = '1;
    logic [31:0] data = 0, value;
    wire selected, owner, rvalid, wvalid;
    wire [31:0] rdata, loader_address, loader_wdata;
    wire loader_read, loader_write, loader_wait, loader_valid, running;
    wire [31:0] loader_rdata;
    wire memory_valid, memory_write;
    wire [24:2] memory_word;
    wire [3:0] memory_mask;
    wire [31:0] memory_wdata;
    logic memory_started = 0, memory_done = 0;
    logic [31:0] memory_rdata = 0, firmware[2];
    int wait_ticks = 0, transfers = 0;

    fes_dreamcast_hps_boot boot (
        .clk, .reset, .address, .read(rd), .write(wr), .mask, .wdata(data), .selected, .owner,
        .rvalid, .wvalid, .rdata, .loader_address, .loader_wdata, .loader_read, .loader_write,
        .loader_wait, .loader_valid, .loader_rdata, .loader_busy(running));
    fes_dreamcast_loader loader (
        .clk, .reset, .memory_reset(1'b0), .memory_ready(1'b1), .memory_fault(1'b0), .memory_idle(1'b1),
        .host_address(loader_address), .host_writedata(loader_wdata), .host_byteenable(4'hf),
        .host_read(loader_read), .host_write(loader_write), .fb_control('0), .fb_size('0), .fb_address('0),
        .fb_field(1'b0), .host_waitrequest(loader_wait), .host_readdatavalid(loader_valid),
        .host_readdata(loader_rdata), .running, .memory_valid, .memory_write, .memory_word, .memory_mask,
        .memory_wdata, .memory_started, .memory_done, .memory_rdata);

    always @(posedge clk) begin
        memory_started <= 0;
        memory_done <= 0;
        if (memory_valid && wait_ticks == 0 && !memory_done) begin
            assert (memory_word == 23'h200000 || memory_word == 23'h200001);
            assert (memory_mask == 4'hf);
            transfers <= transfers + 1;
            memory_started <= 1;
            wait_ticks <= 4;
            if (memory_write) firmware[memory_word[2]] <= memory_wdata;
            else memory_rdata <= firmware[memory_word[2]];
        end else if (wait_ticks != 0) begin
            wait_ticks <= wait_ticks - 1;
            if (wait_ticks == 1) memory_done <= 1;
        end
    end

    task automatic put(input logic [5:0] regaddr, input logic [31:0] word_data);
        @(negedge clk);
        wr = 1; address = regaddr; data = word_data;
        #1; assert (selected);
        @(negedge clk);
        wr = 0;
        while (!wvalid) @(negedge clk);
    endtask
    task automatic get(input logic [5:0] regaddr, output logic [31:0] word_data);
        @(negedge clk);
        rd = 1; address = regaddr;
        #1; assert (selected);
        @(negedge clk);
        rd = 0;
        while (!rvalid) @(negedge clk);
        word_data = rdata;
    endtask

    initial begin
        repeat (3) @(negedge clk);
        reset = 0;
        get(6'h10, value);
        assert (!owner && value == 32'h44434231);
        put(6'h38, 32'hdeadbeef);
        assert (transfers == 0);
        get(6'h18, value);
        assert (value == '1);
        mask = 4'h3;
        put(6'h34, 32'h434c414d);
        assert (!owner);
        mask = 4'hf;
        put(6'h34, 32'h434c414d);
        get(6'h10, value);
        assert (owner && value == 32'hc4434231);
        put(6'h34, 32'h01000000);
        put(6'h38, 32'hdeadbeef);
        get(6'h18, value);
        assert (transfers == 0 && value == '1);
        put(6'h34, 32'h00800000);
        put(6'h38, 32'h89abcdef);
        put(6'h38, 32'h10203040);
        assert (transfers == 2);
        put(6'h34, 32'h00800000);
        get(6'h18, value);
        assert (value == 32'h89abcdef);
        get(6'h18, value);
        assert (value == 32'h10203040 && transfers == 4);
        put(6'h34, 32'd8);
        put(6'h38, 32'h52554e21);
        assert (running);
        put(6'h34, 32'd4);
        get(6'h18, value);
        assert (value == 3);
        put(6'h34, 32'd8);
        put(6'h38, 32'h53544f50);
        assert (!running);
        put(6'h34, 32'd4);
        get(6'h18, value);
        assert (value == 1 && transfers == 4);
        $display("PASS HPS boot claim, access fencing, delayed firmware round trip and Stop");
        $finish;
    end

    initial begin
        #10000;
        $fatal(1, "HPS boot transport timed out");
    end
endmodule
