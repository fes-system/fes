// SPDX-License-Identifier: GPL-3.0-or-later
// The CDI 490's slave processor as the 68070 meets it: the MC68HC05i8's host
// interface (cdi_hc05i8_host) with a stand-in for the microcontroller's
// program behind it. The program itself is not public; what is here is what
// the 490's system ROM asks of it and what Philips' pointing-device document
// says a device sends. See ../README.md.
//
// Channels, by the ROM's drivers: A and B carry a pointing device each to
// the host (B is the one its `ptr` device and its shell use, so the first
// pointer port is channel B and the second channel A), C carries commands and their replies, D is the CD drive's and is
// passed out on `drive_*` untouched.
//
//   - Everything the host writes on A, B and C is taken at once. On C a
//     byte hF0-hFF is a query and is answered; nothing else is acted on.
//     The front display and the keys are not here.
//   - A pointing device is a relative coordinate or an absolute coordinate
//     device, as `pointer_relative` says for each port. Relative, Philips' format:
//       1 bt1 bt2 Y7 Y6 X7 X6 | 0 X5-X0 | 0 Y5-Y0
//     each packet the movement since the last, two's complement, right and
//     down positive. The ROM's driver reads four bytes of every device and
//     takes a packet as relative when bit 7 of the fourth is clear, so a zero
//     follows the three. It adds the movement to its own position, which the
//     program can set, and keeps it on the picture.
//   - Absolute, Philips' format:
//       1 bt1 bt2 X9 X8 X7 X6 | 0 pd 0 Y9 Y8 Y7 Y6 | 0 X5-X0 | 0 Y5-Y0
//     with pd, pen down, for a pointer that is on the picture. The ROM's
//     driver takes a packet as absolute when bit 7 of its fourth byte is
//     set. The document gives a device's bytes seven bits, so that bit is
//     taken to be the slave's mark and is set here.
//   - A packet or a reply is four bytes, put in the FIFO in four clocks and
//     only when the FIFO is empty: the ROM's handlers read a whole one
//     without looking at the status.
//
// CHOICE, all of it guided by the ROM alone:
//   - A reply is hA5, the query, a value, zero. The value is 2 for hF6 with
//     `pal` and 1 without: the ROM takes 2 as 50 Hz at 30 MHz and anything
//     else as 60 Hz at 30.2097 MHz. For hF0 it is h50: the ROM's test prints
//     it as the IKAT's release number and the CDI 470 service manual's
//     example there is "IKAT: 50 = VERSION 5.0". Every other query's value
//     is zero.
//   - A relative device's packet is sent when it has moved or a button has
//     changed, the host has set that channel's interrupt mask, and 750000
//     clocks have passed since its last one: 40 a second at 30 MHz, the
//     document's rate at 1200 baud. Movement not yet sent is added up; what
//     one packet cannot carry (more than 127 either way) goes in the next. A
//     press shorter than that rest is still sent. Movement while the mask
//     is clear is lost, as it is to a player not listening.
//   - An absolute device's is sent when its state has changed, the mask is
//     set, and 2^20 clocks have passed since its last one, about 29 a second
//     at 30 MHz. Off the picture the position
//     sent is the last one that was on it, so only a button or pen-down
//     change makes a packet, as the document asks of a device. After
//     reset the host is taken to know a pointer off the picture at the top
//     left with no button pressed, so nothing is sent until that changes.
//   - A query that arrives while a reply waits replaces it.
//   - The ROM's boot code reads four bytes of a reply and its driver three;
//     four are sent, and the driver's interrupt handler reads the fourth as
//     a packet of a kind it does not know and drops it.
//   - Pointer coordinates are the top ten bits of the sixteen.
//   - h88 on C asks for the player to be reset: `reset_request` is high for
//     a clock. The ROM's "Fatal System Error; rebooting system" path, which
//     the kernel's F$Panic reaches when the last process ends, sends it and
//     then branches to itself; the CDI 605's technical document says that
//     routine resets the player. Other bytes below hF0 are still not acted on.
module cdi_slave (
    input  logic        clk,
    input  logic        reset,

    input  logic        cs,
    input  logic        we,
    input  logic [3:0]  rs,
    input  logic [7:0]  wdata,
    output logic        ack,
    output logic [7:0]  rdata,
    output logic        irq,

    input  logic        pal,               // the player's video standard

    // Two pointers, as fes.pointer.absolute gives them: port n is bits
    // [16n +: 16] of x and y, [2n +: 2] of buttons ({secondary, primary}).
    input  logic [31:0] pointer_x, pointer_y,
    input  logic [3:0]  pointer_buttons,
    input  logic [1:0]  pointer_offscreen,
    // Or a relative device on port n: its movement for a clock, right and
    // down positive, [16n +: 16] of dx and dy; the buttons are as above.
    input  logic [1:0]  pointer_relative,
    input  logic [1:0]  pointer_move,
    input  logic signed [31:0] pointer_dx, pointer_dy,

    // Channel D, the CD drive's, from the microcontroller's side.
    input  logic        drive_send,
    input  logic [7:0]  drive_wdata,
    output logic        drive_sent, drive_ready,
    output logic [7:0]  drive_rdata,
    input  logic        drive_take,

    output logic        reset_request      // the host asked for the player to be reset
);
    logic [3:0] send, sent, ready, take;
    logic [1:0] host_mask;
    logic [3:0] unused_full;
    logic [1:0] unused_mask;
    logic [7:0] to_host [4], from_host [4];
    logic       cleared;
    cdi_hc05i8_host host (
        .clk, .reset, .cs, .we, .rs, .wdata, .ack, .rdata, .irq,
        .mcu_send(send), .mcu_wdata(to_host), .mcu_full(unused_full), .mcu_sent(sent),
        .mcu_ready(ready), .mcu_rdata(from_host), .mcu_take(take),
        .mcu_status_read(4'd0), .mcu_imod(1'b1), .mcu_mask(4'd0),
        .mcu_host_mask({unused_mask, host_mask}), .mcu_cleared(cleared)
    );
    assign drive_sent = sent[3];
    assign drive_ready = ready[3];
    assign drive_rdata = from_host[3];

    // What each pointer port would send now.
    typedef struct packed {
        logic       pen;
        logic [1:0] buttons;
        logic [9:0] x, y;
    } pointer_t;
    pointer_t        now [2], told [2];    // told: what the host last had
    logic signed [11:0] left_x [2], left_y [2];   // a relative device's movement not yet sent
    logic signed [7:0]  step_x [2], step_y [2];   // what of it the next packet carries
    logic [1:0]      pressed [2];          // its buttons pressed and not yet told
    logic [19:0]     rest [2];             // clocks until the port may send again
    logic [1:0]      due;
    logic            port;                 // the pointer port that sends next, the first before the second
    assign port = !(due[0] && sent[1]);
    // Movement added up, at most 2047 either way, and what a packet carries of it.
    function automatic logic signed [11:0] added(input logic signed [11:0] a, input logic signed [15:0] b);
        logic signed [16:0] sum;
        sum = 17'(a) + 17'(b);
        return sum > 17'sd2047 ? 12'sd2047 : sum < -17'sd2047 ? -12'sd2047 : 12'(sum);
    endfunction
    function automatic logic signed [7:0] carried(input logic signed [11:0] a);
        return a > 12'sd127 ? 8'sd127 : a < -12'sd127 ? -8'sd127 : 8'(a);
    endfunction
    always_comb for (int n = 0; n < 2; ++n) begin
        step_x[n] = carried(left_x[n]);
        step_y[n] = carried(left_y[n]);
        if (pointer_relative[n]) now[n] = '{pen: 1'b0, buttons: pointer_buttons[2 * n +: 2] | pressed[n], x: '0, y: '0};
        else now[n] = '{pen: !pointer_offscreen[n], buttons: pointer_buttons[2 * n +: 2],
                        x: pointer_offscreen[n] ? told[n].x : pointer_x[16 * n + 6 +: 10],
                        y: pointer_offscreen[n] ? told[n].y : pointer_y[16 * n + 6 +: 10]};
        due[n] = host_mask[1 - n] && rest[n] == 20'd0 &&
                 (now[n] != told[n] || left_x[n] != '0 || left_y[n] != '0);
    end

    logic       query_waiting;
    logic [7:0] query;
    logic       sending;
    logic [1:0] channel, index;
    logic [7:0] packet [4];

    always_comb begin
        send = 4'd0;
        send[channel] = sending;
        send[3] = drive_send;
        for (int n = 0; n < 3; ++n) to_host[n] = packet[index];
        to_host[3] = drive_wdata;
        take = {drive_take, ready[2:0]};
    end

    always_ff @(posedge clk) begin
        for (int n = 0; n < 2; ++n) begin
            if (rest[n] != 20'd0) rest[n] <= rest[n] - 20'd1;
            if (pointer_relative[n] && host_mask[1 - n]) begin
                pressed[n] <= (pressed[n] | pointer_buttons[2 * n +: 2]) & ~told[n].buttons;
                if (pointer_move[n]) begin
                    left_x[n] <= added(left_x[n], pointer_dx[16 * n +: 16]);
                    left_y[n] <= added(left_y[n], pointer_dy[16 * n +: 16]);
                end
            end else begin
                pressed[n] <= 2'd0;
                left_x[n] <= '0;
                left_y[n] <= '0;
            end
        end

        reset_request <= ready[2] && from_host[2] == 8'h88;
        if (ready[2] && from_host[2] >= 8'hf0) begin
            query_waiting <= 1'b1;
            query <= from_host[2];
        end

        if (sending) begin
            index <= index + 2'd1;
            if (index == 2'd3) sending <= 1'b0;
        end else if (query_waiting && sent[2]) begin
            query_waiting <= 1'b0;
            packet <= '{8'ha5, query, query == 8'hf6 ? (pal ? 8'd2 : 8'd1) : query == 8'hf0 ? 8'h50 : 8'd0, 8'd0};
            channel <= 2'd2;
            index <= 2'd0;
            sending <= 1'b1;
        end else if (due[port] && sent[{1'b0, !port}]) begin
            if (pointer_relative[port]) begin
                packet <= '{{2'b01, now[port].buttons[0], now[port].buttons[1], step_y[port][7:6], step_x[port][7:6]},
                            {2'b00, step_x[port][5:0]},
                            {2'b00, step_y[port][5:0]},
                            8'h00};
                pressed[port] <= 2'd0;
                left_x[port] <= added(left_x[port] - 12'(step_x[port]), pointer_move[port] ? pointer_dx[16 * port +: 16] : 16'sd0);
                left_y[port] <= added(left_y[port] - 12'(step_y[port]), pointer_move[port] ? pointer_dy[16 * port +: 16] : 16'sd0);
            end else
                packet <= '{{2'b01, now[port].buttons[0], now[port].buttons[1], now[port].x[9:6]},
                            {2'b00, now[port].pen, 1'b0, now[port].y[9:6]},
                            {2'b00, now[port].x[5:0]},
                            {2'b10, now[port].y[5:0]}};
            channel <= {1'b0, !port};
            index <= 2'd0;
            sending <= 1'b1;
            told[port] <= now[port];
            rest[port] <= pointer_relative[port] ? 20'd749999 : '1;
        end

        if (reset || cleared) begin
            sending <= 1'b0;
            query_waiting <= 1'b0;
        end
        if (reset) begin
            told[0] <= '0;
            told[1] <= '0;
            for (int n = 0; n < 2; ++n) begin
                rest[n] <= 20'd0;
                pressed[n] <= 2'd0;
                left_x[n] <= '0;
                left_y[n] <= '0;
            end
            index <= 2'd0;
            channel <= 2'd0;
            reset_request <= 1'b0;
        end
    end
endmodule
