module gapc_ifill_tb;
    bit clk,reset=1,lookup,cacheable=1,flush,read_ready,response_valid,consume;
    initial forever #2ns clk=!clk;
    wire [1:0] event_code;
    wire read_valid,instruction_valid;
    fes_sh4_icache dut(
        .clk,.reset,.flush,.invalidate_all(1'b0),.invalidate(1'b0),.invalidate_index('0),
        .lookup,.lookup_pc(32'h8c12cb98),.lookup_index('0),
        .array_request(1'b0),.array_data(1'b0),.array_assoc(1'b0),.array_write(1'b0),
        .array_address('0),.array_wdata('0),.array_ready(),.array_complete(),.array_rdata(),
        .cacheable,.instruction_valid,.instruction(),.a_register(),.a_from_gbr(),.consume,
        .read_valid,.read_addr(),.read_ready,.response_valid,.response_data('0),
        .trace_gapk_ifill(event_code));
    logic [31:0] pc,pr;
    wire [1:0] kind;
    gapc_callback_pc probe(.*);
    task automatic tick(input int expected=0);
        @(posedge clk);
        assert(int'(event_code)==expected) else $fatal(1,"fill event %0d expected %0d",event_code,expected);
        @(negedge clk);
    endtask
    task automatic miss;
        lookup=1; tick(); lookup=0; tick();
        assert(read_valid);
    endtask
    task automatic accept_word(input int expected=0);
        read_ready=1; tick(expected); read_ready=0;
    endtask
    task automatic reply(input int expected=0);
        response_valid=1; tick(expected); response_valid=0;
    endtask
    initial begin
        pr=32'h8c12cba0;
        for (int i=0;i<48;i++) begin
            pc=32'h8c12cb94+i; #1ns;
            if (i==4) begin assert(kind==2); end
            else if (i%2==0 && (i inside {[6:30],[36:42]})) begin assert(kind==1); end
            else begin assert(kind==0); end
        end
        pc=32'h8c12bf50; #1ns; assert(kind==1);
        pr=32'h8c00f404; #1ns; assert(kind==0);
        pc=32'h8c12bf52; #1ns; assert(kind==0);
        pc=32'hac12cb98; #1ns; assert(kind==0);
        tick(); reset=0;
        // A redirect before the first handshake did not launch a fill.
        miss(); tick(); flush=1; accept_word(); flush=0;
        // Outstanding word, repeated flush, then discarded response.
        miss(); accept_word(1); flush=1; tick(3); tick(); flush=0; reply();
        // A fill can also be cancelled while waiting to issue the next word.
        miss(); accept_word(1); reply(); tick(); flush=1; tick(3); flush=0;
        for (int pass=0;pass<2;pass++) begin
            miss();
            for (int i=0;i<8;i++) begin
                accept_word(i==0 ? 1 : 0);
                flush=i==7 && pass==0;
                reply(i==7 ? (flush ? 3 : 2) : 0);
                flush=0;
            end
        end
        assert(instruction_valid);
        consume=1; tick(); consume=0;
        lookup=1; tick(); lookup=0; tick(); assert(instruction_valid); // hit
        flush=1; tick(); flush=0;
        cacheable=0;
        lookup=1; tick(); lookup=0; accept_word(); flush=1; reply(); flush=0;
        lookup=1; tick(); lookup=0; accept_word(); reply(); assert(instruction_valid);
        $display("PASS callback PC bounds, shared caller, line completion, cancellation, hit and uncached");
        $finish;
    end
endmodule
