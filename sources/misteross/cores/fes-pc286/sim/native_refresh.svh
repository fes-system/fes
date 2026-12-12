// SPDX-License-Identifier: MIT
// Inject only the rising edges at the PIT1 input of a second, identical
// 82C211. Leave the production timer and the regular AT tests untouched.
logic pit_request;
wire test_active, test_sysclk;
pc286_neat_refresh test_refresh (
    .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .pit_out1(pit_request),
    .hlda(hlda), .hold(test_hold), .active(test_active), .sysclk(test_sysclk)
);

task automatic refresh_test;
    // At 12 MHz BCLK the motherboard's PIT (100 MHz * 21 / 1760)
    // spans 352/35 clocks per count. PIT1 divides by 18. Keep the
    // fractional phase across requests, even when HLDA is delayed.
    localparam int PERIOD = 18 * 352;
    localparam int BIOS_TICK = (65536 * 352 + 17) / 35;
    int step, delay_count, waits, first_offset, last_offset;
    int start_pass, baseline, span, cases, progressed, decoded;
    int low, high;
    logic periodic;
    logic [15:0] counter;
    periodic = $test$plusargs("periodic");
    if (!$value$plusargs("step=%d", step)) step = 0;
    if (!$value$plusargs("delay=%d", delay_count)) delay_count = 17;
    if (!$value$plusargs("waits=%d", waits)) waits = 1;
    if (!$value$plusargs("first=%d", first_offset)) first_offset = 0;
    if (!$value$plusargs("last=%d", last_offset)) last_offset = 2000;
    assert (step inside {0, 1558, 2620} && delay_count inside {17, 18, 21} &&
            waits inside {0, 1} && first_offset >= 0 && last_offset >= first_offset)
        else $fatal(1, "invalid refresh sweep arguments");
    counter = {ram[1], ram[0]};
    {ram[3], ram[2]} = 16'(step);
    {ram[5], ram[4]} = 16'(delay_count);
    ram[6] = waits == 1 ? 8'h23 : 8'h03;
    // The short note window straddles the first low-to-high transition.
    start_pass = step == 0 ? 2 : step == 2620 ? 6 : 11;
    baseline = 0;
    span = 0;
    cases = 0;
    progressed = 0;
    decoded = 0;
    low = 32'h7fffffff;
    high = 0;
    for (int offset = -1; offset <= last_offset && offset < span;
         offset = offset == -1 ? first_offset : offset + 1) begin
        int tick, mark, event_count, due, requests, grants, length, held;
        int dispatches, decodes, read_at, min_rw, max_rw, elapsed, result;
        logic was_active;
        logic [15:0] phase_word, threshold;
        reset = 1;
        pit_request = 0;
        repeat (8) @(negedge clk);
        reset = 0;
        tick = 0;
        mark = -1;
        event_count = 0;
        due = offset * 35;
        requests = 0;
        grants = 0;
        length = 0;
        held = 0;
        dispatches = 0;
        decodes = 0;
        was_active = 0;
        read_at = -1;
        min_rw = 9999;
        max_rw = 0;
        phase_word = 0;
        threshold = 20000;
        elapsed = 0;
        while (tick < (periodic ? 1_600_000 : 16_000)) begin
            @(negedge clk);
            pit_request = 0;
            if (!cpu_tick) continue;
            tick++;
            assert (!halted && !board_hold && at.sysclk == test_sysclk)
                else $fatal(1, "unexpected clock or board request during refresh sweep");
            if (test_active) begin
                assert (hlda) else $fatal(1, "refresh lost HLDA");
                length++;
            end else if (was_active) begin
                assert (length == 8) else $fatal(1, "short or long REF");
                grants++;
                length = 0;
            end
            was_active = test_active;
            if (hlda) begin
                held++;
                if (bus.cpu.cpu.dispatch) dispatches++;
                if (bus.cpu.cpu.decode) decodes++;
            end
            if (step == 0) begin
                if (bus.cpu.cycle_complete && mem_write && mem_address == 24'(counter) && mem_wdata != 0) begin
                    event_count++;
                    assert (mem_wdata == 16'(event_count)) else $fatal(1, "lost calibration increment");
                end
            end else if (at.access && at.select_port_b) begin
                if (!at.cycle_write) begin
                    assert (read_at < 0) else $fatal(1, "repeated port B read");
                    read_at = tick;
                end else begin
                    event_count++;
                    phase_word += 16'(step);
                    assert (read_at >= 0 && at.cycle_wdata[1:0] ==
                            (event_count <= 2000 && phase_word > threshold ? 2'b11 : 2'b00))
                        else $fatal(1, "wrong gate at pass %0d", event_count);
                    threshold -= 20;
                    if (tick - read_at < min_rw) min_rw = tick - read_at;
                    if (tick - read_at > max_rw) max_rw = tick - read_at;
                    read_at = -1;
                end
            end
            if (mark < 0 && event_count == (periodic ? 1 : start_pass)) mark = tick;
            if (mark < 0) continue;
            if (due >= 0 && 35 * (tick - mark) >= due) begin
                pit_request = 1;
                requests++;
                due = periodic ? due + PERIOD : -1;
            end
            if (!periodic && offset < 0 && event_count == start_pass + 2 && span == 0)
                span = tick - mark;
            if (periodic ? (step == 0 ? tick - mark == BIOS_TICK : event_count == 2000)
                         : event_count == start_pass + 3) begin
                elapsed = tick - mark;
                break;
            end
        end
        assert (elapsed > 0 && at_configured && ram_wait == waits[0])
            else $fatal(1, "refresh workload timed out at %04h", bus.cpu.cpu.ip);
        if (offset < 0) begin
            baseline = elapsed;
            if (periodic) span = (PERIOD + 34) / 35;
            assert (requests == 0 && grants == 0 && held == 0 && span > 0)
                else $fatal(1, "invalid no-refresh control");
            // Regression baselines for the selected board and instruction
            // stream. These do not prescribe timings in the CPU.
            if (!periodic && step == 0)
                assert (elapsed == (waits == 1 ? 105 : 87))
                    else $fatal(1, "calibration control changed, got %0d clocks", elapsed);
            if (!periodic && step != 0 && waits == 1 && delay_count == 17)
                assert (elapsed == 1602 && min_rw == 20 && max_rw == 22)
                    else $fatal(1, "note control changed, got %0d clocks, IN to OUT %0d..%0d",
                                elapsed, min_rw, max_rw);
        end else begin
            if (periodic)
                assert (grants > 3000 && requests - grants inside {0, 1}) else $fatal(1, "lost refresh");
            else
                assert (requests == 1 && grants == 1 && held inside {11, 12})
                    else $fatal(1, "invalid single grant at offset %0d, held %0d", offset, held);
            cases++;
            progressed += int'(dispatches != 0);
            decoded += int'(decodes != 0);
        end
        result = periodic && step == 0 ? event_count - 1 : elapsed - baseline;
        if (offset >= 0 && result < low) low = result;
        if (offset >= 0 && result > high) high = result;
        if (periodic || $test$plusargs("details"))
            $display("REF offset=%0d ticks=%0d writes=%0d grants=%0d held=%0d dispatch=%0d decode=%0d rw=%0d..%0d result=%0d",
                     offset, elapsed, event_count, grants, held, dispatches, decodes,
                     step == 0 ? 0 : min_rw, max_rw, result);
    end
    assert (cases > 0) else $fatal(1, "no refresh phases tested");
    if (cases == span || $test$plusargs("queued"))
        assert (progressed > 0 && (step == 0 || decoded > 0))
            else $fatal(1, "no execution from queued instructions during HLDA");
    if (!periodic && cases == span && step == 0)
        assert (low == (waits == 1 ? 9 : 8) && high == 14)
            else $fatal(1, "calibration refresh cost changed to %0d..%0d", low, high);
    if (!periodic && cases == span && step != 0 && waits == 1 && delay_count == 17)
        assert (low == 6 && high == 14)
            else $fatal(1, "note refresh cost changed to %0d..%0d", low, high);
    $display("PC286 refresh step=%0d N=%0d waits=%0d periodic=%0d span=%0d phases=%0d dispatch=%0d decode=%0d result=%0d..%0d",
             step, delay_count, waits, periodic, span, cases, progressed, decoded, low, high);
endtask
