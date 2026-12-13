// SPDX-License-Identifier: MIT
`timescale 1ns/1ps

// Standalone 12 MHz 286 CPU boundary. These are normalized transfers, not the
// physical 80286 pins. The fabric backend supplies its own device wait states.
module pc286_cpu #(
    parameter integer FABRIC_HZ = 100_000_000
) (
    input  wire        clk, reset,
    input  wire        intr, nmi, hold_request,
    output wire        hlda, bus_lock,
    output wire        target_valid,
    output wire [3:0]  bus_status,  // 0 INTA, 5 MEMR, 6 MEMW, 9 IOR, A IOW, D CODE
    output wire [23:0] address,     // raw CPU address, before the board's A20 gate
    output wire [1:0]  byte_enable, // {~BHE#, ~A0}, data is NOT right justified
    output wire [15:0] wdata,
    input  wire        target_done, // one response to target_valid, on the fabric clock
    input  wire [15:0] rdata,
    output wire        halted, shutdown, error,
    output wire        cpu_tick, cycle_start, cycle_complete,
    output wire        retired,
    output wire [15:0] instruction_ip
);
    wire clock_enable;
    pc386_rate #(.N(12_000_000), .D(FABRIC_HZ)) cpu_rate (
        .clk(clk), .reset(reset), .tick(clock_enable)
    );
    assign cpu_tick = clock_enable && !reset;

    // Ts + Tc minimum. Launch the device in Tc and latch an early response.
    // Once missed, READY is sampled again at the next 12 MHz boundary.
    typedef enum logic [1:0] {IDLE, TS, TC} bus_phase_t;
    bus_phase_t phase;
    reg response_valid;
    reg [15:0] response_data;
    wire cpu_valid, bhe_n, control_error, unsupported_opcode, microcode_fault;
    wire have_response = response_valid || (target_valid && target_done);
    wire [15:0] cpu_data = response_valid ? response_data : rdata;

    assign target_valid = !reset && phase == TC && !response_valid;
    assign cycle_start = cpu_tick && phase == IDLE && cpu_valid;
    assign cycle_complete = cpu_tick && phase == TC && have_response;
    assign byte_enable = {!bhe_n, !address[0]};
    assign error = control_error || unsupported_opcode || microcode_fault;

    always @(posedge clk) begin
        if (reset) begin
            phase <= IDLE;
            response_valid <= 1'b0;
            response_data <= 16'd0;
        end else begin
            if (target_valid && target_done) begin
                response_data <= rdata;
                response_valid <= 1'b1;
            end
            if (cpu_tick) begin
                case (phase)
                    IDLE: if (cpu_valid) phase <= TS;
                    TS: phase <= TC;
                    TC: if (have_response) begin
                        phase <= IDLE;
                        response_valid <= 1'b0;
                    end
                    default: phase <= IDLE;
                endcase
            end
        end
    end

    // A stretched operand-read Tc is distinct from a busy prefetch or I/O.
    // SPK286 applies the extra wait only to instruction forms marked for it.
    wire read_wait = phase == TC && bus_status == 4'h5 && !have_response;
    /* verilator lint_off PINCONNECTEMPTY */
    spk286_profiled cpu (
        .clk(clk), .reset(reset), .ready(cycle_complete), .data_in(cpu_data),
        .execute_enable(1'b1), .timing_policy_request(2'd0),
        .historical_enable(1'b1), .cpu_boundary(cpu_tick), .timing_read_wait_event(read_wait),
        .intr(intr), .nmi(nmi), .hold_request(hold_request),
        .halted(halted), .shutdown(shutdown), .event_completed(),
        .debug_event_vector(), .debug_event_kind(), .debug_event_error_valid(),
        .debug_event_error_code(), .debug_fault_vector(), .debug_fault_error_code(),
        .debug_instruction_ip(instruction_ip), .debug_nmi_pending(), .debug_nmi_blocked(),
        .debug_sti_shadow(),
        .gpr_read_a_index(3'd0), .gpr_read_b_index(3'd0),
        .gpr_read_a_byte(1'b0), .gpr_read_b_byte(1'b0),
        .gpr_read_a_data(), .gpr_read_b_data(),
        .gpr_write_en(1'b0), .gpr_write_byte(1'b0), .gpr_write_index(3'd0),
        .gpr_write_data(16'd0), .ip_write_en(1'b0), .ip_write_data(16'd0),
        .flags_write_en(1'b0), .flags_write_data(16'd0), .flags_write_mask(16'd0),
        .segment_load_en(1'b0), .segment_load_index(2'd0), .segment_load_selector(16'd0),
        .segment_read_index(2'd0), .segment_offset(16'd0),
        .segment_selector(), .segment_base(), .segment_limit(), .segment_access(),
        .segment_address(), .redirect(1'b0), .control_error(control_error),
        .unsupported_opcode(unsupported_opcode), .debug_opcode(), .instruction_retired(retired),
        .microcode_fault(microcode_fault), .operand_blocked(),
        .debug_modrm(), .debug_displacement(), .debug_effective_offset(), .debug_operand_segment(),
        .fetch_request(1'b0), .fetch_request_ready(), .fetch_ready(1'b0), .fetch_valid(),
        .fetch_data(), .fetch_ip(), .fetch_count(), .fetch_blocked(),
        .address(address), .data_out(wdata), .data_oe(), .bus_valid(cpu_valid),
        .bus_write(), .bus_bhe_n(bhe_n), .bus_status(bus_status), .bus_lock(bus_lock), .hlda(hlda),
        .debug_cs(), .debug_cs_base(), .debug_ip(), .debug_flags(), .debug_gpr(),
        .debug_segment_selectors(), .debug_segment_bases(), .debug_segment_limits(),
        .debug_segment_access(), .debug_protected_msw(), .debug_gdtr_limit(), .debug_idtr_limit(),
        .debug_gdtr_base(), .debug_idtr_base(), .debug_ldtr_selector(), .debug_tr_selector(),
        .debug_ldtr_limit(), .debug_tr_limit(), .debug_ldtr_base(), .debug_tr_base(),
        .debug_fetch_cursor(), .debug_micro_pc(), .debug_micro_entry(), .debug_micro_instruction(),
        .debug_micro_active(), .debug_prefetch_count(), .debug_bus_state(), .debug_bus_transaction(),
        .debug_timing_cycle_count(), .debug_timing_biu_busy_cycles(), .debug_timing_accepted_transfers(),
        .debug_timing_ready_wait_cycles(), .debug_timing_prefetch_requests(),
        .debug_timing_prefetch_responses(), .debug_timing_queue_consumes(),
        .debug_timing_queue_empty_cycles(), .debug_timing_redirects(), .debug_timing_cancels(),
        .debug_timing_operand_wait_cycles(), .debug_timing_event_requests(),
        .debug_timing_event_completes(), .debug_timing_compatibility_delay_cycles(),
        .debug_timing_queue_count(), .debug_timing_schema_version(), .debug_timing_policy(),
        .debug_timing_policy_error(), .debug_timing_policy_locked(), .debug_timing_trace_valid(),
        .debug_timing_trace_cycle(), .debug_timing_trace_address(), .debug_timing_trace_status(),
        .debug_timing_trace_data(), .debug_timing_trace_lane_mask(), .debug_timing_trace_write(),
        .debug_timing_trace_owner(), .debug_timing_trace_lock(), .debug_timing_trace_hold(),
        .debug_timing_trace_hlda(), .debug_timing_trace_ready(), .debug_timing_trace_phase()
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
