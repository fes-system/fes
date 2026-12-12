module fes_dreamcast_sq_stage_tb;
    localparam logic [1:0] C2=0, SORT=1, SQ=2;
    logic clk=0, reset=0, abort_partial=0, ta_reset=0, in_valid=0, ordered_access=0;
    logic existing_owned=0, sort_offer=0, out_ready=0;
    logic [1:0] existing_owner=C2, selected_source;
    logic [28:5] in_line=24'h800012;
    logic [31:0] in_data=0, out_data;
    logic in_ready, order_block, out_valid, out_last;
    logic [28:0] out_address;
    int accepted=0, discarded=0;

    fes_dreamcast_sq_stage dut (.*);
    task automatic step;
        #1; clk=1; #1; clk=0; #1;
    endtask
    task automatic check_ok(input bit expected);
        assert (expected) else $fatal(1, "SQ staging check failed at %t", $time);
    endtask
    task automatic input_word(input int i, input int salt);
        in_valid=1; in_data=32'(salt+i); #1;
        check_ok(in_ready && selected_source==SQ && !out_valid);
        step(); in_valid=0; #1;
    endtask
    task automatic read_word(input int i,input int salt);
        #1;
        check_ok(out_valid && selected_source==SQ);
        check_ok(out_data==32'(salt+i) && out_address=={in_line,5'(4*i)} && out_last==(i==7));
        step(); ++accepted;
    endtask
    initial begin
        reset=1; step(); reset=0; #1;
        check_ok(selected_source==C2 && !out_valid && !order_block);
        // A held C2 unit precedes SQ even if Sort also requests.
        in_valid=1; in_data=100; existing_owned=1; existing_owner=C2; sort_offer=1; #1;
        check_ok(selected_source==C2 && !in_ready && !out_valid); step();
        // Sort has its existing priority at a fresh boundary.
        existing_owned=0; #1;
        check_ok(selected_source==SORT && !in_ready); step();
        existing_owned=1; existing_owner=SORT; sort_offer=0; #1;
        check_ok(selected_source==SORT && !in_ready); step();
        existing_owned=0; input_word(0,100);
        // Sort that arrives after SQ cannot take over its capture bubble.
        sort_offer=1; ordered_access=1; #1;
        check_ok(selected_source==SQ && !out_valid && order_block); step();
        // A simultaneous valid payload may not advance without a grant.
        existing_owned=1; existing_owner=C2; #1;
        check_ok(selected_source==C2 && !in_ready); step();
        existing_owned=0;
        for(int i=1;i<8;i++) input_word(i,100);
        // A real command is held by order_block, not translated into raw
        // ta_reset. Verify payload and last are stable under backpressure.
        #1; check_ok(out_valid && order_block && out_data==100 && !out_last);
        repeat (5) begin
            step(); check_ok(out_valid && order_block && out_data==100 && !out_last);
        end
        out_ready=1;
        for(int i=0;i<8;i++) begin
            check_ok(order_block);
            read_word(i,100);
        end
        #1; check_ok(!out_valid && !order_block && selected_source==SORT);
        // Issued after downstream last, the software reset disables input.
        ta_reset=1; sort_offer=0; in_valid=1; #1;
        check_ok(!in_ready && !out_valid); step(); ta_reset=0; in_valid=0; #1;
        // A watchdog aborts uncommitted capture. A fresh packet starts at lane 0.
        input_word(0,200); input_word(1,200);
        abort_partial=1; in_valid=1; #1;
        check_ok(!out_valid && !in_ready && order_block); step(); discarded+=2;
        abort_partial=0; in_valid=0; #1;
        check_ok(!out_valid && !order_block);
        for(int i=0;i<8;i++) input_word(i,300);
        // Watchdog cannot discard an irrevocably queued full packet.
        abort_partial=1;
        for(int i=0;i<8;i++) read_word(i,300);
        abort_partial=0; #1;
        check_ok(!out_valid && !order_block && selected_source==C2);
        // Hard reset clears partial capture and also discards an undrained
        // tail of a full packet when the entire TA resets with it.
        input_word(0,400); reset=1; step(); discarded++; reset=0;
        for(int i=0;i<8;i++) input_word(i,500);
        read_word(0,500); reset=1; #1; check_ok(!out_valid && !in_ready); step();
        discarded+=7; reset=0; #1;
        check_ok(!out_valid && !order_block && selected_source==C2);

        // SQ reserve and repeat claim while external PVR units are pending.
        // On the real bus PVR ownership persists across bubbles until last;
        // it does not depend on the stream presenting valid every cycle.
        ordered_access=1; out_ready=0;
        for (int i=0;i<8;i++) input_word(i,600);
        existing_owned=1; existing_owner=SQ; sort_offer=1;
        in_valid=1; in_data=700; #1;
        check_ok(!in_ready && selected_source==SQ && order_block);
        step(); in_valid=0; sort_offer=0;
        in_line=24'h800013;
        for (int i=0;i<8;i++) begin
            in_valid=1; in_data=32'(700+i); #1;
            check_ok(in_ready && out_valid && order_block && selected_source==SQ);
            step();
            // The later Sort offer must not take over a tail that began first.
            if (i==0) sort_offer=1;
        end
        in_data=800; #1;
        check_ok(!in_ready && order_block); step(); in_valid=0;
        out_ready=1;
        in_line=24'h800012;
        for (int i=0;i<8;i++) read_word(i,600);
        existing_owned=0; #1;
        check_ok(selected_source==SQ && order_block);
        in_line=24'h800013;
        for (int i=0;i<8;i++) read_word(i,700);
        #1; check_ok(!order_block && selected_source==SORT);
        // Model the upstream owner held across another packet's first offer
        // and across an intervening valid bubble for both DMA sources.
        in_valid=1;
        for (int source=0; source<2; source++) begin
            existing_owned=1; existing_owner=2'(source);
            for (int grant=0; grant<2; grant++) begin
                sort_offer=(grant==0); #1;
                check_ok(!in_ready && selected_source==2'(source) && !out_valid);
                repeat (3) step();
            end
        end
        existing_owned=0; sort_offer=0; #1;
        check_ok(in_ready && selected_source==SQ && !order_block);
        check_ok(accepted==33 && discarded==10);
        $display("PASS SQ stage arbitration, 33 ordered downstream beats, 10 reset-cancelled words, ordered command fence");
        $finish;
    end
endmodule
