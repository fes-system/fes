// SPDX-License-Identifier: MIT
// IBM PC Game Control Adapter (200h-207h) driven by fes.gamepad.ports 1.0.
//
// Two logical 8-button ports are packed in controller_buttons[15:0]:
//   Port 0 [7:0] : UP, DOWN, LEFT, RIGHT, A, B, SELECT, START
//   Port 1 [15:8]: UP, DOWN, LEFT, RIGHT, A, B, SELECT, START
// Buttons 1-4 (bits 7:4, active low) map Port 0 A/B to B1/B2 and Port 1 A/B
// OR Port 0 Select/Start to B3/B4, supporting both two 2-button sticks and one
// 4-button stick. Any write to 200h-207h triggers idle (zero) axis one-shots
// without retriggering active ones (NE558 behavior).
//
// Mode (fes.pc386.machine word 7):
//   0 (auto): disconnected (open-circuit FFh) until non-zero controller_buttons
//             activity latches auto_connected for the rest of the run
//   1 (on)  : always connected
//   2 (off) : always disconnected (open-circuit FFh), ignores gamepad input
module pc386_gameport #(
    parameter integer US_N = 1,
    parameter integer US_D = 100
) (
    input  wire        clk,
    input  wire        reset,
    input  wire        access,
    input  wire        write,
    input  wire [1:0]  mode,
    input  wire [15:0] controller_buttons,
    output wire [7:0]  rdata
);
    localparam [10:0] MIN_US = 11'd32;
    localparam [10:0] CENTER_US = 11'd560;
    localparam [10:0] MAX_US = 11'd1100;

    wire us_tick;
    pc386_rate #(.N(US_N), .D(US_D)) us_rate (.clk(clk), .reset(reset), .tick(us_tick));

    function automatic [10:0] axis_us(input neg_dir, input pos_dir);
        if (neg_dir == pos_dir) axis_us = CENTER_US;
        else if (neg_dir) axis_us = MIN_US;
        else axis_us = MAX_US;
    endfunction

    reg [10:0] timer_x1, timer_y1, timer_x2, timer_y2;
    reg auto_connected;
    wire connected = (mode == 2'd1) || (mode == 2'd0 && auto_connected);
    wire trigger = access && write;

    always @(posedge clk) begin
        if (reset) begin
            timer_x1 <= 11'd0;
            timer_y1 <= 11'd0;
            timer_x2 <= 11'd0;
            timer_y2 <= 11'd0;
            auto_connected <= 1'b0;
        end else begin
            if (mode != 2'd0) auto_connected <= 1'b0;
            else if (|controller_buttons) auto_connected <= 1'b1;

            if (!connected) begin
                timer_x1 <= 11'd0;
                timer_y1 <= 11'd0;
                timer_x2 <= 11'd0;
                timer_y2 <= 11'd0;
            end else begin
                if (trigger && timer_x1 == 11'd0) timer_x1 <= axis_us(controller_buttons[2], controller_buttons[3]);
                else if (us_tick && timer_x1 != 11'd0) timer_x1 <= timer_x1 - 11'd1;

                if (trigger && timer_y1 == 11'd0) timer_y1 <= axis_us(controller_buttons[0], controller_buttons[1]);
                else if (us_tick && timer_y1 != 11'd0) timer_y1 <= timer_y1 - 11'd1;

                if (trigger && timer_x2 == 11'd0) timer_x2 <= axis_us(controller_buttons[10], controller_buttons[11]);
                else if (us_tick && timer_x2 != 11'd0) timer_x2 <= timer_x2 - 11'd1;

                if (trigger && timer_y2 == 11'd0) timer_y2 <= axis_us(controller_buttons[8], controller_buttons[9]);
                else if (us_tick && timer_y2 != 11'd0) timer_y2 <= timer_y2 - 11'd1;
            end
        end
    end

    wire btn1 = controller_buttons[4];
    wire btn2 = controller_buttons[5];
    wire btn3 = controller_buttons[12] | controller_buttons[6];
    wire btn4 = controller_buttons[13] | controller_buttons[7];

    assign rdata = connected ? {
        ~btn4, ~btn3, ~btn2, ~btn1,
        timer_y2 != 11'd0,
        timer_x2 != 11'd0,
        timer_y1 != 11'd0,
        timer_x1 != 11'd0
    } : 8'hff;
endmodule
