// SPDX-License-Identifier: MIT

module native_fabric_tb;
    localparam logic [3:0] INTA = 0, MEMR = 5, MEMW = 6, IOR = 9, IOW = 10, CODE = 13;
    localparam logic [1:0] TS = 1, TC = 2;
    reg clk, reset;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end

    wire cpu_tick, target_valid, cycle_complete, halted, unsupported;
    wire [1:0] phase, lanes;
    wire [3:0] status;
    wire [23:0] address;
    wire [15:0] wdata;
    logic responding;
    logic [3:0] delay_left;
    logic [45:0] descriptor, last_bus;
    logic [1:0] last_phase;
    logic [7:0] at_201, at_202;
    int unsigned clocks, guest_ticks, last_tick, responses, completions, wait_clocks;
    int unsigned early, on_boundary, writes, reads, port_writes, port_reads;
    int unsigned ack_responses, vector_tc;
    logic irq_probe, intr, vector_complete;
    logic check_hold, saw_reset_fetch;

    // Let I/O writes arrive exactly at the sampling edge. Other completions
    // arrive between guest edges, with an extra wait on the first RAM write.
    wire target_done = target_valid && responding && delay_left == 0 &&
                       (status != IOW || cpu_tick);
    logic [15:0] target_rdata;
    always_comb begin
        target_rdata = 16'hdead;
        if (target_done) begin
            case (status)
                CODE: case (address)
                    24'hfffff0: target_rdata = 16'h00ea; // JMP 0000:0100
                    24'hfffff2: target_rdata = 16'h0001;
                    24'hfffff4: target_rdata = 16'hf400;
                    24'h000100: target_rdata = irq_probe ? 16'hf4fb : 16'h5ab8; // STI/HLT or MOV AX,a55a
                    24'h000102: target_rdata = 16'ha3a5; // [0201] <- AX
                    24'h000104: target_rdata = 16'h0201;
                    24'h000106: target_rdata = 16'h01a1; // AX <- [0201]
                    24'h000108: target_rdata = 16'he602;
                    24'h00010a: target_rdata = 16'he461; // OUT, IN, OUT at 61h
                    24'h00010c: target_rdata = 16'he661;
                    24'h00010e: target_rdata = 16'hb061; // MOV AL,03
                    24'h000110: target_rdata = 16'hb303; // MOV BL,05
                    24'h000112: target_rdata = 16'hf605; // MUL BL
                    24'h000114: target_rdata = 16'hc1e3; // SHL AX,3
                    24'h000116: target_rdata = 16'h03e0;
                    24'h000118: target_rdata = 16'h61e6; // OUT 61h,AL
                    default: target_rdata = 16'hf4f4;
                endcase
                MEMR: target_rdata = address == 24'h201 ? {at_201, 8'hff} : {8'hff, at_202};
                IOR: target_rdata = 16'h2dff;
                INTA: target_rdata = lanes[0] ? 16'hff08 : 16'hffff;
                default:;
            endcase
        end
    end

    wire hlda;
    always @(posedge clk) if (!reset) assert (!hlda);
    pc286_native_cpu
`ifdef PC286_CHECK_PROTECTED
        #(.PROTECTED_ENTRY(1))
`endif
        dut (
        .clk(clk), .reset(reset), .intr(intr), .hold(1'b0), .hlda(hlda), .cpu_tick(cpu_tick), .phase(phase),
        .status(status), .address(address), .lanes(lanes), .wdata(wdata),
        .target_valid(target_valid), .target_done(target_done), .target_rdata(target_rdata),
        .cycle_complete(cycle_complete), .halted(halted), .unsupported(unsupported)
    );

    always @(posedge clk) begin
        if (reset) begin
            responding <= 0;
            delay_left <= 0;
            descriptor <= 0;
            check_hold <= 0;
            last_bus <= 0;
            last_phase <= 0;
            at_201 <= 0;
            at_202 <= 0;
            clocks <= 0;
            last_tick <= 0;
            guest_ticks <= 0;
            responses <= 0;
            completions <= 0;
            wait_clocks <= 0;
            early <= 0;
            on_boundary <= 0;
            writes <= 0;
            reads <= 0;
            port_writes <= 0;
            port_reads <= 0;
            ack_responses <= 0;
            vector_tc <= 0;
            vector_complete <= 0;
            saw_reset_fetch <= 0;
        end else begin
            clocks <= clocks + 1;
            if (check_hold)
                assert ({phase, status, address, lanes, wdata} == {last_phase, last_bus})
                    else $fatal(1, "CPU bus advanced on a disabled edge");
            check_hold <= !cpu_tick;
            last_phase <= phase;
            last_bus <= {status, address, lanes, wdata};
            assert (!target_valid || phase == TC) else $fatal(1, "target outside Tc");
            assert (!unsupported) else $fatal(1, "native fabric program hit an unsupported instruction");
            if (cpu_tick) begin
                if (guest_ticks != 0)
                    assert (clocks - last_tick inside {8, 9}) else $fatal(1, "bad 12 MHz guest interval");
                guest_ticks <= guest_ticks + 1;
                last_tick <= clocks;
                if (phase == TC && !cycle_complete) wait_clocks <= wait_clocks + 1;
                if (phase == TC && status == INTA && lanes[0]) begin
                    vector_tc <= vector_tc + 1;
                    if (cycle_complete) vector_complete <= 1;
                end
            end
            if (cycle_complete) completions <= completions + 1;
            if (target_valid && !responding) begin
                responding <= 1;
                delay_left <= status == MEMW && address == 24'h201 ? 4'd12 : 4'd0;
                descriptor <= {status, address, lanes, wdata};
                assert (responses == completions) else $fatal(1, "duplicate target request after READY");
            end else if (responding) begin
                assert (target_valid && {status,address,lanes,wdata} == descriptor)
                    else $fatal(1, "target descriptor changed before its response");
                if (target_done) begin
                    responding <= 0;
                    responses <= responses + 1;
                    if (cpu_tick) on_boundary <= on_boundary + 1;
                    else early <= early + 1;
                    case (status)
                        CODE: if (address == 24'hfffff0) saw_reset_fetch <= 1;
                        INTA: begin
                            assert (irq_probe && !cpu_tick && (ack_responses == 0 && lanes == 0 ||
                                                              ack_responses == 1 && lanes == 1))
                                else $fatal(1, "unexpected INTA response phase or ordinal");
                            ack_responses <= ack_responses + 1;
                        end
                        MEMW: begin
                            if (writes == 0 && address == 24'h201 && lanes == 2 && wdata[15:8] == 8'h5a)
                                at_201 <= wdata[15:8];
                            else if (writes == 1 && address == 24'h202 && lanes == 1 && wdata[7:0] == 8'ha5)
                                at_202 <= wdata[7:0];
                            else $fatal(1, "wrong or repeated split write");
                            writes <= writes + 1;
                        end
                        MEMR: begin
                            assert (reads == 0 && address == 24'h201 && lanes == 2 ||
                                    reads == 1 && address == 24'h202 && lanes == 1)
                                else $fatal(1, "wrong or repeated split read");
                            reads <= reads + 1;
                        end
                        IOR: begin
                            assert (address == 24'h61 && lanes == 2 && port_reads == 0)
                                else $fatal(1, "wrong port B read");
                            port_reads <= port_reads + 1;
                        end
                        IOW: begin
                            assert (address == 24'h61 && lanes == 2 &&
                                    wdata[15:8] == (port_writes == 0 ? 8'h5a : port_writes == 1 ? 8'h2d : 8'h78))
                                else $fatal(1, "wrong port B write or lost buffered read");
                            port_writes <= port_writes + 1;
                        end
                        default: $fatal(1, "unexpected target status %h", status);
                    endcase
                end else if (delay_left != 0) delay_left <= delay_left - 1'd1;
            end
        end
    end

    initial begin
        irq_probe = 0;
        intr = 0;
        reset = 1;
        repeat (4) @(negedge clk);
        reset = 0;
        for (int i = 0; i < 4000 && !halted; i++)
            @(negedge clk);
        assert (halted && phase == TS && saw_reset_fetch && responses == completions &&
                guest_ticks == (clocks - 1) * 3 / 25 &&
                early > 0 && on_boundary > 0 && wait_clocks == 1 &&
                reads == 2 && writes == 2 && port_reads == 1 && port_writes == 3)
            else $fatal(1, "incomplete fabric program or incorrect guest wait count");
        $display("PC286 fabric: 12 MHz guest clock, held and coincident READY, split RAM, port B and arithmetic PASS");

        // The vector cycle must keep an early response through its first Tc.
        // Stop at vector consumption, before interrupt stack writes begin.
        reset = 1;
        irq_probe = 1;
        repeat (4) @(negedge clk);
        reset = 0;
        for (int i = 0; i < 2000 && !halted; i++) @(negedge clk);
        assert (halted) else $fatal(1, "interrupt probe did not halt");
        intr = 1;
        for (int i = 0; i < 2000 && !vector_complete; i++) @(negedge clk);
        assert (vector_complete && vector_tc == 2 && ack_responses == 2 && responses == completions)
            else $fatal(1, "early vector response completed before the second Tc");
        $display("PC286 fabric: an early interrupt vector reaches the second Tc without a repeated request PASS");
        $finish;
    end
endmodule
