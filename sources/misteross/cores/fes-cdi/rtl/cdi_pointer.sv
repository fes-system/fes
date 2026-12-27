// SPDX-License-Identifier: GPL-3.0-or-later
// A mouse and two eight-button pads as the player's two pointing devices,
// both of Philips' relative format (cdi_slave's pointer_relative):
//
//   - The first is the mouse and the first pad together: the mouse's counts
//     are the device's, and either's buttons press the device's.
//   - The second is the second pad.
//   - A pad is Philips' digital maneuvering device ("Pointing Devices",
//     August 1990, remarks): a movement for each packet of the device's 40 a
//     second while a direction is held, of 1, 9 or 18 high resolution
//     pixels. The document has a stick's deflection choose among the three.
//
// CHOICE: a pad has no deflection, so how long it has been held chooses: 1
// for the first four packets, to reach any pixel, 9 for the next eight, then
// 18, which crosses the picture in a little over a second. Letting go of
// every direction starts it again.
// CHOICE: A is button 1, B is button 2, and Start is both, which titles take
// as a third button. Select does nothing. A mouse's primary button is button
// 1 and its secondary button 2.
module cdi_pointer #(
    parameter int REST = 750000            // clocks between a pad's movements: 40 a second at 30 MHz
) (
    input  logic        clk,
    input  logic        reset,
    // The mailbox's: a mouse report for a clock, and the pads' buttons as
    // fes.gamepad.ports has them, {Start, Select, B, A, right, left, down, up}.
    input  logic        mouse_valid,
    input  logic signed [15:0] mouse_dx, mouse_dy,
    input  logic [1:0]  mouse_buttons,
    input  logic [15:0] controller_buttons,
    // cdi_slave's: device n is bits [16n +: 16] and [2n +: 2] ({button 2, button 1}).
    output logic [1:0]  pointer_move,
    output logic [31:0] pointer_dx, pointer_dy,
    output logic [3:0]  pointer_buttons
);
    localparam int RW = $clog2(REST);
    logic [1:0] mouse_held;
    logic [1:0] tick;
    for (genvar n = 0; n < 2; ++n) begin : pads
        wire [7:0] pad = controller_buttons[8 * n +: 8];
        wire       held = pad[3:0] != 4'd0;
        wire       unused_select = pad[6];
        logic [RW-1:0] rest;               // clocks until the next movement
        logic [3:0]    given;              // movements since a direction was pressed, up to 12
        wire signed [15:0] speed = given < 4'd4 ? 16'sd1 : given < 4'd12 ? 16'sd9 : 16'sd18;
        wire signed [15:0] dx = pad[3] == pad[2] ? 16'sd0 : pad[3] ? speed : -speed;
        wire signed [15:0] dy = pad[1] == pad[0] ? 16'sd0 : pad[1] ? speed : -speed;
        assign tick[n] = held && rest == '0;
        always_ff @(posedge clk)
            if (reset || !held) begin
                rest <= '0;
                given <= '0;
            end else if (tick[n]) begin
                rest <= RW'(REST - 1);
                if (given != 4'd12) given <= given + 4'd1;
            end else rest <= rest - 1'b1;
        wire mouse = n == 0 && mouse_valid;
        always_ff @(posedge clk) begin
            pointer_move[n] <= !reset && (tick[n] || mouse);
            pointer_dx[16 * n +: 16] <= (tick[n] ? dx : 16'sd0) + (mouse ? mouse_dx : 16'sd0);
            pointer_dy[16 * n +: 16] <= (tick[n] ? dy : 16'sd0) + (mouse ? mouse_dy : 16'sd0);
            pointer_buttons[2 * n +: 2] <= reset ? 2'd0 :
                pad[5:4] | {2{pad[7]}} | (n == 0 ? mouse_held : 2'd0);
        end
    end
    always_ff @(posedge clk)
        if (reset) mouse_held <= 2'd0;
        else if (mouse_valid) mouse_held <= mouse_buttons;
endmodule
