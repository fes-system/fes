// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070's on-chip side: the address decode that sends a supervisor
// access at $80000000-$BFFFFFFF to the on-chip registers, the timer, UART and
// I2C registers, and the interrupt control that turns every request into one
// level for the CPU and answers its acknowledge. SCC68070 data sheet sections
// 5.11, 5.12 and 9 to 12.
//
// It sits between fes_68070_cpu and the machine's bus. cpu_* is the CPU's
// bus; ext_* is the same bus for everything that is not on chip.
//
// Not here: the DMA controller and the MMU ($80004000 and $80008000 read as
// reserved), and the I2C bus itself. The I2C registers hold what is written;
// nothing is sent or received, because the data sheet does not say how a
// transfer is started.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - A reserved on-chip address is acknowledged, reads zero and ignores
//     writes.
//   - A request is latched when its peripheral raises it and cleared by its
//     PIR bit or by the acknowledge that serves it.
//   - INT1N and INT2N are latched on their falling edge.
module fes_68070_onchip (
    input  logic        clk,
    input  logic        reset,             // a hardware reset or the CPU's reset_out

    // The CPU engine's bus.
    input  logic        cpu_req,
    input  logic        cpu_we,
    input  logic        cpu_word,
    input  logic [31:0] cpu_addr,
    input  logic [15:0] cpu_wdata,
    input  logic [2:0]  cpu_fc,
    output logic        cpu_ack,
    output logic        cpu_err,
    output logic [15:0] cpu_rdata,
    output logic        cpu_avec,
    output logic [2:0]  cpu_ipl,

    // The machine's bus: address, data and function code are the CPU's.
    output logic        ext_req,
    input  logic        ext_ack,
    input  logic        ext_err,
    input  logic [15:0] ext_rdata,
    input  logic        ext_avec,          // AVN, for IN2N, IN4N, IN5N and NMIN

    // Interrupt pins, active low. The first four are acknowledged on the bus.
    input  logic        in2_n, in4_n, in5_n, nmi_n,
    input  logic        int1_n, int2_n,

    input  logic        timer_tick,        // one clk in every 96 CPU clock periods of the part
    input  logic        uart_tick,         // one clk for each period of the UART clock
    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out, t1_oe, t2_oe,
    input  logic        rxd, cts_n,
    output logic        txd
);
    wire acknowledge = cpu_fc == 3'b111;
    wire on_chip = !acknowledge && cpu_fc[2] && cpu_addr[31:30] == 2'b10;
    wire strobe = cpu_req && on_chip;      // answered in the same clock
    // The byte lanes of a word at cpu_addr[31:1]: high is the even address.
    wire lane_hi = cpu_word || !cpu_addr[0];
    wire lane_lo = cpu_word || cpu_addr[0];
    wire [15:0] lane_wdata = cpu_word ? cpu_wdata : {2{cpu_wdata[7:0]}};
    wire wr_hi = strobe && cpu_we && lane_hi;
    wire wr_lo = strobe && cpu_we && lane_lo;
    wire rd_lo = strobe && !cpu_we && lane_lo;

    wire sel_lir = cpu_addr[29:1] == 29'h0000800;                      // $80001000
    wire sel_i2c = cpu_addr[29:4] == 26'h0000200;                      // $80002000-$8000200F
    wire sel_uart = cpu_addr[29:4] == 26'h0000201;                     // $80002010-$8000201F
    wire sel_timer = cpu_addr[29:4] == 26'h0000202 && cpu_addr[3:1] <= 3'd4;
    wire sel_picr1 = cpu_addr[29:1] == 29'h0001022;                    // $80002044
    wire sel_picr2 = cpu_addr[29:1] == 29'h0001023;                    // $80002046

    // ---- Timer.
    logic [15:0] timer_rdata;
    logic        timer_irq;
    fes_68070_timer timer (
        .clk, .reset, .tick(timer_tick),
        .addr(cpu_addr[3:1]), .wr_hi(wr_hi && sel_timer), .wr_lo(wr_lo && sel_timer),
        .wdata(lane_wdata), .rdata(timer_rdata),
        .t1_in, .t2_in, .t1_out, .t2_out, .t1_oe, .t2_oe, .irq(timer_irq)
    );

    // ---- UART: byte registers at the odd addresses.
    logic [7:0] uart_rdata;
    logic       uart_rx_irq, uart_tx_irq;
    fes_68070_uart uart (
        .clk, .reset, .tick(uart_tick),
        .addr(cpu_addr[3:1]), .wr(wr_lo && sel_uart), .rd(rd_lo && sel_uart),
        .wdata(lane_wdata[7:0]), .rdata(uart_rdata),
        .rxd, .txd, .cts_n, .rx_irq(uart_rx_irq), .tx_irq(uart_tx_irq)
    );

    // ---- I2C registers: IDR, IAR, ISR, ICR, ICCR at the odd addresses.
    logic [7:0] i2c_data, i2c_address, i2c_status, i2c_control;
    logic [4:0] i2c_clock;
    logic [7:0] i2c_rdata;
    always_comb begin
        case (cpu_addr[3:1])
            3'd0: i2c_rdata = i2c_data;
            3'd1: i2c_rdata = i2c_address;
            3'd2: i2c_rdata = i2c_status;
            3'd3: i2c_rdata = i2c_control & 8'h4c;
            3'd4: i2c_rdata = {3'b111, i2c_clock};
            default: i2c_rdata = 8'd0;
        endcase
    end

    // ---- Interrupt control. Sources in the order of data sheet table 6,
    // which settles two requests at one level: the acknowledged pins first,
    // then INT1N, INT2N, timer, UART receiver, UART transmitter, I2C.
    localparam int INT1 = 0, INT2 = 1, TIMER = 2, UART_RX = 3, UART_TX = 4, I2C = 5, SOURCES = 6;
    logic [7:0] lir, picr1, picr2;         // the PIR bits are never stored
    logic [SOURCES-1:0] pending;
    logic int1_q, int2_q;

    logic [2:0] level [SOURCES];
    assign level[INT1] = lir[6:4];
    assign level[INT2] = lir[2:0];
    assign level[TIMER] = picr1[2:0];
    assign level[UART_RX] = picr2[6:4];
    assign level[UART_TX] = picr2[2:0];
    assign level[I2C] = picr1[6:4];

    wire [2:0] pin_level = !nmi_n ? 3'd7 : !in5_n ? 3'd5 : !in4_n ? 3'd4 : !in2_n ? 3'd2 : 3'd0;
    logic [2:0] chip_level;
    always_comb begin
        chip_level = 3'd0;
        for (int n = 0; n < SOURCES; n++)
            if (pending[n] && level[n] > chip_level) chip_level = level[n];
    end
    assign cpu_ipl = pin_level > chip_level ? pin_level : chip_level;

    // The acknowledge names a level. A pin at that level is served on the
    // machine's bus; otherwise the first on-chip source at it is served here
    // with its autovector, 56 + level.
    wire [2:0] ack_level = cpu_addr[3:1];
    wire ack_pin = (ack_level == 3'd7 && !nmi_n) || (ack_level == 3'd5 && !in5_n) ||
                   (ack_level == 3'd4 && !in4_n) || (ack_level == 3'd2 && !in2_n);
    logic [SOURCES-1:0] served;
    always_comb begin
        served = '0;
        for (int n = SOURCES - 1; n >= 0; n--)
            if (pending[n] && level[n] == ack_level) served = SOURCES'(1) << n;
        if (ack_pin || ack_level == 3'd0) served = '0;
    end
    wire ack_here = cpu_req && acknowledge && served != '0;

    // ---- The CPU's answer.
    logic [15:0] chip_rdata;
    always_comb begin
        chip_rdata = 16'd0;                // CHOICE: reserved addresses
        if (sel_timer) chip_rdata = timer_rdata;
        else if (sel_uart) chip_rdata = {8'd0, uart_rdata};
        else if (sel_i2c) chip_rdata = {8'd0, i2c_rdata};
        else if (sel_lir) chip_rdata = {8'd0, lir & 8'h77};
        else if (sel_picr1) chip_rdata = {8'd0, picr1 & 8'h77};
        else if (sel_picr2) chip_rdata = {8'd0, picr2 & 8'h77};
    end

    assign ext_req = cpu_req && !on_chip && !ack_here;
    always_comb begin
        cpu_avec = 1'b0;
        cpu_err = 1'b0;
        if (strobe) begin
            cpu_ack = 1'b1;
            cpu_rdata = cpu_word ? chip_rdata : cpu_addr[0] ? {8'd0, chip_rdata[7:0]} : {8'd0, chip_rdata[15:8]};
        end else if (ack_here) begin
            cpu_ack = 1'b1;
            cpu_rdata = {8'd0, 5'b00111, ack_level};   // 56 + level
        end else begin
            cpu_ack = ext_ack;
            cpu_err = ext_err;
            cpu_rdata = ext_rdata;
            cpu_avec = ext_avec;
        end
    end

    always_ff @(posedge clk) begin
        logic [SOURCES-1:0] raise, clear;
        int1_q <= int1_n;
        int2_q <= int2_n;
        raise = '0;
        raise[INT1] = !int1_n && int1_q;   // CHOICE: falling edge
        raise[INT2] = !int2_n && int2_q;
        raise[TIMER] = timer_irq;
        raise[UART_RX] = uart_rx_irq;
        raise[UART_TX] = uart_tx_irq;
        clear = ack_here ? served : '0;    // CHOICE: the acknowledge clears the request
        if (wr_lo && sel_lir) begin
            lir <= lane_wdata[7:0];
            clear[INT1] = clear[INT1] || lane_wdata[7];
            clear[INT2] = clear[INT2] || lane_wdata[3];
        end
        if (wr_lo && sel_picr1) begin
            picr1 <= lane_wdata[7:0];
            clear[I2C] = clear[I2C] || lane_wdata[7];
            clear[TIMER] = clear[TIMER] || lane_wdata[3];
        end
        if (wr_lo && sel_picr2) begin
            picr2 <= lane_wdata[7:0];
            clear[UART_RX] = clear[UART_RX] || lane_wdata[7];
            clear[UART_TX] = clear[UART_TX] || lane_wdata[3];
        end
        pending <= (pending & ~clear) | raise;

        if (wr_lo && sel_i2c) case (cpu_addr[3:1])
            3'd0: i2c_data <= lane_wdata[7:0];
            3'd1: i2c_address <= lane_wdata[7:0];
            3'd2: i2c_status <= lane_wdata[7:0];
            3'd3: i2c_control <= lane_wdata[7:0];
            3'd4: i2c_clock <= lane_wdata[4:0];
            default: ;
        endcase
        // Any access to IDR sets PIN and clears AL and AAS (table 51).
        if (strobe && lane_lo && sel_i2c && cpu_addr[3:1] == 3'd0)
            i2c_status <= (i2c_status | 8'h10) & 8'hf3;

        if (reset) begin
            lir <= 8'd0;
            picr1 <= 8'd0;
            picr2 <= 8'd0;
            pending <= '0;
            int1_q <= 1'b1;
            int2_q <= 1'b1;
            i2c_data <= 8'd0;
            i2c_address <= 8'd0;
            i2c_status <= 8'h10;           // PIN is "not pending"
            i2c_control <= 8'd0;
            i2c_clock <= 5'd0;
        end
    end
endmodule
