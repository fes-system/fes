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

    wire [1:0] discard_parity;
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

    task automatic field_row(logic [8:0] y, logic [28:0] address);
        write_ready = 0;
        pixel(0, 16'(y), y);
        wait (write_valid);
        @(negedge clk);
        read_row();
        assert (write_address == address && write_pixels[0] == 16'(y) && write_trim == 2);
        write_ready = 1;
        @(negedge clk);
        assert (!write_valid);
    endtask

    task automatic skipped_row(logic [8:0] y);
        pixel(0, 16'heeee, y);
        assert (pixel_ready && !write_valid);
    endtask

    // Convert each linear write back to the physical texture address.
    // Check exactly one write per clipped pixel, including a split row.
    task automatic texture_row(input int base, left, right);
        bit [31:0] seen;
        int offset, index;
        seen = 0;
        write_ready = 0;
        config_write(7'h12, 1);
        config_write(7'h13, 160);
        config_write(7'h18, 26'(base) | 26'h1000000);
        config_write(7'h1a, {10'(right),6'd0,10'(left)});
        begin_frame();
        config_write(7'h18, 26'h200000);
        // A wrap can queue two bank requests before the final pixel.
        fork
            begin
                for (int x=0; x<=right; x++) pixel(10'(x),16'(100+x));
                frame_end = 1;
                @(negedge clk);
                frame_end = 0;
            end
            begin
                while (!frame_done) begin
                    if (write_valid) begin
                        assert (write_address[28:23] == 6'h0a && write_trim == 0);
                        read_row();
                        for (int i=0; i<=int'(5'(write_last_lane-write_address[5:1])); i++) begin
                            offset = int'(write_address[22:0]) + 2*i;
                            index = (((offset & 'h3ffffc)*2 + ((offset >> 20) & 4) + (offset & 3)
                                      - base - 1280*10) & 'h7fffff) / 2;
                            assert (index >= left && index <= right && !seen[index]);
                            assert (write_pixels[5'(offset >> 1)] == 16'(100+index));
                            seen[index] = 1;
                        end
                        write_ready = 1;
                    end
                    @(negedge clk);
                    write_ready = 0;
                end
            end
        join
        assert ($countones(seen) == right-left+1);
    endtask

    initial begin
        #5000ns;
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
        // Type B only stores the selected field. Both bases and the
        // selected parity can change after STARTRENDER.
        config_write(7'h12, 4);
        config_write(7'h18, 26'h200000);
        config_write(7'h19, 26'h600000);
        config_write(7'h1a, 0);
        config_write(7'h1b, 26'h1df000a);
        scaler_control = 19'h20800;
        config_write(7'h05, 0);
        scaler_control = 19'h60800;
        config_write(7'h18, 26'h100000);
        frame_begin = 1;
        @(negedge clk);
        frame_begin = 0;
        assert (discard_parity == 2'b10);
        skipped_row(8);
        field_row(10, 29'h05200000 + 5*1920);
        skipped_row(11);
        field_row(478, 29'h05200000 + 239*1920);
        skipped_row(479);
        frame_end = 1;
        @(negedge clk);
        frame_end = 0;
        assert (frame_done && !write_valid);

        config_write(7'h05, 0);
        scaler_control = 19'h401;
        config_write(7'h19, 26'h300000);
        frame_begin = 1;
        @(negedge clk);
        frame_begin = 0;
        assert (discard_parity == 2'b01);
        skipped_row(9);
        skipped_row(10);
        field_row(11, 29'h05600000 + 5*1920);
        skipped_row(478);
        field_row(479, 29'h05600000 + 239*1920);
        // The second field can share a base with the first.
        config_write(7'h18, 26'h300000);
        scaler_control = 19'h60800;
        begin_frame();
        skipped_row(10);
        field_row(11, 29'h05300000 + 5*1920);
        scaler_control = 19'h401;
        begin_frame();
        assert (discard_parity == 2'b00);
        field_row(10, 29'h05300000 + 10*1920);
        field_row(11, 29'h05300000 + 11*1920);
        texture_row('h377f00, 0, 31);
        texture_row('h377f3c, 1, 30);
        texture_row('h377f74, 0, 31);
        texture_row('h377f78, 1, 25);
        texture_row('h377f04, 2, 2);
        texture_row('h377f00, 3, 4);
        // Row 10 adds 0x3200. Cross the end of VRAM starting in
        // either bank, and with just one clipped pixel before wrap.
        texture_row('h7fcde0, 0, 31);
        texture_row('h7fcddc, 1, 30);
        texture_row('h7fcdfc, 1, 4);
        $display("Holly RGB565/RGB888 clip, fields, stride, lanes, snapshot and write drain passed");
        $finish;
    end
endmodule
