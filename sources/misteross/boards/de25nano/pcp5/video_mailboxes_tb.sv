// SPDX-License-Identifier: MIT
// Only the tested noncollision hard RAM contract, not a vendor timing model.
module altera_syncram #(
    parameter operation_mode="", ram_block_type="", address_reg_b="", outdata_reg_b="",
    parameter clock_enable_input_a="", clock_enable_input_b="", clock_enable_output_b="",
    parameter power_up_uninitialized="", read_during_write_mode_mixed_ports="",
    parameter numwords_a=2, numwords_b=2, widthad_a=1, widthad_b=1,
    parameter width_a=1, width_b=1, width_byteena_a=1
) (
    input wire clock0, wren_a, clock1, aclr0, aclr1, sclr,
    input wire address2_a, address2_b, addressstall_a, addressstall_b, byteena_a, byteena_b,
    input wire clocken0, clocken1, clocken2, clocken3, rden_a, rden_b, wren_b, eccencbypass,
    input wire [7:0] eccencparity,
    input wire [widthad_a-1:0] address_a,
    input wire [widthad_b-1:0] address_b,
    input wire [width_a-1:0] data_a,
    input wire [width_b-1:0] data_b,
    output wire [width_b-1:0] q_b,
    output wire [width_a-1:0] q_a,
    output wire [2:0] eccstatus
);
    reg [width_a-1:0] words [0:numwords_a-1];
    reg [width_b-1:0] read_word;
    time write_edge, read_edge;
    reg [widthad_a-1:0] written_slot;
    reg [widthad_b-1:0] read_slot;
    initial begin
        if (operation_mode != "DUAL_PORT" || ram_block_type != "M20K" ||
            address_reg_b != "CLOCK1" || outdata_reg_b != "UNREGISTERED" ||
            clock_enable_input_a != "BYPASS" || clock_enable_input_b != "BYPASS" ||
            clock_enable_output_b != "BYPASS" || power_up_uninitialized != "TRUE" ||
            read_during_write_mode_mixed_ports != "DONT_CARE" || numwords_a != 2 || numwords_b != 2 ||
            widthad_a != 1 || widthad_b != 1 || width_byteena_a != 1 || width_a != width_b)
            $fatal(1, "unexpected mailbox RAM contract");
    end
    always @(posedge clock0) if (wren_a) begin
        if (read_edge == $time && read_slot == address_a)
            $fatal(1, "mailbox slots collided");
        write_edge = $time;
        written_slot = address_a;
        words[address_a] <= data_a;
    end
    always @(posedge clock1) if (rden_b) begin
        if (write_edge == $time && written_slot == address_b)
            $fatal(1, "mailbox slots collided");
        read_edge = $time;
        read_slot = address_b;
        read_word <= words[address_b];
    end
    assign q_b = read_word;
    assign q_a = 0;
    assign eccstatus = 0;
endmodule

module video_mailboxes_tb;
    reg clk = 0;
    always #5 clk = !clk;

    reg reply_pixel_clk = 0, reply_pixel_run = 1;
    always #7 if (reply_pixel_run) reply_pixel_clk = !reply_pixel_clk;
    reg display_request = 0, display_pixel_valid = 0, display_pixel_error = 0;
    reg [15:0] display_argument = 0, display_pixel_data = 0;
    wire display_incoming, display_valid, display_error;
    wire [6:0] display_pixel_opcode;
    wire [7:0] display_pixel_index;
    wire [15:0] display_pixel_argument, display_data;
    reg display_test_done = 0;
    fes_display_cdc display (
        .clk_sys(clk), .pixel_clk(reply_pixel_clk), .request(display_request),
        .opcode(7'h57), .index(8'h96), .argument(display_argument),
        .response_valid(display_valid), .response_error(display_error), .response_data(display_data),
        .pixel_request(display_incoming), .pixel_opcode(display_pixel_opcode),
        .pixel_index(display_pixel_index), .pixel_argument(display_pixel_argument),
        .pixel_response_valid(display_pixel_valid), .pixel_response_error(display_pixel_error),
        .pixel_response_data(display_pixel_data)
    );
    task automatic display_begin(input [15:0] word);
        @(negedge clk);
        display_request = 1;
        display_argument = word;
        wait (display_incoming);
        @(negedge reply_pixel_clk);
        if ({display_pixel_opcode, display_pixel_index, display_pixel_argument} != {7'h57, 8'h96, word})
            $fatal(1, "original command fields changed");
    endtask
    task automatic display_complete(input [15:0] word, input error_flag);
        @(negedge reply_pixel_clk);
        display_pixel_data = word;
        display_pixel_error = error_flag;
        display_pixel_valid = 1;
        @(negedge reply_pixel_clk);
        // The RAM must give the snapshot from the acknowledgement edge,
        // even after every bit of the source changes in the following pixel cycle.
        display_pixel_data = ~word;
        display_pixel_error = !error_flag;
        display_pixel_valid = 0;
        wait (display_valid);
        @(negedge clk);
        if ({display_error, display_data} != {error_flag, word})
            $fatal(1, "display acknowledgement carried a torn or stale reply");
        display_request = 0;
        repeat (12) begin
            @(negedge clk);
            if (display_valid || display_incoming) $fatal(1, "display request completed twice");
        end
    endtask
    initial begin
        display_begin(16'hcd13);
        display_complete(16'h9562, 1'b0);
        display_begin(16'h3cf0);
        // The crossing has no execution reset. Model the requester dropping
        // its level while the pixel peer is held, then returning its error.
        reply_pixel_run = 0;
        @(negedge clk);
        display_request = 0;
        repeat (20) begin
            @(negedge clk);
            if (display_valid || !display_incoming || display_data != 16'h9562)
                $fatal(1, "display transport lost the held request before the peer replied");
        end
        reply_pixel_run = 1;
        display_complete(16'h6a9d, 1'b1);
        display_begin(16'h76d2);
        display_complete(16'h33cc, 1'b0);
        display_test_done = 1;
    end

    initial begin
        wait (display_test_done);
        $display("video mailbox PASS");
        $finish;
    end
    initial begin
        #40000000;
        $fatal(1, "video mailbox timeout");
    end
endmodule
