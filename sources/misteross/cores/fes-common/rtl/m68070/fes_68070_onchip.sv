// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070's on-chip side: the address decode that sends a supervisor
// access at $80000000-$BFFFFFFF to the on-chip registers, the timer, UART and
// I2C interface, and the interrupt control that turns every request into one
// level for the CPU and answers its acknowledge. SCC68070 data sheet sections
// 5.11, 5.12 and 9 to 12.
//
// It sits between fes_68070_cpu and the machine's bus. cpu_* is the CPU's
// bus; ext_* is the same bus for everything that is not on chip.
//
// The DMA controller is here too, and with it the arbitration: the
// controller is given the machine's bus between two of the CPU's cycles,
// never between the read and the write of a TAS, and the CPU waits while it
// has it. Channel 1 comes before channel 2. Other bus masters are not built.
//
// Not here: the MMU ($80008000 reads as reserved).
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - A reserved on-chip address is acknowledged, reads zero and ignores
//     writes. (The DMA controller's reserved locations read ones, which
//     the data sheet states.)
//   - A request is latched when its peripheral raises it and cleared by its
//     PIR bit or by the acknowledge that serves it. A DMA channel's is not
//     latched: it lasts while the channel's COC and INE are set.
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
    input  logic        cpu_lock,
    output logic        cpu_ack,
    output logic        cpu_err,
    output logic [15:0] cpu_rdata,
    output logic        cpu_avec,
    output logic [2:0]  cpu_ipl,

    // The machine's bus: address, data and function code are the CPU's, or
    // the DMA controller's while dma_owns.
    output logic        dma_owns,
    output logic        dma_we,
    output logic        dma_word,
    output logic [23:0] dma_addr,
    output logic [15:0] dma_wdata,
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
    input  logic        i2c_tick,          // one clk for each period of a quarter of the crystal frequency
    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out, t1_oe, t2_oe,
    input  logic        rxd, cts_n,
    output logic        txd,
    input  logic        scl_in, sda_in,
    output logic        scl_low, sda_low,

    input  logic        req1_n, req2_n, rdy_n, done_n,
    input  logic [15:0] dma_device_wdata,
    output logic        ack1, ack2, dtc, done_low
);
    wire acknowledge = cpu_fc == 3'b111;
    wire on_chip = !acknowledge && cpu_fc[2] && cpu_addr[31:30] == 2'b10;
    wire request = cpu_req && !dma_owns;   // the CPU waits while the controller has the bus
    wire strobe = request && on_chip;      // answered in the same clock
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
    wire sel_dma = cpu_addr[29:8] == 22'h000040;                       // $80004000-$800040FF

    // ---- DMA controller, and who has the machine's bus.
    logic [15:0] dma_rdata;
    logic [1:0]  dma_irq;
    logic [2:0]  dma_level1, dma_level2;
    logic        dma_want, dma_req, lock_held;
    fes_68070_dma dma (
        .clk, .reset,
        .addr(cpu_addr[7:1]), .wr_hi(wr_hi && sel_dma), .wr_lo(wr_lo && sel_dma),
        .wdata(lane_wdata), .rdata(dma_rdata),
        .want(dma_want), .grant(dma_owns),
        .m_req(dma_req), .m_we(dma_we), .m_word(dma_word), .m_addr(dma_addr), .m_wdata(dma_wdata),
        .m_ack(dma_owns && ext_ack), .m_err(ext_err), .m_rdata(ext_rdata),
        .req1_n, .req2_n, .rdy_n, .done_n, .dev_wdata(dma_device_wdata),
        .ack1, .ack2, .dtc, .done_low,
        .irq(dma_irq), .level1(dma_level1), .level2(dma_level2)
    );
    wire cpu_outside = request && !on_chip && !ack_here;
    always_ff @(posedge clk) begin
        if (dma_owns) dma_owns <= dma_want;
        else begin
            // Between cycles: none waiting, or this one answered now. A TAS
            // keeps the bus from its read to the end of its write.
            if (dma_want && !lock_held && (!cpu_outside || (ext_ack && !cpu_lock))) dma_owns <= 1'b1;
            if (cpu_outside && ext_ack) lock_held <= cpu_lock;
        end
        if (reset) begin
            dma_owns <= 1'b0;
            lock_held <= 1'b0;
        end
    end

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

    // ---- I2C: byte registers at the odd addresses.
    logic [7:0] i2c_rdata;
    logic       i2c_irq;
    fes_68070_i2c i2c (
        .clk, .reset, .tick(i2c_tick),
        .addr(cpu_addr[3:1]), .wr(wr_lo && sel_i2c), .rd(rd_lo && sel_i2c),
        .wdata(lane_wdata[7:0]), .rdata(i2c_rdata),
        .scl_in, .sda_in, .scl_low, .sda_low, .irq(i2c_irq)
    );

    // ---- Interrupt control. Sources in the order of data sheet table 6,
    // which settles two requests at one level: the acknowledged pins first,
    // then INT1N, INT2N, timer, UART receiver, UART transmitter, I2C, DMA
    // channel 1, DMA channel 2.
    localparam int INT1 = 0, INT2 = 1, TIMER = 2, UART_RX = 3, UART_TX = 4, I2C = 5, DMA1 = 6, DMA2 = 7,
                   SOURCES = 8;
    logic [7:0] lir, picr1, picr2;         // the PIR bits are never stored
    logic [SOURCES-1:0] pending;
    logic int1_q, int2_q;
    wire [SOURCES-1:0] asking = pending | {dma_irq, 6'b000000};

    logic [2:0] level [SOURCES];
    assign level[INT1] = lir[6:4];
    assign level[INT2] = lir[2:0];
    assign level[TIMER] = picr1[2:0];
    assign level[UART_RX] = picr2[6:4];
    assign level[UART_TX] = picr2[2:0];
    assign level[I2C] = picr1[6:4];
    assign level[DMA1] = dma_level1;
    assign level[DMA2] = dma_level2;

    wire [2:0] pin_level = !nmi_n ? 3'd7 : !in5_n ? 3'd5 : !in4_n ? 3'd4 : !in2_n ? 3'd2 : 3'd0;
    logic [2:0] chip_level;
    always_comb begin
        chip_level = 3'd0;
        for (int n = 0; n < SOURCES; n++)
            if (asking[n] && level[n] > chip_level) chip_level = level[n];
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
            if (asking[n] && level[n] == ack_level) served = SOURCES'(1) << n;
        if (ack_pin || ack_level == 3'd0) served = '0;
    end
    wire ack_here = request && acknowledge && served != '0;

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
        else if (sel_dma) chip_rdata = dma_rdata;
    end

    assign ext_req = dma_owns ? dma_req : cpu_outside;
    always_comb begin
        cpu_avec = 1'b0;
        cpu_err = 1'b0;
        if (dma_owns) begin
            cpu_ack = 1'b0;
            cpu_rdata = ext_rdata;
        end else if (strobe) begin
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
        raise[I2C] = i2c_irq;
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

        if (reset) begin
            lir <= 8'd0;
            picr1 <= 8'd0;
            picr2 <= 8'd0;
            pending <= '0;
            int1_q <= 1'b1;
            int2_q <= 1'b1;
        end
    end
endmodule
