// SPDX-License-Identifier: GPL-2.0-or-later
// Reads the TV's EDID out of the ADV7513 once after each HDMI setup and sends it
// to the scanout guard over one serial wire.
//
// The HDMI setup block owns the I2C bus and replays all its registers whenever
// the transmitter raises its interrupt. This master only uses the bus while that
// block is ready and the interrupt is clear, and `busy` holds the interrupt off
// until the transaction in progress has reached its STOP: a slave abandoned in
// mid-byte could hold SDA low against a block that cannot read the bus.
//
// Serial frame: start 0, eight data bits LSB first, a control flag, stop 1.
// Control codes: 0 a new pass starts and the earlier bytes are void, 1 all 256
// bytes were sent, 2 no EDID arrived, 3 the transmitter did not acknowledge.
//
// Its clears are built in logic: Quartus otherwise drives register clears from
// state bits in both polarities, which signoff refuses (LNT-30023).
(* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *)
module fes_de25_edid_reader #(
    parameter [15:0] QUARTER = 16'd125,       // 50 MHz cycles in a quarter SCL period: 100 kHz
    parameter [22:0] WAIT = 23'd5000000,      // 100 ms between a request and each check
    parameter [3:0] CHECKS = 4'd10,
    parameter [1:0] PASSES = 2'd3,
    parameter [7:0] SERIAL_BIT = 8'd32
) (
    input  wire clk, reset_n,
    input  wire ready,                        // HDMI setup complete, its bus master idle
    input  wire irq_n,
    input  wire sda_in,                       // synchronized
    output reg  scl,
    output wire sda_low,                      // open drain: drive low
    (* preserve, dont_merge *) output reg busy,
    output reg  serial
);
    localparam [7:0] MAIN = 8'h72, EDID = 8'h7e;
    localparam [2:0] IDLE = 0, REQUEST = 1, PAUSE = 2, CHECK = 3, FETCH = 4, REPORT = 5, DONE = 6;
    localparam [7:0] NEW_PASS = 8'd0, COMPLETE = 8'd1, NO_EDID = 8'd2, NO_ACK = 8'd3;

    // The signoff review names every register the two input synchronizers feed.
    // Here those are sda_sample, irq_n_seen and busy. `busy` must see the
    // interrupt in the same cycle as the setup block, or both could start.
    (* preserve, dont_merge *) reg sda_sample;
    (* preserve, dont_merge *) reg irq_n_seen;
    always @(posedge clk or negedge reset_n)
        if (!reset_n) begin sda_sample <= 1'b1; irq_n_seen <= 1'b1; end
        else begin sda_sample <= sda_in; irq_n_seen <= irq_n; end
    wire allowed = ready && irq_n_seen;

    // ---- One register write or random read, always ended by STOP ----
    // Bits: write S A R D P, read S A R Sr A|1 D N P.
    reg start, reading, finished, nacked;
    reg [7:0] device, register, value, received;
    reg [5:0] slot;
    reg [1:0] quarter;
    reg [15:0] divider;
    reg sda;
    assign sda_low = !sda;

    // 0 START, 1-9 device, 10-18 register, then for a write 19-27 data, 28 STOP;
    // for a read 19 repeated START, 20-28 device|1, 29-37 data and NACK, 38 STOP.
    wire start_slot = slot == 6'd0 || (reading && slot == 6'd19);
    wire stop_slot = slot == (reading ? 6'd38 : 6'd28);
    wire ack_slot = slot == 6'd9 || slot == 6'd18 || slot == (reading ? 6'd28 : 6'd27);
    wire data_in_slot = reading && slot >= 6'd29 && slot <= 6'd36;
    // Bit 7 of each byte goes out first: its slot is 1, 10 or 19, or 20
    // for the repeated device address. The index is that arithmetic modulo 8.
    wire [2:0] low_slot = slot[2:0];
    reg slot_sda;
    always @* begin
        slot_sda = 1'b1;
        if (slot >= 6'd1 && slot <= 6'd8) slot_sda = device[3'd0 - low_slot];
        else if (slot >= 6'd10 && slot <= 6'd17) slot_sda = register[3'd1 - low_slot];
        else if (!reading && slot >= 6'd19 && slot <= 6'd26) slot_sda = value[3'd2 - low_slot];
        else if (reading && slot >= 6'd20 && slot <= 6'd26) slot_sda = device[3'd3 - low_slot];
    end

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            scl <= 1'b1; sda <= 1'b1;
            finished <= 1'b0; nacked <= 1'b0; received <= 8'd0;
            slot <= 6'd0; quarter <= 2'd0; divider <= 16'd0;
        end else begin
            finished <= 1'b0;
            if (!busy) begin
                if (start) nacked <= 1'b0;
                slot <= 6'd0; quarter <= 2'd0; divider <= 16'd0;
            end else if (divider != QUARTER - 16'd1) divider <= divider + 16'd1;
            else begin
                // The line changes a quarter after SCL falls, SCL is high
                // for the middle two, and input is sampled halfway through them.
                divider <= 16'd0;
                quarter <= quarter + 2'd1;
                case (quarter)
                    2'd0: sda <= start_slot ? 1'b1 : stop_slot ? 1'b0 : slot_sda;
                    2'd1: scl <= 1'b1;
                    2'd2: begin
                        if (start_slot) sda <= 1'b0;
                        if (stop_slot) sda <= 1'b1;
                        if (ack_slot && sda_sample) nacked <= 1'b1;
                        if (data_in_slot) received <= {received[6:0], sda_sample};
                    end
                    2'd3: begin
                        if (stop_slot) finished <= 1'b1;
                        else begin scl <= 1'b0; slot <= slot + 6'd1; end
                    end
                endcase
            end
        end
    end

    wire last = divider == QUARTER - 16'd1 && quarter == 2'd3 && stop_slot;
    always @(posedge clk or negedge reset_n)
        if (!reset_n) busy <= 1'b0;
        else if (busy) busy <= !last;
        else busy <= start && ready && irq_n;

    // ---- Serial link to the guard ----
    reg send, send_control;
    reg [7:0] send_data;
    reg [9:0] shift;
    reg [3:0] bits_left;
    reg [7:0] bit_timer;
    wire link_idle = bits_left == 4'd0 && !send;
    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            serial <= 1'b1; shift <= 10'h3ff; bits_left <= 4'd0; bit_timer <= 8'd0;
        end else if (bits_left == 4'd0) begin
            serial <= 1'b1;
            if (send) begin
                serial <= 1'b0;
                shift <= {1'b1, send_control, send_data};
                bits_left <= 4'd11; bit_timer <= 8'd0;
            end
        end else if (bit_timer == SERIAL_BIT - 8'd1) begin
            bit_timer <= 8'd0;
            serial <= shift[0]; shift <= {1'b1, shift[9:1]};
            bits_left <= bits_left - 4'd1;
        end else bit_timer <= bit_timer + 8'd1;
    end

    // ---- One pass: ask for the EDID, wait for it, copy it ----
    reg [2:0] state;
    reg [2:0] step;
    reg [7:0] index;
    reg [3:0] checks;
    reg [1:0] passes;
    reg [22:0] wait_timer;
    reg [7:0] report;
    reg waiting;

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            state <= IDLE; step <= 3'd0; index <= 8'd0; checks <= 4'd0; passes <= 2'd0;
            wait_timer <= 23'd0; report <= 8'd0; waiting <= 1'b0;
            start <= 1'b0; reading <= 1'b0; device <= 8'd0; register <= 8'd0; value <= 8'd0;
            send <= 1'b0; send_control <= 1'b0; send_data <= 8'd0;
        end else begin
            send <= 1'b0;
            if (busy) start <= 1'b0;
            if (!allowed && !busy) begin
                // The setup block is taking the bus. Begin again when it is done.
                start <= 1'b0; waiting <= 1'b0; passes <= 2'd0;
                state <= IDLE;
            end else case (state)
                IDLE: if (allowed && link_idle) begin
                    send <= 1'b1; send_control <= 1'b1; send_data <= NEW_PASS;
                    step <= 3'd0; index <= 8'd0; checks <= 4'd0; waiting <= 1'b0;
                    state <= REQUEST;
                end
                // The register sequence libmister-runtime's HdmiWake() sends.
                REQUEST: if (!waiting) begin
                    device <= MAIN; reading <= 1'b0;
                    case (step)
                        3'd0: begin register <= 8'h96; value <= 8'h04; end
                        3'd1: begin register <= 8'hc4; value <= 8'h00; end
                        3'd2: begin register <= 8'hc9; value <= 8'h03; end
                        3'd3: begin register <= 8'hc9; value <= 8'h13; end
                        default: begin register <= 8'hc9; value <= 8'h03; end
                    endcase
                    start <= 1'b1; waiting <= 1'b1;
                end else if (finished) begin
                    waiting <= 1'b0;
                    if (nacked) begin report <= NO_ACK; state <= REPORT; end
                    else if (step == 3'd4) begin wait_timer <= 23'd0; state <= PAUSE; end
                    else step <= step + 3'd1;
                end
                PAUSE: if (wait_timer == WAIT - 23'd1) state <= CHECK;
                       else wait_timer <= wait_timer + 23'd1;
                CHECK: if (!waiting) begin
                    device <= MAIN; register <= 8'h96; reading <= 1'b1;
                    start <= 1'b1; waiting <= 1'b1;
                end else if (finished) begin
                    waiting <= 1'b0; wait_timer <= 23'd0; checks <= checks + 4'd1;
                    if (nacked) begin report <= NO_ACK; state <= REPORT; end
                    else if (received[2]) state <= FETCH;
                    else if (checks == CHECKS - 4'd1) begin report <= NO_EDID; state <= REPORT; end
                    else state <= PAUSE;
                end
                FETCH: if (!waiting) begin
                    device <= EDID; register <= index; reading <= 1'b1;
                    start <= 1'b1; waiting <= 1'b1;
                end else if (finished) begin
                    waiting <= 1'b0;
                    if (nacked) begin report <= NO_ACK; state <= REPORT; end
                    else begin
                        send <= 1'b1; send_control <= 1'b0; send_data <= received;
                        index <= index + 8'd1;
                        if (index == 8'hff) begin report <= COMPLETE; state <= REPORT; end
                    end
                end
                REPORT: if (link_idle) begin
                    send <= 1'b1; send_control <= 1'b1; send_data <= report;
                    passes <= passes + 2'd1;
                    state <= (report == COMPLETE || passes == PASSES - 2'd1) ? DONE : IDLE;
                end
                default: ;
            endcase
        end
    end
endmodule
