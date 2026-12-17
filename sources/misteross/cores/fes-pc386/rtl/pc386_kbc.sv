// SPDX-License-Identifier: MIT
`include "fes_computer.vh"

// 8042 keyboard controller with a PS/2 keyboard and aux mouse
// (docs/pc386-machine-design.md, "8042 keyboard controller").
//
// An RTL state machine, not a microcontroller. 60h is data, 64h status and
// command. The command byte is controller RAM byte 0; commands 20h-3Fh read
// and 60h-7Fh write the 32-byte RAM. A20 is output port bit 1; driving output
// bit 0 low (D1 or an F0h-FEh pulse) requests a CPU reset. IBF is set by a
// write and cleared on the next clock, once its effect (A20 included) is in
// place. Controller responses are immediate. A device byte is delivered only
// one PS/2 byte time (BYTE_US) after the guest last read 60h or wrote a
// device, as a PS/2 link paces it. With XLAT set, keyboard bytes are
// translated from set 2 to set 1 with the standard 8042 table, an F0h prefix
// setting bit 7 of the next byte. The host's keys (pc386_key_events) turn
// fes.keyboard.events' presses and releases into the keyboard's set 2 codes,
// with the typematic byte the guest last sent the keyboard. A mouse packet is
// taken on the clock mouse_valid and mouse_ready are both high.
module pc386_kbc #(
    parameter integer US_N = 1,          // 1 MHz as N/D of the system clock
    parameter integer US_D = 100,
    parameter integer BYTE_US = 1000,
    parameter integer BAT_US = 5000,
    parameter integer MOUSE_DY_DOWN = 1  // the host's dy is screen-down positive
) (
    input wire clk, reset,
    input wire access, write, a2,        // a2: 0 port 60h, 1 port 64h
    input wire [7:0] wdata,
    output reg [7:0] rdata,
    output wire irq1, irq12,
    output wire a20,
    output reg cpu_reset,                // one clock
    // fes.keyboard.events: an event is taken on the clock key_event_valid and
    // key_event_accept are both high, and key_event_queued says in the next
    // clock whether it has bytes to deliver; key_event_status is
    // {dropped, delivered}
    input wire key_event_valid,
    input wire [7:0] key_event_code,
    input wire key_event_press,
    output wire key_event_accept, key_event_queued,
    output wire [11:0] key_event_status,
    // fes.mouse.relative packets
    input wire mouse_valid,
    input wire signed [7:0] mouse_dx, mouse_dy,
    input wire [1:0] mouse_buttons,      // bit 0 left, bit 1 right
    output wire mouse_ready
);
    wire us_tick;
    pc386_rate #(.N(US_N), .D(US_D)) us_rate (.clk(clk), .reset(reset), .tick(us_tick));
    wire move_ready;
    assign mouse_ready = !reset && move_ready;

    // Controller state. The command byte is in flip-flops; RAM bytes 1-31 are
    // an MLAB with one write and one read, and a byte not written since reset
    // reads as zero (ram_written), as a cleared RAM would.
    reg [7:0] command;
    (* ramstyle = "MLAB" *) reg [7:0] ram [0:31];
    reg [31:0] ram_written;
    reg obf, aux_obf, ibf, last_command;
    reg [7:0] output_byte;
    reg [1:0] output_port;               // bit 1 A20, bit 0 CPU running
    reg [2:0] pending;
    localparam NONE = 3'd0, WRITE_RAM = 3'd1, WRITE_OUTPUT = 3'd2, WRITE_KEYBOARD_BUFFER = 3'd3,
               WRITE_AUX_BUFFER = 3'd4, WRITE_AUX = 3'd5;
    reg [4:0] pending_index;
    wire [7:0] ram_byte = wdata[4:0] == 5'd0 ? command : ram_written[wdata[4:0]] ? ram[wdata[4:0]] : 8'h00;
    wire ram_store = !reset && access && write && !a2 && pending == WRITE_RAM;
    always @(posedge clk) if (ram_store) ram[pending_index] <= wdata;
    reg response_valid, response_aux;
    reg [7:0] response;
    reg [15:0] pace;
    reg break_prefix;
    assign a20 = output_port[1];
    assign irq1 = obf && !aux_obf && command[0];
    assign irq12 = obf && aux_obf && command[1];

    // Devices
    reg keyboard_rx, aux_rx;
    reg [7:0] device_byte;
    wire keyboard_valid, aux_valid;
    wire [7:0] keyboard_byte, aux_byte;
    reg keyboard_take, aux_take;
    wire key_valid, key_ready, key_scanning, key_last, key_complete, key_cancel;
    wire key_press, key_repeat, complete_press, complete_repeat;
    wire [7:0] key_code;
    wire [6:0] typematic;
    pc386_key_events host_keys (
        .clk(clk), .reset(reset), .us_tick(us_tick),
        .event_valid(key_event_valid), .event_code(key_event_code), .event_press(key_event_press),
        .event_accept(key_event_accept), .event_queued(key_event_queued), .status(key_event_status), .typematic(typematic),
        .key_valid(key_valid), .key_code(key_code), .key_last(key_last),
        .key_press(key_press), .key_repeat(key_repeat),
        .key_ready(key_ready), .key_scanning(key_scanning), .key_complete(key_complete),
        .complete_press(complete_press), .complete_repeat(complete_repeat), .key_cancel(key_cancel)
    );
    pc386_ps2_keyboard #(.BAT_US(BAT_US)) keyboard (
        .clk(clk), .reset(reset), .us_tick(us_tick),
        .rx_valid(keyboard_rx), .rx_byte(device_byte),
        .tx_valid(keyboard_valid), .tx_byte(keyboard_byte), .tx_take(keyboard_take),
        .key_valid(key_valid), .key_code(key_code), .key_last(key_last),
        .key_press(key_press), .key_repeat(key_repeat),
        .key_ready(key_ready), .key_complete(key_complete),
        .complete_press(complete_press), .complete_repeat(complete_repeat), .key_cancel(key_cancel),
        .typematic(typematic), .scanning(key_scanning)
    );
    pc386_ps2_mouse #(.DY_DOWN(MOUSE_DY_DOWN)) mouse (
        .clk(clk), .reset(reset), .us_tick(us_tick),
        .rx_valid(aux_rx), .rx_byte(device_byte),
        .tx_valid(aux_valid), .tx_byte(aux_byte), .tx_take(aux_take),
        .move_valid(mouse_valid), .move_dx(mouse_dx), .move_dy(mouse_dy), .move_buttons(mouse_buttons),
        .move_ready(move_ready)
    );

    function automatic [7:0] translate(input [7:0] code);
        reg [7:0] table_value;
        case (code)
            8'h00: table_value = 8'hff; 8'h01: table_value = 8'h43; 8'h02: table_value = 8'h41; 8'h03: table_value = 8'h3f;
            8'h04: table_value = 8'h3d; 8'h05: table_value = 8'h3b; 8'h06: table_value = 8'h3c; 8'h07: table_value = 8'h58;
            8'h08: table_value = 8'h64; 8'h09: table_value = 8'h44; 8'h0a: table_value = 8'h42; 8'h0b: table_value = 8'h40;
            8'h0c: table_value = 8'h3e; 8'h0d: table_value = 8'h0f; 8'h0e: table_value = 8'h29; 8'h0f: table_value = 8'h59;
            8'h10: table_value = 8'h65; 8'h11: table_value = 8'h38; 8'h12: table_value = 8'h2a; 8'h13: table_value = 8'h70;
            8'h14: table_value = 8'h1d; 8'h15: table_value = 8'h10; 8'h16: table_value = 8'h02; 8'h17: table_value = 8'h5a;
            8'h18: table_value = 8'h66; 8'h19: table_value = 8'h71; 8'h1a: table_value = 8'h2c; 8'h1b: table_value = 8'h1f;
            8'h1c: table_value = 8'h1e; 8'h1d: table_value = 8'h11; 8'h1e: table_value = 8'h03; 8'h1f: table_value = 8'h5b;
            8'h20: table_value = 8'h67; 8'h21: table_value = 8'h2e; 8'h22: table_value = 8'h2d; 8'h23: table_value = 8'h20;
            8'h24: table_value = 8'h12; 8'h25: table_value = 8'h05; 8'h26: table_value = 8'h04; 8'h27: table_value = 8'h5c;
            8'h28: table_value = 8'h68; 8'h29: table_value = 8'h39; 8'h2a: table_value = 8'h2f; 8'h2b: table_value = 8'h21;
            8'h2c: table_value = 8'h14; 8'h2d: table_value = 8'h13; 8'h2e: table_value = 8'h06; 8'h2f: table_value = 8'h5d;
            8'h30: table_value = 8'h69; 8'h31: table_value = 8'h31; 8'h32: table_value = 8'h30; 8'h33: table_value = 8'h23;
            8'h34: table_value = 8'h22; 8'h35: table_value = 8'h15; 8'h36: table_value = 8'h07; 8'h37: table_value = 8'h5e;
            8'h38: table_value = 8'h6a; 8'h39: table_value = 8'h72; 8'h3a: table_value = 8'h32; 8'h3b: table_value = 8'h24;
            8'h3c: table_value = 8'h16; 8'h3d: table_value = 8'h08; 8'h3e: table_value = 8'h09; 8'h3f: table_value = 8'h5f;
            8'h40: table_value = 8'h6b; 8'h41: table_value = 8'h33; 8'h42: table_value = 8'h25; 8'h43: table_value = 8'h17;
            8'h44: table_value = 8'h18; 8'h45: table_value = 8'h0b; 8'h46: table_value = 8'h0a; 8'h47: table_value = 8'h60;
            8'h48: table_value = 8'h6c; 8'h49: table_value = 8'h34; 8'h4a: table_value = 8'h35; 8'h4b: table_value = 8'h26;
            8'h4c: table_value = 8'h27; 8'h4d: table_value = 8'h19; 8'h4e: table_value = 8'h0c; 8'h4f: table_value = 8'h61;
            8'h50: table_value = 8'h6d; 8'h51: table_value = 8'h73; 8'h52: table_value = 8'h28; 8'h53: table_value = 8'h74;
            8'h54: table_value = 8'h1a; 8'h55: table_value = 8'h0d; 8'h56: table_value = 8'h62; 8'h57: table_value = 8'h6e;
            8'h58: table_value = 8'h3a; 8'h59: table_value = 8'h36; 8'h5a: table_value = 8'h1c; 8'h5b: table_value = 8'h1b;
            8'h5c: table_value = 8'h75; 8'h5d: table_value = 8'h2b; 8'h5e: table_value = 8'h63; 8'h5f: table_value = 8'h76;
            8'h60: table_value = 8'h55; 8'h61: table_value = 8'h56; 8'h62: table_value = 8'h77; 8'h63: table_value = 8'h78;
            8'h64: table_value = 8'h79; 8'h65: table_value = 8'h7a; 8'h66: table_value = 8'h0e; 8'h67: table_value = 8'h7b;
            8'h68: table_value = 8'h7c; 8'h69: table_value = 8'h4f; 8'h6a: table_value = 8'h7d; 8'h6b: table_value = 8'h4b;
            8'h6c: table_value = 8'h47; 8'h6d: table_value = 8'h7e; 8'h6e: table_value = 8'h7f; 8'h6f: table_value = 8'h6f;
            8'h70: table_value = 8'h52; 8'h71: table_value = 8'h53; 8'h72: table_value = 8'h50; 8'h73: table_value = 8'h4c;
            8'h74: table_value = 8'h4d; 8'h75: table_value = 8'h48; 8'h76: table_value = 8'h01; 8'h77: table_value = 8'h45;
            8'h78: table_value = 8'h57; 8'h79: table_value = 8'h4e; 8'h7a: table_value = 8'h51; 8'h7b: table_value = 8'h4a;
            8'h7c: table_value = 8'h37; 8'h7d: table_value = 8'h49; 8'h7e: table_value = 8'h46; 8'h7f: table_value = 8'h54;
            8'h83: table_value = 8'h41; 8'h84: table_value = 8'h54;
            default: table_value = code;  // 80h-FFh pass through
        endcase
        translate = table_value;
    endfunction

    always @* begin
        rdata = a2 ? {2'b00, aux_obf, 1'b1, last_command, command[2], ibf, obf} : output_byte;
    end

    wire paced = pace == 0;
    always @(posedge clk) begin
        cpu_reset <= 0;
        keyboard_rx <= 0;
        aux_rx <= 0;
        keyboard_take <= 0;
        aux_take <= 0;
        if (reset) begin
            ram_written <= 0;
            // Keyboard interface and both interrupts enabled, aux disabled, XLAT.
            command <= 8'h63;
            obf <= 0; aux_obf <= 0; ibf <= 0; last_command <= 1;
            output_byte <= 0; output_port <= 2'b11;
            pending <= NONE; pending_index <= 0;
            response_valid <= 0; response_aux <= 0; response <= 0;
            pace <= 0; break_prefix <= 0; device_byte <= 0;
        end else begin
            if (us_tick && pace != 0) pace <= pace - 1'b1;
            ibf <= 0;

            // Output buffer: a controller response first, then paced device bytes.
            if (!obf && !keyboard_take && !aux_take) begin
                if (response_valid) begin
                    output_byte <= response;
                    aux_obf <= response_aux;
                    obf <= 1;
                    response_valid <= 0;
                end else if (paced && keyboard_valid && !command[4]) begin
                    keyboard_take <= 1;
                    if (command[6] && keyboard_byte == 8'hf0) break_prefix <= 1;
                    else begin
                        output_byte <= command[6] ? translate(keyboard_byte) | {break_prefix, 7'b0} : keyboard_byte;
                        break_prefix <= 0;
                        aux_obf <= 0;
                        obf <= 1;
                    end
                end else if (paced && aux_valid && !command[5]) begin
                    aux_take <= 1;
                    output_byte <= aux_byte;
                    aux_obf <= 1;
                    obf <= 1;
                end
            end

            if (access && !write && !a2) begin
                obf <= 0;
                aux_obf <= 0;
                pace <= 16'(BYTE_US);
            end

            if (access && write) begin
                ibf <= 1;
                last_command <= a2;
                if (a2) begin
                    pending <= NONE;
                    casez (wdata)
                        8'b001?????: begin response <= ram_byte; response_aux <= 0; response_valid <= 1; end
                        8'b011?????: begin pending <= WRITE_RAM; pending_index <= wdata[4:0]; end
                        8'ha7: command[5] <= 1;
                        8'ha8: command[5] <= 0;
                        8'ha9, 8'hab, 8'he0: begin response <= 8'h00; response_aux <= 0; response_valid <= 1; end
                        8'haa: begin response <= 8'h55; response_aux <= 0; response_valid <= 1; command[2] <= 1; end
                        8'had: command[4] <= 1;
                        8'hae: command[4] <= 0;
                        8'hc0: begin response <= 8'h80; response_aux <= 0; response_valid <= 1; end
                        8'hd0: begin
                            response <= {2'b00, irq12, irq1, 2'b00, output_port};
                            response_aux <= 0; response_valid <= 1;
                        end
                        8'hd1: pending <= WRITE_OUTPUT;
                        8'hd2: pending <= WRITE_KEYBOARD_BUFFER;
                        8'hd3: pending <= WRITE_AUX_BUFFER;
                        8'hd4: pending <= WRITE_AUX;
                        8'hdd: output_port[1] <= 0;
                        8'hdf: output_port[1] <= 1;
                        8'b1111????: if (!wdata[0]) cpu_reset <= 1;
                        default: begin end  // unknown commands are ignored
                    endcase
                end else begin
                    pending <= NONE;
                    case (pending)
                        WRITE_RAM: begin
                            if (pending_index == 5'd0) command <= wdata;
                            ram_written[pending_index] <= 1;
                        end
                        WRITE_OUTPUT: begin
                            output_port <= wdata[1:0];
                            if (!wdata[0]) cpu_reset <= 1;
                        end
                        WRITE_KEYBOARD_BUFFER: begin response <= wdata; response_aux <= 0; response_valid <= 1; end
                        WRITE_AUX_BUFFER: begin response <= wdata; response_aux <= 1; response_valid <= 1; end
                        WRITE_AUX: begin
                            device_byte <= wdata;
                            aux_rx <= 1;
                            command[5] <= 0;
                            pace <= 16'(BYTE_US);
                        end
                        default: begin
                            // A data byte with no command pending goes to the
                            // keyboard and enables its interface.
                            device_byte <= wdata;
                            keyboard_rx <= 1;
                            command[4] <= 0;
                            pace <= 16'(BYTE_US);
                        end
                    endcase
                end
            end
        end
    end
endmodule

// 16-byte FIFO for the PS/2 devices' bytes to the controller.
module pc386_ps2_fifo (
    input wire clk, clear,             // clear empties it before this clock's push
    input wire push,
    input wire push_last,              // the last byte of a host key's sequence
    input wire push_key_press,         // of a typematic key's press
    input wire push_key_repeat,        // of a repeat
    input wire [7:0] push_byte,
    input wire pop,
    output wire valid,
    output wire [7:0] head,
    output wire head_last,
    output wire head_key_press,
    output wire head_key_repeat,
    output wire [4:0] space
);
    // One entry a byte, written at one address a clock, so it is an MLAB:
    // {key_repeat, key_press, last, byte}.
    (* ramstyle = "MLAB" *) reg [10:0] entries [0:15];
    reg [3:0] read_at, write_at;
    reg [4:0] count;
    // A byte pushed with the clear (a reset's ACK) is kept, at slot 0.
    wire store = push && (clear || count != 16);
    wire [3:0] store_at = clear ? 4'd0 : write_at;
    assign valid = count != 0;
    assign {head_key_repeat, head_key_press, head_last, head} = entries[read_at];
    assign space = 5'd16 - count;
    always @(posedge clk) begin
        if (store) entries[store_at] <= {push_key_repeat, push_key_press, push_last, push_byte};
        if (clear) begin
            read_at <= 0;
            write_at <= {3'b0, push};
            count <= {4'b0, push};
        end else begin
            if (push && count != 16) write_at <= write_at + 1'b1;
            if (pop && count != 0) read_at <= read_at + 1'b1;
            count <= count + {4'b0, push && count != 16} - {4'b0, pop && count != 0};
        end
    end
endmodule

// PS/2 keyboard: commands from the controller, set 2 codes from the host.
// FF resets and reports BAT completion (AAh) BAT_US later (a recorded
// deviation from the half second some keyboards took). F0 accepts only set 2:
// asking for 1 or 3 is acknowledged and ignored. ED is acknowledged; the
// host's LEDs are not driven. F3's byte is the host keys' typematic delay
// and rate; FF, F5 and F6 restore the default 2Bh (500 ms, 10.9 per second),
// stop the repeat and empty the output buffer (key_cancel, in the clock the
// FIFO is cleared), and F5 disables scanning where F6 and FF enable it, as
// Bochs's keyboard does.
// Unknown commands get FEh.
module pc386_ps2_keyboard #(
    parameter integer BAT_US = 5000
) (
    input wire clk, reset, us_tick,
    input wire rx_valid,
    input wire [7:0] rx_byte,
    output wire tx_valid,
    output wire [7:0] tx_byte,
    input wire tx_take,
    input wire key_valid,
    input wire [7:0] key_code,
    input wire key_last,
    input wire key_press,
    input wire key_repeat,
    output wire key_ready,             // a byte is taken while valid and ready
    output wire key_complete,          // a sequence's last byte goes to the 8042
    output wire complete_press,
    output wire complete_repeat,
    output reg key_cancel,
    output reg [6:0] typematic,
    output reg scanning
);
    reg [1:0] argument;                  // 1 LEDs, 2 scan-code set, 3 typematic
    reg [7:0] last_sent;
    reg [15:0] bat;
    reg clear;
    reg [7:0] queue [0:2];
    wire [4:0] space;
    // One response of up to three bytes is pushed a byte per clock. Host
    // codes leave room for the largest response and wait while scanning is
    // disabled, a response is pending, or BAT is running.
    reg [1:0] pushing;
    // Require four free slots before accepting a host byte, leaving three
    // for a command reply after the key is queued.
    assign key_ready = pushing == 0 && !rx_valid && !clear && bat == 0 && scanning && space >= 4;
    wire key_push = key_valid && key_ready;
    wire push = (pushing != 0 && space != 0) || key_push;
    wire [7:0] push_byte = pushing != 0 ? queue[3 - pushing] : key_code;
    wire fifo_key_last, fifo_key_press, fifo_key_repeat;
    assign key_complete = tx_take && fifo_key_last;
    assign complete_press = fifo_key_press;
    assign complete_repeat = fifo_key_repeat;
    wire clear_command = rx_valid && argument == 0 &&
                         (rx_byte == 8'hff || rx_byte == 8'hf6 || rx_byte == 8'hf5);
    wire key_last_push = pushing == 0 && key_push && key_last;
    pc386_ps2_fifo fifo (.clk(clk), .clear(clear || reset), .push(push),
                         .push_last(key_last_push), .push_byte(push_byte),
                         .push_key_press(key_last_push && key_press),
                         .push_key_repeat(key_last_push && key_repeat),
                         .pop(tx_take), .valid(tx_valid), .head(tx_byte), .head_last(fifo_key_last),
                         .head_key_press(fifo_key_press), .head_key_repeat(fifo_key_repeat), .space(space));

    task automatic respond(input [1:0] count, input [7:0] first, input [7:0] second, input [7:0] third);
        queue[0] <= count == 3 ? first : count == 2 ? 8'h00 : 8'h00;
        queue[1] <= count == 3 ? second : count == 2 ? first : 8'h00;
        queue[2] <= count == 3 ? third : count == 2 ? second : first;
        pushing <= count;
    endtask

    always @(posedge clk) begin
        clear <= 0;
        key_cancel <= 0;
        if (reset) begin
            scanning <= 1; argument <= 0; last_sent <= 8'hfa; bat <= 0; pushing <= 0; typematic <= 7'h2b;
        end else begin
            if (pushing != 0 && space != 0) pushing <= pushing - 1'b1;
            if (tx_take) last_sent <= tx_byte;
            if (clear_command) key_cancel <= 1;
            if (bat != 0 && us_tick) begin
                bat <= bat - 1'b1;
                if (bat == 1) respond(2'd1, 8'haa, 8'h00, 8'h00);
            end
            if (rx_valid) begin
                argument <= 0;
                if (argument == 2 && rx_byte == 8'h00) respond(2'd2, 8'hfa, 8'h02, 8'h00);
                else if (argument != 0) begin
                    if (argument == 3) typematic <= rx_byte[6:0];
                    respond(2'd1, 8'hfa, 8'h00, 8'h00);
                end else case (rx_byte)
                    8'hff: begin
                        clear <= 1;
                        scanning <= 1;
                        typematic <= 7'h2b;
                        respond(2'd1, 8'hfa, 8'h00, 8'h00);
                        bat <= 16'(BAT_US);
                    end
                    8'hfe: respond(2'd1, last_sent, 8'h00, 8'h00);
                    8'hf6, 8'hf5: begin
                        clear <= 1;
                        scanning <= rx_byte == 8'hf6;
                        typematic <= 7'h2b;
                        respond(2'd1, 8'hfa, 8'h00, 8'h00);
                    end
                    8'hf4: begin scanning <= 1; respond(2'd1, 8'hfa, 8'h00, 8'h00); end
                    8'hf3: begin argument <= 3; respond(2'd1, 8'hfa, 8'h00, 8'h00); end
                    8'hed: begin argument <= 1; respond(2'd1, 8'hfa, 8'h00, 8'h00); end
                    8'hf0: begin argument <= 2; respond(2'd1, 8'hfa, 8'h00, 8'h00); end
                    8'hf2: respond(2'd3, 8'hfa, 8'hab, 8'h83);
                    8'hee: respond(2'd1, 8'hee, 8'h00, 8'h00);
                    default: respond(2'd1, 8'hfe, 8'h00, 8'h00);
                endcase
            end
        end
    end
endmodule

// PS/2 aux mouse: two buttons, ID 00h, stream mode by default. Host movement
// accumulates in quarter counts, scaled by 2^(resolution-2), and is carried
// into the next packet beyond +-255 and below one count, so the guest receives
// exactly the host's sum; the overflow bits stay zero. 2:1 scaling applies the
// PS/2 table to stream packets. Wrap mode echoes every byte but ECh and FFh.
// A host packet is taken on a clock move_valid and move_ready are both high.
// A button change that arrives while streaming, before the last one has been
// reported, sends that pending packet at once when it fits. If the guest does
// not drain the FIFO within BUTTON_WAIT_US, the latest button state is merged
// instead, so a stuck guest cannot hold the runtime's input acknowledgement.
module pc386_ps2_mouse #(
    parameter integer DY_DOWN = 1,
    parameter integer BUTTON_WAIT_US = 50000
) (
    input wire clk, reset, us_tick,
    input wire rx_valid,
    input wire [7:0] rx_byte,
    output wire tx_valid,
    output wire [7:0] tx_byte,
    input wire tx_take,
    input wire move_valid,
    input wire signed [7:0] move_dx, move_dy,
    input wire [1:0] move_buttons,
    output wire move_ready
);
    reg enabled, remote, wrap, scaling;
    reg [1:0] resolution;
    reg [7:0] sample_rate;
    reg [2:0] sample_rate_idx;
    reg [1:0] argument;                  // 1 sample rate, 2 resolution
    reg [7:0] last_sent;
    reg [1:0] buttons;
    reg buttons_changed;
    reg signed [19:0] x, y;              // quarter counts
    reg [16:0] sample_timer;
    reg [15:0] button_wait;
    reg [2:0] pushing;
    reg [7:0] queue [0:3];
    reg clear, read_data;
    wire [4:0] space;
    /* verilator lint_off PINCONNECTEMPTY */
    pc386_ps2_fifo fifo (.clk(clk), .clear(clear || reset), .push(pushing != 0), .push_byte(queue[0]),
                         .push_last(1'b0), .push_key_press(1'b0), .push_key_repeat(1'b0),
                         .pop(tx_take), .valid(tx_valid), .head(tx_byte), .head_last(), .head_key_press(),
                         .head_key_repeat(), .space(space));
    /* verilator lint_on PINCONNECTEMPTY */

    // This packet's counts: whole counts, clamped to +-255.
    // Truncate negative quarter-counts toward zero and keep any remainder for
    // a later packet.
    wire signed [17:0] whole_x = $signed(x[19:2]) + ((x[19] && x[1:0] != 2'b00) ? 18'sd1 : 18'sd0);
    wire signed [17:0] whole_y = $signed(y[19:2]) + ((y[19] && y[1:0] != 2'b00) ? 18'sd1 : 18'sd0);
    wire signed [8:0] report_x = (!whole_x[17] && |whole_x[16:8]) ? 9'sd255 :
                                 (whole_x[17] && !(&whole_x[16:8] && |whole_x[7:0])) ? -9'sd255 :
                                 whole_x[8:0];
    wire signed [8:0] report_y = (!whole_y[17] && |whole_y[16:8]) ? 9'sd255 :
                                 (whole_y[17] && !(&whole_y[16:8] && |whole_y[7:0])) ? -9'sd255 :
                                 whole_y[8:0];
    function automatic signed [8:0] scale21(input signed [8:0] value);
        // Keep the signed value throughout. Only the small magnitudes
        // need the nonlinear part of the PS/2 transfer function.
        case (value)
            9'sd1, 9'sd2: scale21 = 9'sd1;
            -9'sd1, -9'sd2: scale21 = -9'sd1;
            9'sd3, -9'sd3: scale21 = value;
            9'sd4: scale21 = 9'sd6;
            -9'sd4: scale21 = -9'sd6;
            9'sd5: scale21 = 9'sd9;
            -9'sd5: scale21 = -9'sd9;
            default: scale21 = (!value[8] && value[7]) ? 9'sd255 :
                               (value[8] && (!value[7] || value[6:0] == 7'd0)) ? -9'sd255 :
                               value <<< 1;
        endcase
    endfunction
    wire signed [8:0] sent_x = scaling && !read_data ? scale21(report_x) : report_x;
    wire signed [8:0] sent_y = scaling && !read_data ? scale21(report_y) : report_y;
    wire moved = report_x != 0 || report_y != 0 || buttons_changed;
    function automatic [2:0] encode_sample_rate(input [7:0] rate);
        // The PS/2 rates 10, 20, 40, 60, 80, 100 and 200 per second; others round down.
        encode_sample_rate = rate >= 8'd200 ? 3'd6 :
                             rate >= 8'd100 ? 3'd5 :
                             rate >= 8'd80  ? 3'd4 :
                             rate >= 8'd60  ? 3'd3 :
                             rate >= 8'd40  ? 3'd2 :
                             rate >= 8'd20  ? 3'd1 : 3'd0;
    endfunction
    reg [16:0] sample_us;
    always @* begin
        case (sample_rate_idx)
            3'd6: sample_us = 17'd5000;
            3'd5: sample_us = 17'd10000;
            3'd4: sample_us = 17'd12500;
            3'd3: sample_us = 17'd16667;
            3'd2: sample_us = 17'd25000;
            3'd1: sample_us = 17'd50000;
            default: sample_us = 17'd100000;
        endcase
    end

    task automatic respond(input [2:0] count, input [7:0] b0, input [7:0] b1, input [7:0] b2, input [7:0] b3);
        queue[0] <= b0;
        queue[1] <= b1;
        queue[2] <= b2;
        queue[3] <= b3;
        pushing <= count;
    endtask
    task automatic defaults;
        enabled <= 0; remote <= 0; scaling <= 0; resolution <= 2;
        sample_rate <= 8'd100; sample_rate_idx <= 3'd5;
    endtask
    wire [7:0] packet_head = {2'b00, sent_y[8], sent_x[8], 1'b1, 1'b0, buttons[1], buttons[0]};
    wire streaming = enabled && !remote && !wrap;
    wire flush_needed = move_valid && move_buttons != buttons && buttons_changed && streaming;
    wire flush_room = pushing == 0 && !rx_valid && space >= 7;
    wire flush_expired = button_wait >= 16'(BUTTON_WAIT_US);
    assign move_ready = !flush_needed || flush_room || flush_expired;
    wire accept = move_valid && move_ready;
    wire flush = accept && flush_needed && flush_room;
    wire stream_send = pushing == 0 && !rx_valid && !accept && space >= 7 &&
                       (read_data || (streaming && sample_timer == 0 && moved));
    wire send_packet = flush || stream_send;
    wire signed [11:0] raw_dx = $signed({{4{move_dx[7]}}, move_dx}) <<< resolution;
    wire signed [11:0] raw_dy = $signed({{4{move_dy[7]}}, move_dy}) <<< resolution;
    wire signed [11:0] delta_dy = DY_DOWN != 0 ? -raw_dy : raw_dy;
    wire signed [19:0] add_x = accept ? $signed({{8{raw_dx[11]}}, raw_dx}) : 20'sd0;
    wire signed [19:0] add_y = accept ? $signed({{8{delta_dy[11]}}, delta_dy}) : 20'sd0;
    wire signed [19:0] sub_x = send_packet ? $signed({{9{report_x[8]}}, report_x, 2'b00}) : 20'sd0;
    wire signed [19:0] sub_y = send_packet ? $signed({{9{report_y[8]}}, report_y, 2'b00}) : 20'sd0;

    always @(posedge clk) begin
        clear <= 0;
        if (reset) begin
            defaults(); wrap <= 0; argument <= 0; last_sent <= 8'hfa; buttons <= 0; buttons_changed <= 0;
            x <= 0; y <= 0; sample_timer <= 0; button_wait <= 0; pushing <= 0; read_data <= 0;
        end else begin
            if (pushing != 0) begin
                pushing <= pushing - 1'b1;
                queue[0] <= queue[1];
                queue[1] <= queue[2];
                queue[2] <= queue[3];
            end
            if (tx_take) last_sent <= tx_byte;
            if (us_tick && sample_timer != 0) sample_timer <= sample_timer - 1'b1;
            if (!flush_needed || flush_room || accept) button_wait <= 0;
            else if (us_tick && !flush_expired) button_wait <= button_wait + 1'b1;
            if (accept || send_packet) begin
                x <= x + add_x - sub_x;
                y <= y + add_y - sub_y;
            end
            if (accept) begin
                if (move_buttons != buttons) buttons_changed <= 1;
                buttons <= move_buttons;
            end
            // Flush a pending button edge on accept, or stream packets at the
            // sample rate (EB read_data reports once). Keep four FIFO slots
            // free for the largest command reply (E9).
            if (send_packet) begin
                respond(3'd3, packet_head, sent_x[7:0], sent_y[7:0], 8'h00);
                sample_timer <= sample_us;
            end
            if (stream_send) begin
                buttons_changed <= 0;
                read_data <= 0;
            end
            if (rx_valid) begin
                argument <= 0;
                if (wrap && rx_byte != 8'hec && rx_byte != 8'hff) respond(3'd1, rx_byte, 0, 0, 0);
                else if (argument == 1) begin
                    sample_rate <= rx_byte;
                    sample_rate_idx <= encode_sample_rate(rx_byte);
                    respond(3'd1, 8'hfa, 0, 0, 0);
                end
                else if (argument == 2) begin resolution <= rx_byte[1:0]; respond(3'd1, 8'hfa, 0, 0, 0); end
                else case (rx_byte)
                    8'hff: begin
                        clear <= 1; defaults(); wrap <= 0; x <= 0; y <= 0;
                        respond(3'd3, 8'hfa, 8'haa, 8'h00, 0);
                    end
                    8'hfe: respond(3'd1, last_sent, 0, 0, 0);
                    8'hf6: begin defaults(); respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hf5: begin enabled <= 0; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hf4: begin enabled <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hf3: begin argument <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hf2: respond(3'd2, 8'hfa, 8'h00, 0, 0);
                    8'hf0: begin remote <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hee: begin wrap <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hec: begin wrap <= 0; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'heb: begin read_data <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'hea: begin remote <= 0; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'he9: respond(3'd4, 8'hfa, {1'b0, remote, enabled, scaling, 1'b0, buttons[0], 1'b0, buttons[1]},
                                   {6'b0, resolution}, sample_rate);
                    8'he8: begin argument <= 2; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'he7: begin scaling <= 1; respond(3'd1, 8'hfa, 0, 0, 0); end
                    8'he6: begin scaling <= 0; respond(3'd1, 8'hfa, 0, 0, 0); end
                    default: respond(3'd1, 8'hfe, 0, 0, 0);
                endcase
            end
        end
    end
endmodule

// The host's keys (docs/pc386-machine-design.md, "Keyboard model"):
// fes.keyboard.events' presses and releases in, the PS/2 keyboard's set 2 make
// and break codes out. The host owns the key state; this holds none.
//
// An event is accepted while scanning is enabled and no sequence is being
// looked up or sent, and its key's table entry is read in the next clock. An
// entry with bytes becomes the sequence sent to the keyboard, a byte a clock
// as the keyboard takes them, and event_queued is high in that next clock. A
// key with no code and Pause's release have no bytes: they are accepted and
// not queued. status is {dropped, delivered}, two counts modulo 64 of queued
// events: delivered when the event's last byte reaches the 8042 output
// buffer; dropped when the keyboard's FF, F5 or F6 (key_cancel) empties its
// FIFO first, the sequence being sent or looked up included. A byte the 8042
// takes in the clock of a clear is delivered.
//
// Typematic: a press of a key other than a modifier or Pause stops the
// repeat when it is accepted and becomes the typematic key. If it is still
// down and no later such press is queued when its make reaches the 8042, its
// make repeats after the delay and then at the rate of the keyboard's F3 byte
// (typematic[6:5] delay, [4:0] rate). Its release, when accepted, and
// key_cancel stop it; modifiers and Pause neither repeat nor stop it. Time is
// kept in units of 1/240 s, of 12500 thirds of a microsecond: the delay is
// 60 (D + 1) units and the period (8 + A) x 2^B, so both are exact on
// average. A repeat that falls due while bytes are waiting is sent once.
module pc386_key_events (
    input wire clk, reset, us_tick,
    input wire event_valid,              // one clock
    input wire [7:0] event_code,         // USB HID Keyboard/Keypad usage
    input wire event_press,
    output wire event_accept,
    output wire event_queued,            // the clock after an accepted event
    output wire [11:0] status,
    input wire [6:0] typematic,
    output reg key_valid,                // set 2 bytes, as pc386_ps2_keyboard takes them
    output wire [7:0] key_code,
    output wire key_last,
    output wire key_press,               // this sequence is a typematic key's press
    output wire key_repeat,
    input wire key_ready,
    input wire key_scanning,
    input wire key_complete,
    input wire complete_press,
    input wire complete_repeat,
    input wire key_cancel
);
    localparam [1:0] NONE = 2'd0, PLAIN = 2'd1, EXTENDED = 2'd2, SPECIAL = 2'd3;
    localparam [7:0] PRINT_SCREEN = 8'h7c, PAUSE = 8'h77;   // SPECIAL's codes

    // Usages 00h-7Fh and the modifiers E0h-E7h: {kind, code}.
    // Microsoft's USB HID to PS/2 scan code translation table; Print Screen
    // and Pause are SPECIAL.
    function automatic [9:0] set2(input [7:0] usage);
        case (usage)
            8'h04: set2 = {PLAIN, 8'h1c}; 8'h05: set2 = {PLAIN, 8'h32}; 8'h06: set2 = {PLAIN, 8'h21};
            8'h07: set2 = {PLAIN, 8'h23}; 8'h08: set2 = {PLAIN, 8'h24}; 8'h09: set2 = {PLAIN, 8'h2b};
            8'h0a: set2 = {PLAIN, 8'h34}; 8'h0b: set2 = {PLAIN, 8'h33}; 8'h0c: set2 = {PLAIN, 8'h43};
            8'h0d: set2 = {PLAIN, 8'h3b}; 8'h0e: set2 = {PLAIN, 8'h42}; 8'h0f: set2 = {PLAIN, 8'h4b};
            8'h10: set2 = {PLAIN, 8'h3a}; 8'h11: set2 = {PLAIN, 8'h31}; 8'h12: set2 = {PLAIN, 8'h44};
            8'h13: set2 = {PLAIN, 8'h4d}; 8'h14: set2 = {PLAIN, 8'h15}; 8'h15: set2 = {PLAIN, 8'h2d};
            8'h16: set2 = {PLAIN, 8'h1b}; 8'h17: set2 = {PLAIN, 8'h2c}; 8'h18: set2 = {PLAIN, 8'h3c};
            8'h19: set2 = {PLAIN, 8'h2a}; 8'h1a: set2 = {PLAIN, 8'h1d}; 8'h1b: set2 = {PLAIN, 8'h22};
            8'h1c: set2 = {PLAIN, 8'h35}; 8'h1d: set2 = {PLAIN, 8'h1a};
            8'h1e: set2 = {PLAIN, 8'h16}; 8'h1f: set2 = {PLAIN, 8'h1e}; 8'h20: set2 = {PLAIN, 8'h26};
            8'h21: set2 = {PLAIN, 8'h25}; 8'h22: set2 = {PLAIN, 8'h2e}; 8'h23: set2 = {PLAIN, 8'h36};
            8'h24: set2 = {PLAIN, 8'h3d}; 8'h25: set2 = {PLAIN, 8'h3e}; 8'h26: set2 = {PLAIN, 8'h46};
            8'h27: set2 = {PLAIN, 8'h45};
            8'h28: set2 = {PLAIN, 8'h5a}; 8'h29: set2 = {PLAIN, 8'h76}; 8'h2a: set2 = {PLAIN, 8'h66};
            8'h2b: set2 = {PLAIN, 8'h0d}; 8'h2c: set2 = {PLAIN, 8'h29}; 8'h2d: set2 = {PLAIN, 8'h4e};
            8'h2e: set2 = {PLAIN, 8'h55}; 8'h2f: set2 = {PLAIN, 8'h54}; 8'h30: set2 = {PLAIN, 8'h5b};
            8'h31: set2 = {PLAIN, 8'h5d}; 8'h32: set2 = {PLAIN, 8'h5d}; 8'h33: set2 = {PLAIN, 8'h4c};
            8'h34: set2 = {PLAIN, 8'h52}; 8'h35: set2 = {PLAIN, 8'h0e}; 8'h36: set2 = {PLAIN, 8'h41};
            8'h37: set2 = {PLAIN, 8'h49}; 8'h38: set2 = {PLAIN, 8'h4a}; 8'h39: set2 = {PLAIN, 8'h58};
            // F1-F12
            8'h3a: set2 = {PLAIN, 8'h05}; 8'h3b: set2 = {PLAIN, 8'h06}; 8'h3c: set2 = {PLAIN, 8'h04};
            8'h3d: set2 = {PLAIN, 8'h0c}; 8'h3e: set2 = {PLAIN, 8'h03}; 8'h3f: set2 = {PLAIN, 8'h0b};
            8'h40: set2 = {PLAIN, 8'h83}; 8'h41: set2 = {PLAIN, 8'h0a}; 8'h42: set2 = {PLAIN, 8'h01};
            8'h43: set2 = {PLAIN, 8'h09}; 8'h44: set2 = {PLAIN, 8'h78}; 8'h45: set2 = {PLAIN, 8'h07};
            8'h46: set2 = {SPECIAL, PRINT_SCREEN}; 8'h47: set2 = {PLAIN, 8'h7e}; 8'h48: set2 = {SPECIAL, PAUSE};
            // Insert, Home, Page Up, Delete, End, Page Down, the arrows
            8'h49: set2 = {EXTENDED, 8'h70}; 8'h4a: set2 = {EXTENDED, 8'h6c}; 8'h4b: set2 = {EXTENDED, 8'h7d};
            8'h4c: set2 = {EXTENDED, 8'h71}; 8'h4d: set2 = {EXTENDED, 8'h69}; 8'h4e: set2 = {EXTENDED, 8'h7a};
            8'h4f: set2 = {EXTENDED, 8'h74}; 8'h50: set2 = {EXTENDED, 8'h6b}; 8'h51: set2 = {EXTENDED, 8'h72};
            8'h52: set2 = {EXTENDED, 8'h75};
            // Num Lock and the keypad
            8'h53: set2 = {PLAIN, 8'h77}; 8'h54: set2 = {EXTENDED, 8'h4a}; 8'h55: set2 = {PLAIN, 8'h7c};
            8'h56: set2 = {PLAIN, 8'h7b}; 8'h57: set2 = {PLAIN, 8'h79}; 8'h58: set2 = {EXTENDED, 8'h5a};
            8'h59: set2 = {PLAIN, 8'h69}; 8'h5a: set2 = {PLAIN, 8'h72}; 8'h5b: set2 = {PLAIN, 8'h7a};
            8'h5c: set2 = {PLAIN, 8'h6b}; 8'h5d: set2 = {PLAIN, 8'h73}; 8'h5e: set2 = {PLAIN, 8'h74};
            8'h5f: set2 = {PLAIN, 8'h6c}; 8'h60: set2 = {PLAIN, 8'h75}; 8'h61: set2 = {PLAIN, 8'h7d};
            8'h62: set2 = {PLAIN, 8'h70}; 8'h63: set2 = {PLAIN, 8'h71};
            // Non-US \, Application, Power, keypad =
            8'h64: set2 = {PLAIN, 8'h61}; 8'h65: set2 = {EXTENDED, 8'h2f}; 8'h66: set2 = {EXTENDED, 8'h37};
            8'h67: set2 = {PLAIN, 8'h0f};
            // F13-F24
            8'h68: set2 = {PLAIN, 8'h08}; 8'h69: set2 = {PLAIN, 8'h10}; 8'h6a: set2 = {PLAIN, 8'h18};
            8'h6b: set2 = {PLAIN, 8'h20}; 8'h6c: set2 = {PLAIN, 8'h28}; 8'h6d: set2 = {PLAIN, 8'h30};
            8'h6e: set2 = {PLAIN, 8'h38}; 8'h6f: set2 = {PLAIN, 8'h40}; 8'h70: set2 = {PLAIN, 8'h48};
            8'h71: set2 = {PLAIN, 8'h50}; 8'h72: set2 = {PLAIN, 8'h57}; 8'h73: set2 = {PLAIN, 8'h5f};
            8'h7f: set2 = {EXTENDED, 8'h23};                                        // Mute
            // Left Control, Shift, Alt, GUI; right Control, Shift, Alt, GUI
            8'he0: set2 = {PLAIN, 8'h14}; 8'he1: set2 = {PLAIN, 8'h12}; 8'he2: set2 = {PLAIN, 8'h11};
            8'he3: set2 = {EXTENDED, 8'h1f}; 8'he4: set2 = {EXTENDED, 8'h14}; 8'he5: set2 = {PLAIN, 8'h59};
            8'he6: set2 = {EXTENDED, 8'h11}; 8'he7: set2 = {EXTENDED, 8'h27};
            default: set2 = {NONE, 8'h00};
        endcase
    endfunction

    // The bytes of a key's make or break, and how many there are.
    function automatic [3:0] length(input [1:0] kind, input [7:0] code, input make);
        case (kind)
            PLAIN: length = make ? 4'd1 : 4'd2;
            EXTENDED: length = make ? 4'd2 : 4'd3;
            SPECIAL: length = code == PAUSE ? (make ? 4'd8 : 4'd0) : make ? 4'd4 : 4'd6;
            default: length = 4'd0;
        endcase
    endfunction
    function automatic [7:0] sequence_byte(input [1:0] kind, input [7:0] code, input make, input [2:0] step);
        reg [7:0] value;
        value = 8'h00;
        case (kind)
            PLAIN: value = make || step == 3'd1 ? code : 8'hf0;
            EXTENDED: value = step == 3'd0 ? 8'he0 : make || step == 3'd2 ? code : 8'hf0;
            SPECIAL:
                if (code == PAUSE) case (step)                                  // E1 14 77 E1 F0 14 F0 77
                    3'd0, 3'd3: value = 8'he1;
                    3'd1, 3'd5: value = 8'h14;
                    3'd4, 3'd6: value = 8'hf0;
                    default: value = 8'h77;
                endcase
                else if (make) case (step)                                      // E0 12 E0 7C
                    3'd1: value = 8'h12;
                    3'd3: value = 8'h7c;
                    default: value = 8'he0;
                endcase
                else case (step)                                                // E0 F0 7C E0 F0 12
                    3'd0, 3'd3: value = 8'he0;
                    3'd1, 3'd4: value = 8'hf0;
                    3'd2: value = 8'h7c;
                    default: value = 8'h12;
                endcase
            default: value = 8'h00;
        endcase
        sequence_byte = value;
    endfunction


    // set2 as a ROM, read at the event's key code.
    (* ramstyle = "M10K" *) reg [9:0] set2_rom [0:255];
    initial for (int usage = 0; usage < 256; usage++) set2_rom[usage] = set2(8'(usage));
    reg [9:0] read_entry;
    always @(posedge clk) read_entry <= set2_rom[event_code];

    // The event being looked up, and the sequence being sent.
    reg looking, looked_press;
    reg [7:0] looked_code;
    reg [1:0] kind;
    reg [7:0] code;
    reg make, repeat_send, press_send;
    reg [2:0] step;
    wire idle = !key_valid && !looking;
    assign event_accept = idle && key_scanning && !key_cancel && !reset;
    wire take = event_valid && event_accept;
    wire look_bytes = length(read_entry[9:8], read_entry[7:0], looked_press) != 0;
    wire look_start = looking && look_bytes && !key_cancel;
    assign event_queued = looking && look_bytes;
    wire look_dropped = looking && look_bytes && key_cancel;
    wire typematic_press = look_start && looked_press && looked_code[7:5] != 3'b111 &&
                           read_entry != {SPECIAL, PAUSE};
    assign key_code = sequence_byte(kind, code, make, step);
    assign key_last = key_valid && 4'(step) + 4'd1 == length(kind, code, make);
    assign key_press = press_send;
    assign key_repeat = repeat_send;

    // Queued events: delivered, dropped, and neither yet (pending).
    reg [5:0] delivered, dropped;
    reg [4:0] pending;
    wire delivered_event = key_complete && !complete_repeat;
    assign status = {dropped, delivered};

    // Typematic
    reg [7:0] typematic_code;
    reg [9:0] typematic_entry;
    reg typematic_down, repeating, waiting_delay, repeat_due;
    reg [4:0] presses;                   // typematic presses not yet at the 8042
    reg [13:0] thirds;
    reg [7:0] units;
    wire press_done = key_complete && complete_press;
    wire released = take && !event_press && event_code == typematic_code;
    wire arm = press_done && presses == 5'd1 && !typematic_press && typematic_down && !released;
    wire repeat_start = repeating && repeat_due && typematic_down && idle && key_scanning && !event_valid;
    wire [7:0] limit = !waiting_delay ? 8'({1'b1, typematic[2:0]}) << typematic[4:3] :
                       typematic[6:5] == 2'd0 ? 8'd60 : typematic[6:5] == 2'd1 ? 8'd120 :
                       typematic[6:5] == 2'd2 ? 8'd180 : 8'd240;
    wire [14:0] thirds_next = {1'b0, thirds} + 15'd3;
    wire unit_tick = thirds_next >= 15'd12500;

    always @(posedge clk) begin
        if (take) begin
            looked_code <= event_code;
            looked_press <= event_press;
        end
        if (reset) begin
            delivered <= 0; dropped <= 0; pending <= 0;
        end else begin
            delivered <= delivered + 6'(delivered_event);
            if (key_cancel) begin
                dropped <= dropped + 6'(pending) - 6'(delivered_event) + 6'(look_dropped);
                pending <= 0;
            end else pending <= pending + 5'(look_start) - 5'(delivered_event);
        end
        if (reset || key_cancel) begin
            looking <= 0; key_valid <= 0; step <= 0;
            typematic_down <= 0; repeating <= 0; repeat_due <= 0; presses <= 0;
            if (reset) begin
                kind <= NONE; code <= 0; make <= 0; repeat_send <= 0; press_send <= 0; looked_code <= 0;
                looked_press <= 0; typematic_code <= 0; typematic_entry <= {NONE, 8'h00}; waiting_delay <= 0;
                thirds <= 0; units <= 0;
            end
        end else begin
            looking <= take;
            if (key_valid && key_ready) begin
                step <= step + 3'd1;
                if (key_last) key_valid <= 0;
            end
            if (look_start || repeat_start) begin
                key_valid <= 1;
                {kind, code} <= look_start ? read_entry : typematic_entry;
                make <= look_start ? looked_press : 1'b1;
                repeat_send <= repeat_start;
                press_send <= typematic_press;
                step <= 0;
            end

            presses <= presses + 5'(typematic_press) - 5'(press_done);
            if (typematic_press) begin
                typematic_code <= looked_code;
                typematic_entry <= read_entry;
                typematic_down <= 1;
                repeating <= 0; repeat_due <= 0;
            end else if (released) begin
                typematic_down <= 0;
                repeating <= 0; repeat_due <= 0;
            end else if (arm) begin
                repeating <= 1; waiting_delay <= 1; repeat_due <= 0;
                thirds <= 0; units <= 0;
            end else begin
                if (repeat_start) repeat_due <= 0;
                if (repeating && key_scanning && us_tick) begin
                    thirds <= unit_tick ? 14'(thirds_next - 15'd12500) : thirds_next[13:0];
                    if (unit_tick) begin
                        if (units + 8'd1 >= limit) begin
                            units <= 0;
                            waiting_delay <= 0;
                            repeat_due <= 1;
                        end else units <= units + 8'd1;
                    end
                end
            end
        end
    end
endmodule

// fes.keyboard.events on the mailbox's storage port: KeyboardEvent and
// KeyboardStatus, which the mailbox has checked, are answered here in the
// next clock, and every other opcode goes on to the storage endpoint. An
// event is offered to the host keys for one clock. The response is the
// status word: accepted, queued, and the two counts as they stand a clock
// after the event was offered, so they do not include it.
module pc386_key_port (
    input wire clk,
    input wire request,                  // held until response_valid
    input wire [6:0] opcode,
    output wire response_valid, response_error,
    output wire [15:0] response_data,
    output wire storage_request,
    input wire storage_response_valid, storage_response_error,
    input wire [15:0] storage_response_data,
    output wire event_valid,
    input wire event_accept, event_queued,
    input wire [11:0] status             // {dropped, delivered}
);
    reg done, accepted;
    wire keyboard = opcode == 7'(`FES_COMPUTER_OPCODE_KEYBOARD_EVENT) ||
                    opcode == 7'(`FES_COMPUTER_OPCODE_KEYBOARD_STATUS);
    wire offer = request && keyboard && !done;
    assign event_valid = offer && opcode == 7'(`FES_COMPUTER_OPCODE_KEYBOARD_EVENT);
    assign storage_request = request && !keyboard;
    assign response_valid = done || storage_response_valid;
    assign response_error = !done && storage_response_error;
    assign response_data = !done ? storage_response_data :
                           16'(`FES_COMPUTER_KEYBOARD_STATUS_ACCEPTED_MASK) & {16{accepted}} |
                           16'(`FES_COMPUTER_KEYBOARD_STATUS_QUEUED_MASK) & {16{event_queued}} |
                           {2'b00, status[11:6], 2'b00, status[5:0]};
    initial {done, accepted} = 2'b00;
    always @(posedge clk) begin
        done <= offer;
        accepted <= event_valid && event_accept;
    end
endmodule
