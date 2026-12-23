module fes_dreamcast_hps_boot_tb;
    logic clk, reset = 1;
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
    logic memory_started, memory_done;
    logic [31:0] memory_rdata, firmware[2];
    logic [31:0] fb_size = 32'h2813be7f;
    logic [23:0] fb_address = 24'h600500;
    logic fb_field = 1;
    int wait_ticks, transfers;
    initial begin
        clk = 0;
        memory_started = 0;
        memory_done = 0;
        memory_rdata = 0;
        wait_ticks = 0;
        transfers = 0;
    end

    fes_dreamcast_hps_boot boot (
        .clk, .reset, .address, .read(rd), .write(wr), .mask, .wdata(data), .selected, .owner,
        .rvalid, .wvalid, .rdata, .loader_address, .loader_wdata, .loader_read, .loader_write,
        .loader_wait, .loader_valid, .loader_rdata, .loader_busy(running));
    fes_dreamcast_loader loader (
        .clk, .reset, .memory_reset(1'b0), .memory_ready(1'b1), .memory_fault(1'b0), .memory_idle(1'b1),
        .host_address(loader_address), .host_writedata(loader_wdata), .host_byteenable(4'hf),
        .host_read(loader_read), .host_write(loader_write), .fb_control(32'hd), .fb_size, .fb_address,
        .fb_field, .host_waitrequest(loader_wait), .host_readdatavalid(loader_valid),
        .host_readdata(loader_rdata), .running, .memory_valid, .memory_write, .memory_word, .memory_mask,
        .memory_wdata, .memory_started, .memory_done, .memory_rdata);

    always @(posedge clk) begin
        memory_started <= 0;
        memory_done <= 0;
        if (memory_valid && wait_ticks == 0 && !memory_done) begin
            assert (memory_mask == 4'hf);
            transfers <= transfers + 1;
            memory_started <= 1;
            wait_ticks <= 4;
            if (memory_word inside {23'h200000, 23'h200001}) begin
                if (memory_write) firmware[memory_word[2]] <= memory_wdata;
                else memory_rdata <= firmware[memory_word[2]];
            end else begin
                assert (running && !memory_write && memory_word inside {23'd0, 23'd1, 23'd2, 23'h1fffff});
                memory_rdata <= 32'hfb000000 | {9'b0, memory_word};
            end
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

    task automatic peek(input logic [31:0] cursor, expected);
        put(6'h34, cursor);
        get(6'h18, value);
        assert (value == expected) else $fatal(1, "cursor %08x got %08x expected %08x", cursor, value, expected);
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
        peek(4, 3);
        peek(28, 32'h46425231);
        peek(12, 32'hd);
        fb_size = 32'h1413b53f;
        fb_address = 24'h200000;
        fb_field = 0;
        peek(16, 32'h2813be7f);
        peek(20, 32'h01600500);
        peek(12, 32'hd);
        peek(16, 32'h1413b53f);
        peek(20, 32'h00200000);
        peek(32'h02000000, 32'hfb000000);
        get(6'h18, value); // sequential linear words are separate interleaved physical words
        assert (value == 32'hfb000002);
        peek(32'h02400000, 32'hfb000001);
        peek(32'h027ffffc, 32'hfb1fffff);
        get(6'h18, value);
        assert (value == '1 && transfers == 8); // boundary cannot spill into another aperture
        peek(32'h02000001, '1);
        peek(32'h01000000, '1);
        put(6'h34, 32'h02000000);
        put(6'h38, 32'hdeadbeef);
        put(6'h34, 32'd12);
        put(6'h38, 32'hdeadbeef);
        assert (transfers == 8);
        put(6'h34, 32'd8);
        put(6'h38, 32'h53544f50);
        assert (!running);
        peek(4, 1);
        peek(32'h02000000, '1);
        assert (transfers == 8);
        $display("PASS HPS boot, coherent field metadata, both VRAM banks, read-only fencing and Stop");
        $finish;
    end

    initial begin
        #10000;
        $fatal(1, "HPS boot transport timed out");
    end
endmodule
