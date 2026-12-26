// SPDX-License-Identifier: GPL-3.0-or-later
// Atari ST's 16-bit external bus, backed by the shared full 68000 core.
// The fractional clock enables keep all logic in the system clock domain.
module st_cpu #(
    parameter integer SYSTEM_CLOCK_HZ = 52224000,
    parameter integer CPU_CLOCK_HZ = 8000000,
    parameter integer CPU_STEP_RAM = 0
) (
    input  wire         clk,
    input  wire         reset,
    output wire [23:1]  addr,
    output wire [15:0]  wdata,
    input  wire [15:0]  rdata,
    output wire         as_n,
    output wire         uds_n,
    output wire         lds_n,
    output wire         rw,
    input  wire         dtack_n,
    input  wire         berr_n,
    input  wire         vpa_n,
    input  wire [2:0]   ipl_n,
    output wire [2:0]   fc,
    output wire         phi1_enable,
    output wire         phi2_enable,
    output wire         peripheral_reset_n,
    output wire         halted_n
);
    localparam integer ACCUMULATOR_BITS = $clog2(SYSTEM_CLOCK_HZ);
    localparam logic [ACCUMULATOR_BITS:0] PHASE_STEP =
        (ACCUMULATOR_BITS + 1)'(2 * CPU_CLOCK_HZ);
    localparam logic [ACCUMULATOR_BITS:0] SYSTEM_TICKS =
        (ACCUMULATOR_BITS + 1)'(SYSTEM_CLOCK_HZ);

    logic [ACCUMULATOR_BITS-1:0] phase_accumulator;
    logic next_phase;
    wire phase_due;
    wire [ACCUMULATOR_BITS-1:0] phase_next;
    generate if (PHASE_STEP > 0 && PHASE_STEP <= SYSTEM_TICKS) begin : direct_phase
        // Compare the retained accumulator before adding. The two next-state
        // additions run in parallel; the selected value has the same residue.
        localparam logic [ACCUMULATOR_BITS-1:0] PHASE_BOUND =
            ACCUMULATOR_BITS'(SYSTEM_TICKS - PHASE_STEP);
        assign phase_due = phase_accumulator >= PHASE_BOUND;
        assign phase_next = phase_due ? phase_accumulator - PHASE_BOUND :
            phase_accumulator + ACCUMULATOR_BITS'(PHASE_STEP);
    end else begin : original_phase
        wire [ACCUMULATOR_BITS:0] phase_sum =
            {1'b0, phase_accumulator} + PHASE_STEP;
        assign phase_due = phase_sum >= SYSTEM_TICKS;
        assign phase_next = phase_due ? ACCUMULATOR_BITS'(phase_sum - SYSTEM_TICKS) :
            phase_sum[ACCUMULATOR_BITS-1:0];
    end endgenerate

    assign phi1_enable = !reset && phase_due && !next_phase;
    assign phi2_enable = !reset && phase_due && next_phase;

    always_ff @(posedge clk) begin
        if (reset) begin
            phase_accumulator <= '0;
            next_phase <= 1'b0;
        end else if (phase_due) begin
            phase_accumulator <= phase_next;
            next_phase <= !next_phase;
        end else begin
            phase_accumulator <= phase_next;
        end
    end

    // Nothing else masters the CPU bus and no 6800 peripheral uses E here, so
    // arbitration, the E clock and the bus enables stay unconnected.
    wire unused_e, unused_vma_n, unused_bg_n, unused_data_oe, unused_bus_oe;
    wire reset_instruction, double_fault;
    // The enables are three clocks apart or more (see the check below), which
    // leaves the two idle clocks that ADDR_REG needs.
    m68000 #(.ADDR_REG(1), .STEP_RAM(CPU_STEP_RAM)) cpu (
        .clk(clk),
        .rst(reset),
        .clk_en_p(phi1_enable),
        .clk_en_n(phi2_enable),
        .addr(addr),
        .as_n(as_n),
        .uds_n(uds_n),
        .lds_n(lds_n),
        .rw(rw),
        .data_in(rdata),
        .data_out(wdata),
        .data_oe(unused_data_oe),
        .fc(fc),
        .dtack_n(dtack_n),
        .berr_n(berr_n),
        .vpa_n(vpa_n),
        .vma_n(unused_vma_n),
        .e(unused_e),
        .ipl_n(ipl_n),
        .br_n(1'b1),
        .bg_n(unused_bg_n),
        .bgack_n(1'b1),
        .reset_in_n(!reset),
        .halt_in_n(!reset),
        .reset_out(reset_instruction),
        .halt_out(double_fault),
        .bus_oe(unused_bus_oe)
    );
    assign peripheral_reset_n = !reset_instruction;
    assign halted_n = !double_fault;

    initial begin
        if (CPU_CLOCK_HZ <= 0 || SYSTEM_CLOCK_HZ < 6 * CPU_CLOCK_HZ)
            $fatal(1, "st_cpu needs a positive CPU clock and system clock >= six times CPU clock");
    end
endmodule
