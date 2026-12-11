// SPDX-License-Identifier: MIT
// AT timer, interrupt controllers and port B behind the ISA I/O sequencer.
module native_at_audio (
    input wire clk,
    /* verilator lint_off SYNCASYNCNET */
    input wire reset,
    /* verilator lint_on SYNCASYNCNET */
    input wire io_valid, io_write,
    input wire inta_strobe,
    input wire [15:0] io_port,
    input wire [1:0] io_size,
    input wire [15:0] io_wdata,
    output wire io_busy, io_done,
    output wire [15:0] io_rdata,
    output wire access_port_b, write_port_b, speaker, intr, a20,
    output wire write_pit_count, write_pit_control,
    output wire [7:0] port_b_data, pit_wdata, vector_data
);
    wire [15:0] port, cycle_wdata;
    wire write, cs, strobe, access;
    wire [31:0] rdata;
    wire select_pit = port[15:2] == 14'h10;
    wire select_b = port == 16'h61;
    wire select_pic1 = port[15:1] == 15'h10;
    wire select_pic2 = port[15:1] == 15'h50;
    wire select_kbc = port == 16'h60 || port == 16'h64;
    wire [7:0] pit_data, sysctl_data, keyboard_data;
    wire pit_tick, pit_out0, pit_out1, pit_out2, gate, enabled;
    wire [7:0] input_data = select_pit ? pit_data : select_b ? sysctl_data :
                            select_kbc ? keyboard_data :
                            (select_pic1 || select_pic2) ? vector_data : 8'hff;
    logic pit_clock;
    assign io_rdata = rdata[15:0];
    assign access_port_b = select_b && access;
    assign write_port_b = access_port_b && write;
    assign port_b_data = write ? cycle_wdata[7:0] : sysctl_data;
    assign write_pit_count = access && write && port == 16'h42;
    assign write_pit_control = access && write && port == 16'h43;
    assign pit_wdata = cycle_wdata[7:0];
    assign speaker = enabled && pit_out2;

    /* verilator lint_off PINCONNECTEMPTY */
    pc386_io io (
        .clk(clk), .reset(reset), .io_valid(io_valid), .io_write(io_write),
        .io_port(io_port), .io_size(io_size), .io_wdata({16'd0, io_wdata}),
        .inta_valid(1'b0), .busy(io_busy), .io_done(io_done), .inta_done(),
        .io_rdata(rdata), .inta_vector(),
        .cycle_port(port), .cycle_write(write), .cycle_word(), .cycle_inta(),
        .cycle_wdata(cycle_wdata), .cycle_cs(cs), .cycle_strobe(strobe),
        .cycle_access(access), .cycle_rdata({8'hff, input_data}),
        .vga_valid(), .vga_done(1'b0), .vga_rdata(16'd0)
    );
    pc386_rate #(.N(21), .D(880)) rate (
        .clk(clk), .reset(reset), .tick(pit_tick)
    );
    always @(posedge clk)
        if (reset) pit_clock <= 0;
        else if (pit_tick) pit_clock <= !pit_clock;
    KF8253 #(.READ_BACK(1)) pit (
        .clock(clk), .reset(reset),
        .chip_select_n(!(cs && select_pit)),
        .read_enable_n(!(strobe && !write)), .write_enable_n(!(strobe && write)),
        .address(port[1:0]), .data_bus_in(cycle_wdata[7:0]), .data_bus_out(pit_data),
        .counter_0_clock(pit_clock), .counter_0_gate(1'b1), .counter_0_out(pit_out0),
        .counter_1_clock(pit_clock), .counter_1_gate(1'b1), .counter_1_out(pit_out1),
        .counter_2_clock(pit_clock), .counter_2_gate(gate), .counter_2_out(pit_out2)
    );
    pc386_sysctl sysctl (
        .clk(clk), .reset(reset), .access(access), .write(write),
        .select_b(select_b), .select_a(1'b0), .select_post(1'b0),
        .wdata(cycle_wdata[7:0]), .rdata(sysctl_data), .pit_out1(pit_out1),
        .pit_out2(pit_out2), .pit_gate2(gate), .speaker_enable(enabled), .port_a_a20(),
        .fast_reset(), .post_valid(), .post_code()
    );
    // The CPU supplies two distinct pulses. The non-VGA I/O sequencer
    // is not asked to generate its own combined INTA pair.
    pc386_pic pic (
        .clk(clk), .reset(reset), .master_cs(cs && select_pic1), .slave_cs(cs && select_pic2),
        .read_strobe(strobe && !write), .write_strobe(strobe && write), .inta_strobe(inta_strobe),
        .a0(port[0]), .wdata(cycle_wdata[7:0]), .rdata(vector_data),
        .irq({15'd0, pit_out0}), .intr(intr)
    );
    // The test BIOS keyboard ring supplies input. The 8042 handles the
    // output port for real A20 changes requested by an XMS driver.
    pc386_kbc kbc (
        .clk(clk), .reset(reset), .access(access && select_kbc), .write(write), .a2(port[2]),
        .wdata(cycle_wdata[7:0]), .rdata(keyboard_data), .irq1(), .irq12(), .a20(a20), .cpu_reset(),
        .key_event_valid(1'b0), .key_event_code(8'd0), .key_event_press(1'b0),
        .key_event_accept(), .key_event_queued(), .key_event_status(),
        .mouse_valid(1'b0), .mouse_dx(8'sd0), .mouse_dy(8'sd0), .mouse_buttons(2'd0), .mouse_ready()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    wire unused = ^{rdata[31:16], cycle_wdata[15:8]};
endmodule
