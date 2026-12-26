// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070 DMA controller: two channels. SCC68070 data sheet section 8.
// See README.md beside this file.
//
// A channel moves operands between memory and a device. In single-address
// mode (both channels) one bus cycle at the memory address does it: the
// device, named by ack1 or ack2, takes the data the memory reads or supplies
// the data it is written. In dual-address mode (channel 2 with device type
// 00) the operand is read in one cycle and written in another, at the memory
// address and the device address.
//
// The controller is a bus master. It raises `want`, and runs its cycles on
// the m_* bus while `grant` is up; fes_68070_onchip grants between the CPU's
// own cycles. The m_* bus is fes_68070_cpu's: a request held until m_ack, a
// byte in the low byte of the data.
//
// On this bus a single-address cycle is a memory access. A device that sends
// puts its operand on dev_wdata while its ack is up; a device that receives
// takes the bus's read data when dtc is up.
//
// Not here: the rerun of a cycle ended by BERRN with HALTN, and other bus
// masters (BRN, BGN, BGACKN).
//
// The data sheet leaves these open, or says two things; the choices are
// marked CHOICE below.
//   - The transfer counter is 16 bits (section 8.5.12), though table 29
//     calls its high byte a dummy. A count written as zero is 65536.
//   - SCR2's four low bits are held (tables 38 and 39), though table 29
//     calls SCR a dummy. SCR1 reads $04: its counter always counts up.
//   - MACH and DACH read zero.
//   - Starting a channel whose status is not clear sets ERR and COC with
//     the timing error code, and stops it if it was active.
//   - Software abort of a channel that is not active does nothing.
//   - The interrupt is requested for as long as COC and INE are both set.
//     The channels have no pending-interrupt reset bit as the other
//     on-chip sources do, so clearing COC is what takes the request away.
//   - Reserved device types: channel 1 is always single-address; channel 2
//     is dual-address for 00 and single-address otherwise. Operand size
//     follows OS0 alone.
//   - A dual-address operand is paced by REQ2N like any other, does not
//     raise ack2 and does not look at DONEN. A word to or from an 8-bit
//     device goes high byte first.
//   - The acknowledge is raised at once; RDYN holds the bus request off
//     until it is seen, and is not looked at after that.
//   - The memory address counter of channel 2 steps as SCR2 says in both
//     modes; a counter steps after each cycle that ends without error.
module fes_68070_dma (
    input  logic        clk,
    input  logic        reset,

    // The registers at $80004000-$800040FF, a word at addr with byte lanes.
    input  logic [7:1]  addr,
    input  logic        wr_hi, wr_lo,
    input  logic [15:0] wdata,
    output logic [15:0] rdata,

    output logic        want,
    input  logic        grant,
    output logic        m_req,
    output logic        m_we,
    output logic        m_word,
    output logic [23:0] m_addr,
    output logic [15:0] m_wdata,
    input  logic        m_ack,
    input  logic        m_err,
    input  logic [15:0] m_rdata,

    input  logic        req1_n, req2_n,
    input  logic        rdy_n,
    input  logic        done_n,            // the device ends the operation
    input  logic [15:0] dev_wdata,
    output logic        ack1, ack2,
    output logic        dtc,               // the single-address cycle ending now moved its operand
    output logic        done_low,          // the last operand of the count is being moved
    output logic [1:0]  irq,               // channel 1, channel 2: held while COC and INE are set
    output logic [2:0]  level1, level2     // the level each is requested at
);
    // Index 0 is channel 1.
    logic        coc [2], ndt [2], err [2], active [2];
    logic [4:0]  code [2];
    logic        steal [2], to_memory [2], size_bit1 [2], word_op [2], enable [2];
    logic [1:0]  device_type [2];
    logic [2:0]  level [2];
    logic [15:0] count [2];
    logic [23:0] memory [2];
    logic [23:0] device;                   // channel 2 only
    logic        device_word;              // DS
    logic [1:0]  memory_step, device_step; // SCR2
    logic        pulse [2];                // a cycle-steal request not yet served
    logic        req1_q, req2_q;

    localparam logic [4:0] TIMING = 5'h02, BUS_MEMORY = 5'h09, BUS_DEVICE = 5'h0a, ABORT = 5'h11;

    // ---- Register reads. Reserved locations are the null register: ones.
    wire        second = addr[6];
    wire [7:0]  status = {coc[second], 1'b0, ndt[second], err[second], active[second], 3'b000};
    wire [7:0]  dcr = {steal[second], 1'b0, device_type[second],
                       second ? device_word : (size_bit1[0] || word_op[0]), 3'b000};
    wire [7:0]  ocr = {to_memory[second], 1'b0, size_bit1[second], word_op[second], 4'b0010};
    wire [7:0]  scr = second ? {4'b0000, memory_step, device_step} : 8'h04;
    wire [7:0]  ccr = {4'b0000, enable[second], level[second]};
    always_comb begin
        rdata = 16'hffff;
        if (!addr[7]) case (addr[5:1])
            5'h00: rdata = {status, 3'b000, code[second]};
            5'h02: rdata = {dcr, ocr};
            5'h03: rdata = {scr, ccr};
            5'h05: rdata = count[second];
            5'h06: rdata = {8'h00, memory[second][23:16]};
            5'h07: rdata = memory[second][15:0];
            5'h0a: if (second) rdata = {8'h00, device[23:16]};
            5'h0b: if (second) rdata = device[15:0];
            5'h16: rdata = {8'hff, 7'd0, second};
            default: ;
        endcase
    end

    // ---- The cycle being run.
    typedef enum logic [2:0] {E_IDLE, E_SINGLE, E_A, E_B, E_C} step_t;
    step_t step;
    logic        ch;                       // the channel being served
    logic        ready;                    // RDYN was seen
    logic [15:0] hold;                     // a dual-address operand between its cycles

    wire [1:0] request = {active[1] && (steal[1] ? pulse[1] : !req2_n),
                          active[0] && (steal[0] ? pulse[0] : !req1_n)};
    assign want = step != E_IDLE || request != 2'b00;

    wire word = word_op[ch];
    wire split = word && !device_word;     // a word through an 8-bit device port
    wire last = count[ch] == 16'd1;
    // Dual address: E_A reads, E_C writes, E_B is the device's cycle between.
    wire device_side = step == E_A ? to_memory[1] : step == E_B ? 1'b1 : !to_memory[1];
    wire single = step == E_SINGLE;
    wire running = step != E_IDLE;

    assign m_req = grant && (single ? ready : running);
    assign m_we = single ? to_memory[ch] : step == E_A ? 1'b0 : step == E_B ? !to_memory[1] : 1'b1;
    assign m_word = single || !device_side ? word : word && !split;
    assign m_addr = !single && device_side ? device : memory[ch];
    assign m_wdata = single ? dev_wdata :
                     !split ? hold :
                     device_side ? {8'h00, step == E_B ? hold[15:8] : hold[7:0]} : hold;
    // The acknowledge is up from the start of the device's cycle; the bus
    // request follows once RDYN has been seen, and then does not change.
    assign ack1 = grant && single && !ch;
    assign ack2 = grant && single && ch;
    assign dtc = m_ack && !m_err && m_req && single;
    assign done_low = grant && last && (single || (running && device_side));

    wire [23:0] operand_step = word ? 24'd2 : 24'd1;

    task automatic terminate(input logic which, input logic normal, input logic failed, input logic [4:0] why);
        active[which] <= 1'b0;
        coc[which] <= 1'b1;
        if (normal) ndt[which] <= 1'b1;
        if (failed) begin
            err[which] <= 1'b1;
            code[which] <= why;
        end
    endtask

    task automatic operand_done(input logic by_device);
        count[ch] <= count[ch] - 16'd1;
        step <= E_IDLE;
        if (last) terminate(ch, 1'b0, 1'b0, 5'd0);
        else if (by_device) terminate(ch, 1'b1, 1'b0, 5'd0);
    endtask

    always_ff @(posedge clk) begin
        req1_q <= req1_n;
        req2_q <= req2_n;

        case (step)
            E_IDLE: if (grant && request != 2'b00) begin
                logic pick;
                pick = !request[0];        // channel 1 first
                ch <= pick;
                pulse[pick] <= 1'b0;
                ready <= 1'b0;
                step <= pick && device_type[1] == 2'b00 ? E_A : E_SINGLE;
            end
            E_SINGLE: begin
                if (!rdy_n) ready <= 1'b1; // CHOICE: holds the bus request off, not the acknowledge
                if (m_req && m_ack) begin
                    if (m_err) begin
                        step <= E_IDLE;
                        terminate(ch, 1'b0, 1'b1, BUS_MEMORY);
                    end else begin
                        if (!ch || memory_step == 2'b01) memory[ch] <= memory[ch] + operand_step;
                        operand_done(!done_n);
                    end
                end
            end
            E_A, E_B, E_C: if (m_req && m_ack) begin
                if (m_err) begin
                    step <= E_IDLE;
                    terminate(1'b1, 1'b0, 1'b1, device_side ? BUS_DEVICE : BUS_MEMORY);
                end else begin
                    if (device_side) begin
                        if (device_step == 2'b01) device <= device + (split ? 24'd2 : operand_step);
                    end else if (memory_step == 2'b01) memory[1] <= memory[1] + operand_step;
                    if (!m_we) begin
                        if (!split || !device_side) hold <= m_rdata;
                        else if (step == E_A) hold[15:8] <= m_rdata[7:0];
                        else hold[7:0] <= m_rdata[7:0];
                    end
                    // Memory to device: read, write, and a second write for
                    // a split word. Device to memory: read, a second read
                    // for a split word, write.
                    case (step)
                        E_A: step <= to_memory[1] && !split ? E_C : E_B;
                        E_B: if (to_memory[1] || split) step <= E_C; else operand_done(1'b0);
                        default: operand_done(1'b0);
                    endcase
                end
            end
            default: step <= E_IDLE;
        endcase
        // After the pick above, so an edge on the clock of a pick is kept.
        if (!req1_n && req1_q) pulse[0] <= 1'b1;
        if (!req2_n && req2_q) pulse[1] <= 1'b1;

        // ---- Register writes. The CPU writes only when it has the bus, so
        // no cycle of the controller is under way.
        if (!addr[7]) begin
            if (wr_hi) case (addr[5:1])
                5'h00: begin               // CSR: a one clears
                    if (wdata[15]) coc[second] <= 1'b0;
                    if (wdata[13]) ndt[second] <= 1'b0;
                    if (wdata[12]) begin
                        err[second] <= 1'b0;
                        code[second] <= 5'd0;
                    end
                end
                5'h02: begin
                    steal[second] <= wdata[15];
                    device_type[second] <= wdata[13:12];
                    if (second) device_word <= wdata[11];
                end
                5'h03: if (second) {memory_step, device_step} <= wdata[11:8];
                5'h05: count[second][15:8] <= wdata[15:8];
                5'h07: memory[second][15:8] <= wdata[15:8];
                5'h0b: if (second) device[15:8] <= wdata[15:8];
                default: ;
            endcase
            if (wr_lo) case (addr[5:1])
                5'h02: begin
                    to_memory[second] <= wdata[7];
                    size_bit1[second] <= wdata[5];
                    word_op[second] <= wdata[4];
                end
                5'h03: begin
                    enable[second] <= wdata[3];
                    level[second] <= wdata[2:0];
                    if (wdata[4]) begin    // software abort; it also drops a start
                        if (active[second]) begin
                            terminate(second, 1'b0, 1'b1, ABORT);
                        end
                    end else if (wdata[7]) begin
                        if (coc[second] || ndt[second] || err[second] || active[second]) begin
                            terminate(second, 1'b0, 1'b1, TIMING);   // CHOICE
                        end else begin
                            active[second] <= 1'b1;
                            pulse[second] <= 1'b0;
                        end
                    end
                end
                5'h05: count[second][7:0] <= wdata[7:0];
                5'h06: memory[second][23:16] <= wdata[7:0];
                5'h07: memory[second][7:0] <= wdata[7:0];
                5'h0a: if (second) device[23:16] <= wdata[7:0];
                5'h0b: if (second) device[7:0] <= wdata[7:0];
                default: ;
            endcase
        end

        // The counters are not affected by reset (table 29).
        if (reset) begin
            step <= E_IDLE;
            req1_q <= 1'b1;
            req2_q <= 1'b1;
            ch <= 1'b0;
            ready <= 1'b0;
            device_word <= 1'b0;
            memory_step <= 2'b00;
            device_step <= 2'b00;
            for (int n = 0; n < 2; n++) begin
                coc[n] <= 1'b0;
                ndt[n] <= 1'b0;
                err[n] <= 1'b0;
                active[n] <= 1'b0;
                code[n] <= 5'd0;
                steal[n] <= 1'b0;
                to_memory[n] <= 1'b0;
                size_bit1[n] <= 1'b0;
                word_op[n] <= 1'b0;
                enable[n] <= 1'b0;
                device_type[n] <= 2'b00;
                level[n] <= 3'd0;
                pulse[n] <= 1'b0;
            end
        end
    end

    assign irq = {coc[1] && enable[1], coc[0] && enable[0]};
    assign level1 = level[0];
    assign level2 = level[1];
endmodule
