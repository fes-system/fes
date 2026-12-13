module fes_holly_framebuffer_tb;
    logic clk = 0;
    always #2.5ns clk <= !clk;

    logic reset = 1, reg_valid = 0, frame_begin = 0, frame_end = 0;
    logic [18:0] scaler_control = 19'h400;
    logic [6:0] reg_word;
    logic [25:0] reg_data;
    logic frame_done, pixel_ready, write_valid;
    logic pixel_valid = 0, write_ready = 0;
    logic [9:0] pixel_x;
    logic [8:0] pixel_y;
    logic [15:0] pixel_color;
    logic [23:0] pixel_rgb;
    logic [1:0] write_trim;
    logic [28:0] write_address;
    logic [4:0] write_last_lane;
    logic [31:0][15:0] write_pixels;

    logic write_read = 0;
    logic [1:0] write_read_beat;
    logic [127:0] write_beat;

    // Read every quarter while holding the request. A read issued on the
    // last cycle of an old request must still return that row.
    task automatic read_row;
        for (int i=0; i<4; i++) begin
            assert (write_valid);
            write_read = 1;
            write_read_beat = 2'(i);
            @(negedge clk);
            write_pixels[8*i+:8] = write_beat;
        end
        write_read = 0;
    endtask

    fes_holly_framebuffer dut (.isp_reset(1'b0), .*);

    task automatic config_write(logic [6:0] word_index, logic [25:0] value);
        reg_valid = 1;
        reg_word = word_index;
        reg_data = value;
        @(negedge clk);
        reg_valid = 0;
    endtask

    task automatic begin_frame;
        config_write(7'h05, 0);
        frame_begin = 1;
        @(negedge clk);
        frame_begin = 0;
    endtask

    task automatic pixel(logic [9:0] x, logic [15:0] color, logic [8:0] y = 9'd10);
        while (!pixel_ready) @(negedge clk);
        pixel_x = x;
        pixel_y = y;
        pixel_color = color;
        pixel_rgb = {8'h80 + x[7:0], color};
        pixel_valid = 1;
        @(negedge clk);
        pixel_valid = 0;
    endtask

    initial begin
        #2000ns;
        $fatal(1, "Framebuffer test timed out");
    end

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        config_write(7'h13, 160);
        config_write(7'h18, 26'h200000);
        config_write(7'h1a, 26'h210020);
        config_write(7'h1b, 26'h0a000a);
        begin_frame();
        config_write(7'h18, 26'h300000); // The live frame keeps its snapshot.

        pixel(31, 16'hffff);
        assert (pixel_ready && !write_valid);
        pixel(32, 16'h1234);
        pixel(33, 16'habcd);
        wait (write_valid);
        @(negedge clk);
        assert(write_address == 29'h05203240 && write_last_lane == 1);
        read_row();
        assert(write_pixels[0]==16'h1234 && write_pixels[1]==16'habcd);
        // Fill a second row while the first is stalled, even across a config update.
        pixel(32, 16'h5678);
        pixel(33, 16'h9abc);
        frame_end = 1;
        @(negedge clk);
        frame_end = 0;
        repeat (4) begin
            @(negedge clk);
            assert (!frame_done && write_valid && !pixel_ready);
            read_row();
            assert (write_pixels[0]==16'h1234 && write_pixels[1]==16'habcd);
        end
        write_read = 1;
        write_read_beat = 0;
        write_ready = 1;
        @(negedge clk);
        assert (write_beat[31:0] == 32'habcd1234);
        write_ready = 0;
        read_row();
        write_ready = 1;
        assert(write_valid && write_address == 29'h05203240 && !frame_done);
        assert(write_pixels[0]==16'h5678 && write_pixels[1]==16'h9abc);
        @(negedge clk);
        assert(!write_valid && !frame_done);
        @(negedge clk);
        assert(frame_done);
        begin_frame();
        pixel(32, 16'h1234);
        pixel(33, 16'habcd);
        wait (write_valid);
        assert(write_address == 29'h05303240);
        @(negedge clk);
        config_write(7'h1a, 26'h1f0000);
        config_write(7'h18, 26'h300004);
        begin_frame();
        for (int n=0; n<32; n++) pixel(10'(n), 16'(n+100));
        wait (write_valid);
        assert(write_address == 29'h05303204 && write_last_lane == 1);
        @(negedge clk);
        write_ready = 0;
        read_row();
        write_ready = 1;
        for (int n=0; n<32; n++) assert(write_pixels[(n+2)%32] == 16'(n+100));
        assert(write_trim == 0);
        @(negedge clk);
        config_write(7'h12, 4);
        config_write(7'h13, 240);
        config_write(7'h18, 26'h600000);
        config_write(7'h1a, 26'h1e0001);
        begin_frame();
        config_write(7'h12, 1);
        // Pixel 1 starts at byte 3 and pixel 30 ends at byte 92. Check all
        // triplets, including a split halfword and the wrap at byte 64.
        for (int part=0; part<2; part++) begin
            for (int n=part==0 ? 1 : 16; n<=(part==0 ? 15 : 30); n++)
                pixel(10'(n), {8'(n+64),8'(n)});
            wait (write_valid);
            @(negedge clk);
            write_ready = 0;
            read_row();
            write_ready = 1;
            assert (write_address == (part==0 ? 29'h05604b02 : 29'h05604b30));
            assert (write_trim == (part==0 ? 1 : 2) && write_last_lane == (part==0 ? 23 : 14));
            for (int n=part==0 ? 1 : 16; n<=(part==0 ? 15 : 30); n++)
                for (int byte_no=0; byte_no<3; byte_no++) begin
                    int octet;
                    octet = (n*3+byte_no)%64;
                    assert (write_pixels[octet/2][(octet%2)*8+:8] == 8'(n+64*byte_no));
                end
            @(negedge clk);
        end
        // The interlaced scaler writes row pairs into separate surfaces.
        // Changes between STARTRENDER and frame_begin belong to the next frame.
        config_write(7'h12, 4);
        config_write(7'h18, 26'h200000);
        config_write(7'h19, 26'h600000);
        config_write(7'h1a, 0);
        config_write(7'h1b, 26'h1df000a);
        scaler_control = 19'h20800;
        config_write(7'h05, 0);
        scaler_control = 19'h401;
        config_write(7'h19, 26'h300000);
        frame_begin = 1;
        @(negedge clk);
        frame_begin = 0;
        pixel(0, 0, 9);
        assert (!write_valid && pixel_ready);
        for (int n=10; n<=11; n++) begin
            pixel(0, 16'(n), 9'(n));
            wait (write_valid);
            @(negedge clk);
            write_ready = 0;
            read_row();
            write_ready = 1;
            assert (write_address == (n==10 ? 29'h05202580 : 29'h05602580));
            assert (write_pixels[0] == 16'(n) && write_trim == 2);
        end
        pixel(0, 16'heeee, 479);
        wait (write_valid);
        @(negedge clk);
        assert (write_address == 29'h05600000 + 239*1920);
        begin_frame();
        pixel(0, 16'hffff, 11);
        wait (write_valid);
        @(negedge clk);
        assert (write_address == 29'h05200000 + 11*1920);
        $display("Holly RGB565/RGB888 clip, fields, stride, lanes, snapshot and write drain passed");
        $finish;
    end
endmodule
