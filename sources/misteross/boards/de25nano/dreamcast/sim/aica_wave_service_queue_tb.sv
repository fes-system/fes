module aica_wave_service_queue_tb;
    timeunit 1ns;timeprecision 1ps;
    bit clk,reset=1,soft_reset=0,enable=1,valid,write,dsp_owner;
    always #5 clk=~clk;
    logic [16:0] voice_line=17'h123;
    logic [20:2] word_address=19'h48c;
    logic [3:0] mask;
    logic [31:0] wdata;
    wire direct_owner_live, voice_line_conflict,quiescent,done,write_done,look_allowed,look_fill,bridge_valid,bridge_write,bridge_no_fill,snoop;
    wire [31:0] rdata,bridge_wdata,posts,drains,forwards,barriers;
    wire [20:2] bridge_word,snoop_word;
    wire [3:0] bridge_mask,occupancy,max_occupancy;
    bit look_hit,look_wait=0,bridge_started,bridge_done,bridge_idle;
    logic [31:0] look_data,bridge_rdata;
    fes_aica_wave_store_queue dut(.*);
    always @(posedge clk) assert(write_done == (done && write));
    // The bridge may drain a queued store on a hit. Return the data
    // immediately but never fill the cache on that same edge.
    always @(posedge clk)
        assert (look_fill == (look_allowed && look_hit && !bridge_valid));
    task tick; @(negedge clk); endtask
    initial begin
        repeat(2)tick();reset=0;
        valid=1;write=1;dsp_owner=1;mask=3;wdata=32'habcd3344;
        #1;assert(done&&snoop);tick();
        assert(occupancy==1 && voice_line_conflict);
        dsp_owner=0;write=0;mask=0;
        #1;assert(!done);tick();
        mask=12;bridge_idle=1;
        #1;assert(!done && !look_allowed && bridge_no_fill && bridge_valid && !bridge_write);
        bridge_started=1;tick();bridge_started=0;bridge_idle=0;
        bridge_done=1;bridge_rdata=32'haabb0123;
        #1;assert(done && rdata==32'haabb0000 && occupancy==1);
        tick();bridge_done=0;bridge_idle=1;
        // An overlapping mask still cannot execute direct; let posted head drain.
        mask=3;
        #1;assert(done && rdata[15:0]==16'h3344);tick();
        mask=6;look_hit=1;look_data=32'hdeadbeef;
        #1;assert(!done && !look_allowed && !bridge_no_fill && bridge_valid && bridge_write);
        bridge_started=1;tick();bridge_started=0;bridge_idle=0;
        bridge_done=1;#1;assert(!done&&snoop);
        tick();bridge_done=0;look_hit=0;bridge_idle=1;
        #1;assert(bridge_valid && !bridge_write && !bridge_no_fill && !done);
        bridge_started=1;tick();bridge_started=0;bridge_idle=0;
        bridge_done=1;bridge_rdata=32'haabb3344;
        #1;assert(done && rdata==32'haabb3344);
        tick();bridge_done=0;valid=0;bridge_idle=0;

        // A stopped sink must accept exactly eight stores, in order. The
        // ninth request remains asserted while no slot is available.
        dsp_owner=1;valid=1;write=1;mask=15;
        for(int i=0;i<8;i++)begin
            word_address=19'h500+19'(i);wdata=32'h5ac00000+32'(i);
            #1;assert(done);tick();
        end
        word_address=19'h508;wdata=32'h5ac00008;
        repeat(4)begin #1;assert(!done);tick();end
        bridge_idle=1;
        for(int i=0;i<9;i++)begin
            #1;assert(bridge_valid && bridge_write && bridge_mask==15 &&
                      bridge_word==19'h500+19'(i) && bridge_wdata==32'h5ac00000+32'(i));
            bridge_started=1;tick();bridge_started=0;bridge_idle=0;
            bridge_done=1;tick();bridge_done=0;
            if(i==0)begin
                #1;assert(done);tick();valid=0;
            end
            bridge_idle=1;
        end
        #1;assert(quiescent&&!bridge_valid);
        $display("PASS disjoint/covered/overlap/zero masks and eight posted stores plus held ninth in order");
        // Ten drains advanced head and tail to slot 2. Fill through 7
        // and wrap to 0 and 1 while the bridge is not accepting writes.
        assert(dut.head==2 && dut.tail==2);
        bridge_idle=0;valid=1;write=1;dsp_owner=1;
        for(int i=0;i<8;i++)begin
            word_address=19'h5a4;wdata=32'h44332211;mask=15;
            case(i)
                0: ;
                6: begin wdata=32'hcc66bb55;mask=5;end
                7: begin wdata=32'h8877ffff;mask=12;end
                default: begin word_address=19'h700+19'(i);wdata=32'hbadcaffe;end
            endcase
            #1;assert(done);tick();
        end
        assert(occupancy==8);
        write=0;dsp_owner=0;mask=15;word_address=19'h5a4;
        voice_line=word_address[20:4];
        // Newest contributors by lane (3..0) are slots 1, 1, 2 and 0.
        #1;assert(done && voice_line_conflict && !look_allowed && !bridge_valid && rdata==32'h88772255)
            else $fatal(1,"wrapped full read newest-byte forwarding got %08x, expected 88772255",rdata);
        mask=5;
        #1;assert(done && (rdata & 32'h00ff00ff)==32'h00770055);
        soft_reset=1;
        #1;assert(!done && !look_allowed);
        tick();soft_reset=0;
        #1;assert(done && (rdata & 32'h00ff00ff)==32'h00770055 && occupancy==8);
        reset=1;
        #1;assert(!done && !bridge_valid);
        tick();reset=0;bridge_idle=1;
        #1;assert(quiescent && !voice_line_conflict && !done);
        valid=1; write=0; look_hit=1; look_data=32'h5aa5cafe;
        #1;assert(done && look_fill && !bridge_valid && rdata==look_data);
        look_hit=0; write=1; dsp_owner=1; mask=15; bridge_idle=0;
        #1;assert(done && !look_fill);
        tick();write=0;dsp_owner=0;bridge_idle=1;look_hit=1;
        word_address=word_address ^ 19'h4;
        #1;assert(occupancy==1 && done && look_allowed && !look_fill &&
                  bridge_valid && bridge_write && rdata==look_data);
        $display("PASS wrapped newest-byte full/partial forwarding and soft/hard reset");
        $finish;
    end
endmodule
