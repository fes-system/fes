// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070 I2C-bus interface, as a single master. SCC68070 data sheet
// section 10 gives the registers; it does not say how software starts a
// transfer. That is taken from Philips application note AN168, which
// describes the serial interface of the PCF84Cxx microcontrollers: the same
// status bits, and clock divisors that are each half of the 68070's. See
// README.md beside this file.
//
// As AN168 has it for register S1, here for ISR, with ESO set in ICR:
//   - writing MST, TRX and BB as ones makes a START condition and sends IDR;
//     if this interface already holds the bus it is a repeated START;
//   - writing MST as one and BB as zero makes a STOP condition;
//   - a write to IDR sends it; a read of IDR as receiver returns the byte
//     held and receives the next;
//   - PIN goes to zero when a byte and its acknowledge bit are done, which
//     is the interrupt request.
// The acknowledge a receiver sends is ICR's ACK bit (data sheet table 52).
//
// `tick` is one clk-wide pulse for each period of a quarter of the crystal
// frequency. Data sheet table 54's divisors are of half the crystal
// frequency, so a bit lasts half the printed divisor in ticks.
//
// Not here: slave mode, address recognition, arbitration. AL, AAS and AD0
// read zero, as does ICR's SEL (a slave-mode flag), and IAR is storage. SCL is waited for when a slave holds it low.
//
// Neither document settles these; the choices are marked CHOICE below.
//   - After an address byte whose low bit is one, TRX clears itself.
//   - Writing ISR with MST zero while holding the bus releases nothing: it
//     is how a repeated START is prepared (AN168 figure 7).
//   - Writes to the low four bits of ISR do nothing; nor does a zero
//     written to PIN, or a STOP asked for when the bus is not held.
//   - Reset: PIN one, everything else zero.
module fes_68070_i2c (
    input  logic        clk,
    input  logic        reset,
    input  logic        tick,

    input  logic [2:0]  addr,              // 0 IDR, 1 IAR, 2 ISR, 3 ICR, 4 ICCR
    input  logic        wr,
    input  logic        rd,                // a read this clock: IDR has side effects
    input  logic [7:0]  wdata,
    output logic [7:0]  rdata,

    input  logic        scl_in, sda_in,
    output logic        scl_low, sda_low,  // drive the open-drain line low
    output logic        irq                // one clk: PIN went to zero
);
    logic [7:0] data, own_address;
    logic       mst, trx, busy, pin, last_bit;
    logic       eso, ack;
    logic [4:0] clock_select;

    // Half the divisor of data sheet table 54: ticks to one SCL period.
    // The 1993 table prints 996 for code 10000. The 1985 data sheet prints
    // 966, AN168 prints 483, and 966 keeps the steps of 192 from 774 to 1542.
    function automatic logic [12:0] period(input logic [4:0] select);
        case (select)
            5'h01: return 13'd39;    5'h02: return 13'd45;    5'h03: return 13'd51;
            5'h04: return 13'd63;    5'h05: return 13'd75;    5'h06: return 13'd87;
            5'h07: return 13'd99;    5'h08: return 13'd123;   5'h09: return 13'd147;
            5'h0a: return 13'd171;   5'h0b: return 13'd195;   5'h0c: return 13'd243;
            5'h0d: return 13'd291;   5'h0e: return 13'd339;   5'h0f: return 13'd387;
            5'h10: return 13'd483;   5'h11: return 13'd579;   5'h12: return 13'd675;
            5'h13: return 13'd771;   5'h14: return 13'd963;   5'h15: return 13'd1155;
            5'h16: return 13'd1347;  5'h17: return 13'd1539;  5'h18: return 13'd1923;
            5'h19: return 13'd2307;  5'h1a: return 13'd2691;  5'h1b: return 13'd3075;
            5'h1c: return 13'd3843;  5'h1d: return 13'd4611;  5'h1e: return 13'd5379;
            5'h1f: return 13'd6147;
            default: return 13'd39;  // code 0 is illegal
        endcase
    endfunction
    wire [12:0] high_ticks = period(clock_select) >> 1;
    wire [12:0] low_ticks = period(clock_select) - high_ticks;

    // The bus is driven in steps, each half an SCL period.
    typedef enum logic [3:0] {
        S_IDLE,                            // not holding the bus
        S_HOLD,                            // holding it between bytes: SCL low
        S_RS0, S_RS1,                      // repeated START: SDA high, then SCL high
        S_START, S_START1,                 // SDA low with SCL high, then SCL low
        S_BIT_LOW, S_BIT_HIGH,
        S_ACK_LOW, S_ACK_HIGH,
        S_STOP0, S_STOP1, S_STOP2          // SDA low, SCL high, SDA high
    } step_t;
    step_t step;
    logic [12:0] count;
    logic [2:0]  bits;
    logic        first;                    // the byte being moved is the address
    logic        want_start, want_stop, want_byte;

    assign rdata = addr == 3'd0 ? data :
                   addr == 3'd1 ? own_address :
                   addr == 3'd2 ? {mst, trx, busy, pin, 3'b000, last_bit} :
                   addr == 3'd3 ? {4'b0000, eso, ack, 2'b00} :
                   addr == 3'd4 ? {3'b111, clock_select} : 8'd0;

    task automatic go(input step_t next, input logic [12:0] ticks);
        step <= next;
        count <= ticks;
    endtask

    always_ff @(posedge clk) begin
        irq <= 1'b0;

        if (wr) case (addr)
            3'd0: begin
                data <= wdata;
                pin <= 1'b1;
                if (step == S_HOLD && mst && trx) want_byte <= 1'b1;
            end
            3'd1: own_address <= wdata;
            3'd2: if (eso) begin
                if (wdata[4]) pin <= 1'b1; // AN168: a one clears the pending interrupt
                if (wdata[7] && wdata[6] && wdata[5]) begin
                    mst <= 1'b1;
                    trx <= 1'b1;
                    want_start <= 1'b1;
                end else if (wdata[7] && !wdata[5]) begin
                    if (step != S_IDLE) want_stop <= 1'b1;   // CHOICE: nothing when the bus is not held
                end else begin             // CHOICE: nothing is released
                    mst <= wdata[7];
                    trx <= wdata[6];
                end
            end
            3'd3: {eso, ack} <= wdata[3:2];
            3'd4: clock_select <= wdata[4:0];
            default: ;
        endcase
        if (rd && addr == 3'd0) begin
            pin <= 1'b1;
            if (step == S_HOLD && mst && !trx) want_byte <= 1'b1;
        end

        // Each step lasts its count of ticks; a released SCL must be seen
        // high before its time starts to run.
        if (tick && step != S_IDLE && step != S_HOLD) begin
            if (!scl_low && !scl_in) ;     // a slave is holding SCL low
            else if (count != 13'd1) count <= count - 13'd1;
            else case (step)
                S_RS0: begin
                    scl_low <= 1'b0;
                    go(S_RS1, high_ticks);
                end
                S_RS1, S_START: begin
                    sda_low <= 1'b1;
                    busy <= 1'b1;
                    go(S_START1, high_ticks);
                end
                S_START1: begin
                    scl_low <= 1'b1;
                    sda_low <= trx && !data[7];
                    bits <= 3'd7;
                    go(S_BIT_LOW, low_ticks);
                end
                S_BIT_LOW: begin
                    scl_low <= 1'b0;
                    go(S_BIT_HIGH, high_ticks);
                end
                S_BIT_HIGH: begin
                    scl_low <= 1'b1;
                    data <= {data[6:0], trx ? data[7] : sda_in};   // a sent byte goes round unchanged
                    bits <= bits - 3'd1;
                    if (bits != 3'd0) begin
                        sda_low <= trx && !data[6];
                        go(S_BIT_LOW, low_ticks);
                    end else begin
                        sda_low <= !trx && ack;                    // a receiver's acknowledge is a zero
                        go(S_ACK_LOW, low_ticks);
                    end
                end
                S_ACK_LOW: begin
                    scl_low <= 1'b0;
                    go(S_ACK_HIGH, high_ticks);
                end
                S_ACK_HIGH: begin
                    scl_low <= 1'b1;
                    sda_low <= 1'b0;
                    last_bit <= sda_in;
                    pin <= 1'b0;
                    irq <= 1'b1;
                    if (first && trx && data[0]) trx <= 1'b0;      // CHOICE: a read address
                    first <= 1'b0;
                    step <= S_HOLD;
                end
                S_STOP0: begin
                    scl_low <= 1'b0;
                    go(S_STOP1, high_ticks);
                end
                S_STOP1: begin
                    sda_low <= 1'b0;
                    go(S_STOP2, high_ticks);
                end
                S_STOP2: begin
                    busy <= 1'b0;
                    mst <= 1'b0;
                    trx <= 1'b0;
                    step <= S_IDLE;
                end
                default: ;
            endcase
        end

        // Requests are taken up between bytes.
        if (step == S_IDLE && want_start) begin
            want_start <= 1'b0;
            first <= 1'b1;
            go(S_START, 13'd1);
        end else if (step == S_HOLD) begin
            if (want_start) begin
                want_start <= 1'b0;
                first <= 1'b1;
                sda_low <= 1'b0;
                go(S_RS0, low_ticks);
            end else if (want_stop) begin
                want_stop <= 1'b0;
                sda_low <= 1'b1;
                go(S_STOP0, low_ticks);
            end else if (want_byte) begin
                want_byte <= 1'b0;
                sda_low <= trx && !data[7];
                bits <= 3'd7;
                go(S_BIT_LOW, low_ticks);
            end
        end

        if (reset || !eso) begin
            step <= S_IDLE;
            scl_low <= 1'b0;
            sda_low <= 1'b0;
            mst <= 1'b0;
            trx <= 1'b0;
            busy <= 1'b0;
            pin <= 1'b1;
            want_start <= 1'b0;
            want_stop <= 1'b0;
            want_byte <= 1'b0;
            first <= 1'b0;
            irq <= 1'b0;
        end
        if (reset) begin
            data <= 8'd0;
            own_address <= 8'd0;
            last_bit <= 1'b0;
            eso <= 1'b0;
            ack <= 1'b0;
            clock_select <= 5'd0;
            count <= 13'd0;
            bits <= 3'd0;
        end
    end
endmodule
