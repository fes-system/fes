// SH7091 core with on-chip peripheral routing and an external memory port.
module fes_sh7091 #(
    parameter logic [31:0] RESET_PC = 32'ha000_0000,
    parameter logic [15:0] RESET_CCR = 16'b0,
    parameter logic [11:0] RESET_FRQCR = 12'he0a,
    parameter bit DOUBLE_CPU_CLOCK = 0,
    parameter bit ONE_HOT_STAGE = 0,
    parameter bit STOP_ON_RESET_EXCEPTION = 0,
    parameter bit STREAM_WRAM_REFILL = 0,
    parameter bit POST_TA_SQ = 0
) (
`ifdef FES_DC_GAPC_DIAGNOSTIC
    input logic [1:0] trace_gapk_holly_irq_sources,
    output logic [1:0] trace_gapk_cpu_irq_sources,
    output logic [6:0] trace_gapk_cpu_base,
    output logic trace_gapk_bus_phase,trace_gapk_irq_take,trace_gapk_sleep_exit,
`endif
    input  logic        clk, cpu_clk,
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic        trace_cpu_owner, trace_gap_cpu_abort,
`endif
    input  logic        reset,
    input  logic        bus_tick, watchdog_tick,
    output logic [1:0]  watchdog_reset,
    output logic [11:0] frequency_control,
    output logic        frequency_change,
    output logic [1:0]  processor_status,
    output logic        standby, deep_sleep, peripheral_high_z, peripheral_pullup,
    input  logic        peripheral_tick, rtc_tick, tclk,
    input  logic        sci_rxd, sci_sck, scif_rxd, scif_cts_n, scif_tick,
    output logic        sci_txd, sci_txd_enable, sci_sck_out, sci_sck_enable,
    output logic        scif_txd, scif_txd_enable, scif_rts_n,
    input  logic [19:0] gpio_in,
    output logic [19:0] gpio_out, gpio_oe, gpio_pullup,
    input  logic        capture_ack,
    input  logic [1:0]  dreq_n,
    output logic [1:0]  dreq_ack,
    output logic        tclk_output_enable, tclk_output, capture_dma,
    input  logic        ddt_valid,
    input  logic [1:0]  ddt_kind,
    input  logic [63:0] ddt_command,
    output logic        ddt_ready,
    output logic        device_valid, device_write, device_last, device_unit_done,
    output logic [1:0]  device_channel,
    output logic [3:0]  device_mask,
    output logic [31:0] device_wdata,
    input  logic        device_ready,
    input  logic [31:0] device_rdata,
    input  logic [3:0]  irq_level,
    input  logic [11:0] irq_event,
    input  logic        nmi,
    input  logic        nmi_while_blocked,
    output logic        irq_ack,
    output logic        mem_valid,
    output logic        mem_lock,
    output logic        mem_sq, mem_read_line, mem_dma_line, sq_posted,
    output logic [3:0]  mem_rmask,
    input  logic        mem_ready, mem_post_ready,
    output logic [31:0] mem_addr,
    output logic [3:0]  mem_wstrb,
    output logic [31:0] mem_wdata,
    output logic [14:0] mem_preview,
    output logic [223:0] mem_victim,
    input logic mem_rvalid, mem_r_last, mem_pair,
    input logic [31:0] mem_first,
    input  logic [31:0] mem_rdata,
    output logic [1:0]  refresh_irq,
    output logic [1:0]  sdram_command,
    output logic        sdram_mode_set,
    output logic [11:0] sdram_mode_address,
    output logic        retired,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [31:0] mvc_pc,
    output logic [1:0] mvc_gate,
    output logic [7:0] soul_cpu_samples,
    output logic [1:0] soul_posted_samples,
    output logic [5:0] soul_cpu_details,
`endif
    output logic [31:0] retired_pc,
    output logic [3:0]  fault,
    output logic [31:0] fault_pc,
    output logic [31:0] trace_channel2
);
    logic system_reset, power_reset, peripheral_reset, core_valid, cpu_valid, cpu_rvalid;
    logic peripheral_restart_pending, peripheral_restart, dma_idle;
    logic gpio_select, gpio_rvalid, gpio_irq, gpio_port_enable;
    logic [31:0] gpio_rdata;
    logic nmi_request, nmi_ack, nmi_block_override, watchdog_irq, wdt_select, wdt_rvalid;
    logic [31:0] wdt_rdata, rtc_rdata;
    logic rtc_select, rtc_rvalid, rtc_tmu_tick;
    logic [2:0] rtc_irq;
    logic [31:0] cpu_rdata, bsc_rdata, tmu_rdata, intc_rdata;
    logic [3:0] timer_irq;
    logic [15:0] cpu_irq_above_mask;
    logic [11:0] cpu_irq_event;
    logic cpu_irq_ack, tmu_select, tmu_rvalid, intc_select, intc_rvalid, local_select;
    logic bsc_select, bsc_rvalid, dmac_select, dmac_rvalid, cpu_ext_ready, cpu_ext_rvalid;
    logic cpu_lock, cpu_sq, cpu_read_line, dma_valid, dma_burst, dma_ready, dma_rvalid, capture_accept;
    logic [3:0] cpu_rmask, cpu_wstrb, dma_rmask, dma_wstrb;
    logic [4:0] dma_irq;
`ifdef FES_DC_STUB_SERIAL
    logic [3:0] sci_irq, scif_irq;
    logic [1:0] serial_select, serial_rvalid, unused_dma_serial;
    // Nothing is attached to either serial port. Their inputs are not sampled.
    wire unused_serial_pins = &{1'b0, sci_rxd, sci_sck, scif_rxd, scif_cts_n, scif_tick};
`else
    logic [3:0] sci_irq, scif_irq, serial_request;
    logic [1:0] sci_ready, scif_ready;
    logic [1:0] serial_select, serial_grant, serial_dma_owner, serial_rvalid, dma_serial;
`endif
    logic dma_ext_ready, dma_ext_rvalid;
    logic [31:0] sci_rdata, scif_rdata, dma_rdata;
    logic [31:0] cpu_addr, cpu_wdata, dma_addr, dma_wdata, dmac_rdata, capture_value;

    // RTC, TMU and SCIF use the upper half of their 1 MiB pages.
    // Only the BSC uses the mode window selector and full SDRAM offset.
    // Keep the original address on the external bus and DMA.
    logic [1:0] cpu_io_page;
    wire [31:0] local_addr = {{8{cpu_io_page[0]}}, cpu_addr[23:20], 12'b0, cpu_addr[7:0]};
    wire [31:2] upper_addr = {{8{cpu_io_page[1]}}, cpu_addr[23:20], 12'h800, cpu_addr[7:2]};
    wire [31:2] bsc_addr = {local_addr[31:19], cpu_addr[18], 6'b0, cpu_addr[11:2]};

    logic sleeping, standby_wake, standby_ready, oscillator_enabled;
    logic cpg_select, cpg_rvalid, sci_stop, scif_stop;
    logic [4:0] module_stop;
    logic [31:0] cpg_rdata;

    assign sci_stop = standby || module_stop[0];
    assign scif_stop = standby || module_stop[3];
    assign system_reset = reset || (|watchdog_reset);
    assign power_reset = reset || watchdog_reset[0];
    assign peripheral_reset = system_reset || peripheral_restart;
    // A retired SQ PREF may overlap computation but no later CPU request
    // (including a local register write) can pass the posted packet.
    assign cpu_valid = core_valid && !sq_posted;
`ifdef FES_DC_STUB_SERIAL
    wire local_ready = local_select && !sq_posted;
`else
    wire local_ready = local_select && !(|(serial_select & serial_grant)) && !sq_posted;
`endif

    wire core_clk = DOUBLE_CPU_CLOCK ? cpu_clk : clk;
    logic bus_edge;
    logic [3:0] core_events, bus_events;
    assign {cpu_irq_ack, nmi_ack, peripheral_restart, standby_wake} = bus_events;
    if (DOUBLE_CPU_CLOCK) begin : related_clocks
        // Both PLL outputs have zero phase shift. This equality holds before
        // their shared rising edge, and is false before the intervening CPU edge.
        logic bus_phase = 0, sampled_phase = 0;
        logic [3:0] previous_events;
        always_ff @(posedge clk)
            bus_phase <= !bus_phase;
        always_ff @(posedge cpu_clk) begin
            sampled_phase <= bus_phase;
            previous_events <= system_reset ? '0 : core_events;
        end
        assign bus_edge = sampled_phase == bus_phase;
        // Capture events from either processor edge at the next bus edge.
        assign bus_events = core_events | previous_events;
    end else begin : common_clock
        assign bus_edge = 1'b1;
        assign bus_events = core_events;
    end

`ifdef FES_DC_LEAN_TELEMETRY
    logic [3:0] soul_cpu_sample, soul_cpu_previous, soul_cpu_older;
    // A posted PREF can retire early, then block the following bus request.
    // Attribute that ordering wait to SQ even when the new request is a load.
    wire soul_posted_wait = sq_posted && core_valid;
    wire [3:0] soul_cpu_role = soul_posted_wait ?
                               {soul_cpu_sample[3], 3'b100} : soul_cpu_sample;
    // At a Holly edge these are the two preceding SH-4 edges, each once.
    logic posted_previous, posted_older;
    logic [2:0] soul_cpu_detail, detail_previous, detail_older;
    always_ff @(posedge core_clk) begin
        posted_previous <= !system_reset && soul_posted_wait;
        posted_older <= posted_previous;
        soul_cpu_previous <= system_reset ? 4'b0 : soul_cpu_role;
        soul_cpu_older <= soul_cpu_previous;
        detail_previous <= system_reset || soul_posted_wait ? 3'd0 : soul_cpu_detail;
        detail_older <= detail_previous;
    end
    assign soul_cpu_samples = {DOUBLE_CPU_CLOCK ? soul_cpu_older : 4'b0, soul_cpu_previous};
    assign soul_posted_samples = {DOUBLE_CPU_CLOCK && posted_older, posted_previous};
    assign soul_cpu_details = {DOUBLE_CPU_CLOCK ? detail_older : 3'd0, detail_previous};
`endif

    logic [3:0] sq_tap_index;
    logic [31:0] sq_tap_data;
    fes_sh4 #(.POST_TA_SQ(POST_TA_SQ), .RESET_PC(RESET_PC), .RESET_CCR(RESET_CCR),
              .STOP_ON_RESET_EXCEPTION(STOP_ON_RESET_EXCEPTION), .ONE_HOT_STAGE(ONE_HOT_STAGE),
              .STREAM_WRAM_REFILL(STREAM_WRAM_REFILL)) cpu (
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,
`endif
        .clk(core_clk), .reset(system_reset), .manual_reset(watchdog_reset[1] && !reset),
        .irq_above_mask(cpu_irq_above_mask), .irq_event(cpu_irq_event),
        .peripheral_restart_ready(dma_idle && !sq_posted), .peripheral_restart_pending, .peripheral_restart(core_events[1]),
        .sleeping, .standby, .standby_wake(core_events[0]), .standby_ready,
        .nmi(nmi_request), .nmi_while_blocked(nmi_while_blocked || nmi_block_override), .irq_ack(core_events[3]), .nmi_ack(core_events[2]),
        .mem_valid(core_valid), .mem_ready(bus_edge && (local_ready || cpu_ext_ready)),
        .sq_tap_index, .sq_tap_data, .sq_draining(sq_posted), .sq_bus_edge(bus_edge),
        .mem_sq_ready(bus_edge && cpu_ext_ready), .mem_lock(cpu_lock), .mem_sq(cpu_sq),
        .mem_rmask(cpu_rmask), .mem_addr(cpu_addr), .mem_io_page(cpu_io_page), .mem_wstrb(cpu_wstrb), .mem_wdata(cpu_wdata), .mem_victim, .mem_preview,
        .mem_read_line(cpu_read_line), .mem_r_last(bus_edge && mem_r_last),
        .mem_rvalid(bus_edge ? cpu_rvalid : cpu_ext_rvalid && mem_pair),
        .mem_rdata(bus_edge ? cpu_rdata : mem_first),
`ifdef FES_DC_LEAN_TELEMETRY
        .mvc_pc, .mvc_gate, .soul_cpu_sample, .soul_cpu_detail,
`endif
        .retired, .retired_pc, .fault, .fault_pc
    );

`ifdef VERILATOR
    assert property (@(posedge core_clk) core_valid |->
        cpu_io_page == {&cpu_addr[31:24] && cpu_addr[19:8] == 12'h800,
                         (&cpu_addr[31:24] && ~|cpu_addr[19:8]) ||
                         cpu_addr[31:12] inside {20'hff900, 20'hff940}});
`endif

    // SH-4 on-chip performance counters. Software reads high/low/high to
    // retry a sample that straddles a low-word rollover.
    logic [1:0] pm_control_select, pm_high_select, pm_low_select;
    logic [31:0] pm_read_value [2];
    for (genvar n = 0; n < 2; n++) begin : performance_counter
        logic [15:0] control;
        logic [47:0] count;
        assign pm_control_select[n] = local_addr == 32'hff00_0084 + 4*n;
        assign pm_high_select[n] = local_addr == 32'hff10_0004 + 8*n;
        assign pm_low_select[n] = local_addr == 32'hff10_0008 + 8*n;
        wire control_write = cpu_valid && bus_edge && pm_control_select[n] && cpu_wstrb == 4'b0011;
        always_ff @(posedge core_clk) begin
            if (system_reset) begin
                control <= '0;
                count <= '0;
            end else begin
                if (control_write)
                    control <= cpu_wdata[15:0] & 16'hc13f;
                if (control_write && cpu_wdata[13])
                    count <= '0;
                else if (control[15:14] == 2'b11 && control[5:0] == 6'h23)
                    count <= count + (control[8] ? 48'd12 : 48'd1);
            end
        end
        assign pm_read_value[n] =
            ({32{pm_control_select[n] && cpu_rmask == 4'b0011}} & {16'b0, control}) |
            ({32{pm_high_select[n] && cpu_rmask == 4'b1111}} & {16'b0, count[47:32]}) |
            ({32{pm_low_select[n] && cpu_rmask == 4'b1111}} & count[31:0]);
    end
    wire pm_select = |(pm_control_select | pm_high_select | pm_low_select);
    logic pm_rvalid;
    logic [31:0] pm_rdata;
    always_ff @(posedge clk) begin
        pm_rvalid <= !system_reset && cpu_valid && pm_select && cpu_wstrb == 0;
        if (cpu_valid && pm_select && cpu_wstrb == 0)
            pm_rdata <= pm_read_value[0] | pm_read_value[1];
    end

    fes_sh7091_bsc bsc (
        .clk, .reset(peripheral_reset), .power_reset, .bus_tick(bus_tick && !standby), .request(cpu_valid), .address(bsc_addr),
        .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata), .selected(bsc_select),
        .rvalid(bsc_rvalid), .port_enable(gpio_port_enable), .rdata(bsc_rdata), .refresh_irq, .sdram_command,
        .sdram_mode_set, .sdram_mode_address
    );

    fes_sh7091_gpio gpio (
        .clk, .reset(peripheral_reset), .power_reset, .bus_tick, .port_enable(gpio_port_enable),
        .request(cpu_valid), .address(local_addr[31:2]), .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata),
        .selected(gpio_select), .rvalid(gpio_rvalid), .rdata(gpio_rdata), .irq(gpio_irq),
        .pins_in(gpio_in), .pins_out(gpio_out), .pins_oe(gpio_oe), .pins_pullup(gpio_pullup)
    );

    fes_sh7091_cpg #(.RESET_FRQCR(RESET_FRQCR)) cpg (
        .clk, .reset(peripheral_reset), .power_reset, .watchdog_reset(|watchdog_reset),
        .request(cpu_valid), .address(local_addr[31:2]), .rmask(cpu_rmask), .wstrb(cpu_wstrb),
        .wdata(cpu_wdata[11:0]), .selected(cpg_select), .rvalid(cpg_rvalid), .rdata(cpg_rdata),
        .sleeping, .frequency_control, .frequency_change, .module_stop,
        .processor_status, .standby, .deep_sleep, .peripheral_high_z, .peripheral_pullup
    );

    fes_sh7091_tmu tmu (
        .clk, .reset(peripheral_reset), .stopped(module_stop[2]), .bus_standby(standby),
        .peripheral_tick, .rtc_tick(rtc_tmu_tick), .tclk, .request(cpu_valid), .address(upper_addr),
        .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata), .selected(tmu_select),
        .rvalid(tmu_rvalid), .rdata(tmu_rdata), .timer_irq, .tclk_output_enable, .capture_dma,
        .capture_ack(capture_ack || capture_accept), .capture_value
    );

`ifdef FES_DC_GAPC_DIAGNOSTIC
    logic [1:0] trace_gapk_intc_sources;
    logic trace_gapk_external_registered;
    assign trace_gapk_bus_phase=bus_edge;
    always_ff @(posedge clk)
        trace_gapk_intc_sources <= peripheral_reset ? '0 : trace_gapk_holly_irq_sources;
    assign trace_gapk_cpu_irq_sources=trace_gapk_external_registered ? trace_gapk_intc_sources : '0;
`endif
    fes_sh7091_intc intc (
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_gapk_external_registered,
`endif
        .clk, .reset(peripheral_reset), .bus_tick, .standby, .nmi, .nmi_ack, .nmi_request, .nmi_block_override,
        .request(cpu_valid), .address(local_addr[31:2]),
        .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata[15:0]), .selected(intc_select),
        .rvalid(intc_rvalid), .rdata(intc_rdata),
        .ext_level(standby && !oscillator_enabled ? 4'b0 : irq_level), .ext_event(irq_event),
        .timer_irq(standby ? 4'b0 : timer_irq), .refresh_irq,
        .dma_irq(standby || module_stop[4] ? 5'b0 : dma_irq), .rtc_irq,
        .sci_irq(module_stop[0] ? 4'b0 : sci_irq), .scif_irq(module_stop[3] ? 4'b0 : scif_irq),
        .gpio_irq(gpio_irq && !standby), .watchdog_irq,
        .cpu_ack(cpu_irq_ack), .cpu_above_mask(cpu_irq_above_mask),
        .cpu_event(cpu_irq_event), .ext_ack(irq_ack)
    );

    logic dma_line;
    fes_sh7091_dmac #(.LINE_READS(STREAM_WRAM_REFILL)) dmac (
        .mem_unit_read(dma_line), .mem_r_last,
        .clk, .reset(peripheral_reset), .nmi(nmi_request),
        .pause(standby || deep_sleep || module_stop[4] || peripheral_restart_pending), .idle(dma_idle), .stopped(module_stop[4]), .reg_request(cpu_valid), .reg_addr(local_addr[31:2]),
        .reg_rmask(cpu_rmask), .reg_wstrb(cpu_wstrb), .reg_wdata(cpu_wdata), .reg_selected(dmac_select),
        .reg_rvalid(dmac_rvalid), .reg_rdata(dmac_rdata), .dreq_n, .dreq_ack, .irq(dma_irq),
        .ddt_valid, .ddt_kind, .ddt_command, .ddt_ready,
        .device_valid, .device_write, .device_last, .device_unit_done, .device_channel, .device_mask,
        .device_wdata, .device_ready, .device_rdata,
        .capture_pending(capture_dma), .capture_value, .capture_accept,
`ifdef FES_DC_STUB_SERIAL
        // A channel that selects a serial resource (CHCR.RS 8 to 11) is never requested.
        .serial_request(4'b0), .mem_valid(dma_valid), .mem_burst(dma_burst), .mem_serial(unused_dma_serial), .mem_ready(dma_ready),
`else
        .serial_request(serial_request & {{2{!scif_stop}}, {2{!sci_stop}}}), .mem_valid(dma_valid), .mem_burst(dma_burst), .mem_serial(dma_serial), .mem_ready(dma_ready),
`endif
        .mem_addr(dma_addr), .mem_wdata(dma_wdata), .mem_rmask(dma_rmask), .mem_wstrb(dma_wstrb),
        .mem_rvalid(dma_rvalid), .mem_rdata(dma_rdata), .trace_channel2
    );

    fes_sh7091_wdt wdt (
        .clk, .reset, .tick(watchdog_tick), .standby, .standby_wake, .standby_ready, .request(cpu_valid),
        .address(local_addr[31:2]), .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata[15:0]),
        .selected(wdt_select), .rvalid(wdt_rvalid), .rdata(wdt_rdata),
        .interval_irq(watchdog_irq), .reset_request(watchdog_reset)
    );

    fes_sh7091_rtc rtc (
        .clk, .reset(peripheral_reset), .power_reset, .tick(rtc_tick), .stopped(module_stop[1]),
        .request(cpu_valid), .address(upper_addr), .rmask(cpu_rmask), .wstrb(cpu_wstrb),
        .wdata(cpu_wdata[15:0]), .selected(rtc_select), .rvalid(rtc_rvalid), .rdata(rtc_rdata),
        .irq(rtc_irq), .tmu_tick(rtc_tmu_tick), .clock_out(tclk_output), .oscillator_enabled
    );

`ifdef FES_DC_STUB_SERIAL
    // Register stubs: only the CPU reaches them and the DMAC owns no serial beat.
    assign serial_select[0] = local_addr[31:5] == 27'h7ff0000;
    assign serial_select[1] = upper_addr[31:6] == 26'h3ffa000;
    assign dma_ready = dma_ext_ready;
    assign dma_rvalid = dma_ext_rvalid;
    assign dma_rdata = mem_rdata;
    assign {sci_txd, sci_txd_enable, sci_sck_out, sci_sck_enable} = 4'b1010;
    assign {scif_txd, scif_txd_enable, scif_rts_n} = 3'b101;

    fes_sh7091_sci sci (
        .clk, .reset(peripheral_reset), .stopped(sci_stop), .request(cpu_valid && serial_select[0]),
        .index(cpu_addr[5:2]), .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata[7:0]),
        .rvalid(serial_rvalid[0]), .rdata(sci_rdata), .irq(sci_irq)
    );

    fes_sh7091_scif scif (
        .clk, .reset(peripheral_reset), .stopped(scif_stop), .request(cpu_valid && serial_select[1]),
        .index(cpu_addr[5:2]), .rmask(cpu_rmask), .wstrb(cpu_wstrb), .wdata(cpu_wdata[7:0]),
        .rvalid(serial_rvalid[1]), .rdata(scif_rdata), .irq(scif_irq)
    );

`else
    // A DMA beat targeting the serial block holds that local register port
    // for one cycle. A CPU request to the same block retries on the next cycle.
    assign serial_select[0] = local_addr[31:5] == 27'h7ff0000;
    assign serial_select[1] = upper_addr[31:6] == 26'h3ffa000;
    assign serial_grant[0] = dma_valid && dma_serial[0] && !sci_stop && sci_ready[dma_wstrb == 0];
    assign serial_grant[1] = dma_valid && dma_serial[1] && !scif_stop && scif_ready[dma_wstrb == 0];
    assign dma_ready = (|dma_serial) ? (|serial_grant) : dma_ext_ready;
    assign dma_rvalid = dma_ext_rvalid || (|(serial_rvalid & serial_dma_owner));
    assign dma_rdata = ({32{dma_ext_rvalid}} & mem_rdata) |
                       ({32{serial_rvalid[0] && serial_dma_owner[0]}} & sci_rdata) |
                       ({32{serial_rvalid[1] && serial_dma_owner[1]}} & scif_rdata);

    always_ff @(posedge clk)
        serial_dma_owner <= peripheral_reset ? 2'b0 : serial_grant;

    fes_sh7091_sci sci (
        .clk, .reset(peripheral_reset), .peripheral_tick, .stopped(sci_stop),
        .request(serial_grant[0] || (cpu_valid && serial_select[0])), .dma_access(serial_grant[0]),
        .index(serial_grant[0] ? dma_addr[5:2] : cpu_addr[5:2]),
        .rmask(serial_grant[0] ? dma_rmask : cpu_rmask), .wstrb(serial_grant[0] ? dma_wstrb : cpu_wstrb),
        .wdata(serial_grant[0] ? dma_wdata[7:0] : cpu_wdata[7:0]), .rvalid(serial_rvalid[0]), .rdata(sci_rdata),
        .rxd(sci_rxd), .sck_in(sci_sck), .txd(sci_txd), .txd_enable(sci_txd_enable),
        .sck_out(sci_sck_out), .sck_enable(sci_sck_enable),
        .irq(sci_irq), .dma_request(serial_request[1:0]), .dma_ready(sci_ready)
    );

    fes_sh7091_scif scif (
        .clk, .reset(peripheral_reset), .peripheral_tick, .external_tick(scif_tick), .stopped(scif_stop),
        .request(serial_grant[1] || (cpu_valid && serial_select[1])), .dma_access(serial_grant[1]),
        .index(serial_grant[1] ? dma_addr[5:2] : cpu_addr[5:2]),
        .rmask(serial_grant[1] ? dma_rmask : cpu_rmask), .wstrb(serial_grant[1] ? dma_wstrb : cpu_wstrb),
        .wdata(serial_grant[1] ? dma_wdata[7:0] : cpu_wdata[7:0]), .rvalid(serial_rvalid[1]), .rdata(scif_rdata),
        .rxd(scif_rxd), .cts_n(scif_cts_n), .txd(scif_txd), .txd_enable(scif_txd_enable), .rts_n(scif_rts_n),
        .irq(scif_irq), .dma_request(serial_request[3:2]), .dma_ready(scif_ready)
    );

`endif
    fes_sh7091_bus #(.POST_TA_SQ(POST_TA_SQ)) bus_mux (
        .clk, .reset, .abort(peripheral_reset), .sq_posted, .sq_tap_index, .sq_tap_data,
        .cpu_valid(cpu_valid && !local_select), .cpu_lock, .cpu_sq, .cpu_read_line,
        .cpu_addr, .cpu_wdata, .cpu_rmask, .cpu_wstrb, .cpu_ready(cpu_ext_ready), .cpu_rvalid(cpu_ext_rvalid),
`ifdef FES_DC_STUB_SERIAL
        .dma_valid, .dma_burst, .dma_addr, .dma_wdata, .dma_rmask, .dma_wstrb,
`else
        .dma_valid(dma_valid && !(|dma_serial)), .dma_burst, .dma_addr, .dma_wdata, .dma_rmask, .dma_wstrb,
`endif
        .dma_ready(dma_ext_ready), .dma_rvalid(dma_ext_rvalid), .dma_line, .mem_dma_line,
        .mem_valid, .mem_lock, .mem_sq, .mem_addr, .mem_wdata, .mem_rmask, .mem_wstrb, .mem_ready, .mem_post_ready, .mem_rvalid,
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_cpu_owner,
`endif
        .mem_read_line, .mem_r_last
    );

`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign trace_gap_cpu_abort = (|watchdog_reset) || peripheral_restart;
`endif
`ifdef VERILATOR
    assert property (@(posedge core_clk) core_valid && bsc_select |-> bsc_addr == cpu_addr[31:2]);
    assert property (@(posedge core_clk) core_valid && local_select && !bsc_select |->
        (cpu_addr[19] ? upper_addr : local_addr[31:2]) == cpu_addr[31:2]);
`endif
    assign local_select = pm_select || bsc_select || cpg_select || gpio_select || tmu_select || intc_select || dmac_select || wdt_select || rtc_select || (|serial_select);
`ifdef FES_DC_STUB_SERIAL
    assign cpu_rvalid = pm_rvalid || bsc_rvalid || cpg_rvalid || gpio_rvalid || tmu_rvalid || intc_rvalid || dmac_rvalid || wdt_rvalid || rtc_rvalid || (|serial_rvalid) || cpu_ext_rvalid;
    assign cpu_rdata = ({32{pm_rvalid}} & pm_rdata) | ({32{bsc_rvalid}} & bsc_rdata) | ({32{cpg_rvalid}} & cpg_rdata) |
                       ({32{gpio_rvalid}} & gpio_rdata) | ({32{tmu_rvalid}} & tmu_rdata) |
                       ({32{intc_rvalid}} & intc_rdata) | ({32{dmac_rvalid}} & dmac_rdata) |
                       ({32{wdt_rvalid}} & wdt_rdata) | ({32{rtc_rvalid}} & rtc_rdata) |
                       ({32{serial_rvalid[0]}} & sci_rdata) |
                       ({32{serial_rvalid[1]}} & scif_rdata) |
                       ({32{cpu_ext_rvalid}} & mem_rdata);
`else
    assign cpu_rvalid = pm_rvalid || bsc_rvalid || cpg_rvalid || gpio_rvalid || tmu_rvalid || intc_rvalid || dmac_rvalid || wdt_rvalid || rtc_rvalid || (|(serial_rvalid & ~serial_dma_owner)) || cpu_ext_rvalid;
    assign cpu_rdata = ({32{pm_rvalid}} & pm_rdata) | ({32{bsc_rvalid}} & bsc_rdata) | ({32{cpg_rvalid}} & cpg_rdata) |
                       ({32{gpio_rvalid}} & gpio_rdata) | ({32{tmu_rvalid}} & tmu_rdata) |
                       ({32{intc_rvalid}} & intc_rdata) | ({32{dmac_rvalid}} & dmac_rdata) |
                       ({32{wdt_rvalid}} & wdt_rdata) | ({32{rtc_rvalid}} & rtc_rdata) |
                       ({32{serial_rvalid[0] && !serial_dma_owner[0]}} & sci_rdata) |
                       ({32{serial_rvalid[1] && !serial_dma_owner[1]}} & scif_rdata) |
                       ({32{cpu_ext_rvalid}} & mem_rdata);
`endif
endmodule
