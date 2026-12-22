module fes_holly_mate_qfifo_tb;
    logic clk=0, reset=1, clear=0, reserve=0, pop=0;
    logic [20:0] data=0, next_data=0;
    wire full, empty;
    wire [20:0] head;
    always #5 clk<=~clk;
    fes_holly_plod_qfifo dut(.*);
    function automatic logic [20:0] token(input int n);
        return {2'((n^(n>>2))&3),19'(14513+n*2049)};
    endfunction
    task automatic apply(input bit put,get0,input int dst,expected);
        reserve=put;
        pop=get0;
        // The normalized data belongs to the preceding reservation.
        data=next_data;
        next_data=token(dst);
        #1;
        if(get0) assert(!empty && head==token(expected))
            else $fatal(1,"Q/parity separation or mismatch");
        @(negedge clk);
    endtask
    initial begin
        repeat(2) @(negedge clk);reset=0;
        for(int i=0;i<16;i++) apply(1,0,i,0);
        // Includes the last word still waiting for its data.
        assert(full);
        for(int i=16;i<80;i++) begin
            apply(1,1,i,i-16);
            assert(full);
        end
        for(int i=64;i<80;i++) apply(0,1,0,i);
        assert(empty);
        apply(1,0,90,0);
        assert(empty);
        apply(1,0,91,0);
        apply(0,1,0,90);
        apply(0,1,0,91);
        assert(empty);
        apply(1,0,92,0);
        apply(1,0,93,0);
        // Cancel one committed word, one pending word and a new offer.
        clear=1;
        apply(1,1,94,92);
        clear=0;
        assert(empty);
        apply(1,0,95,0);
        assert(empty);
        apply(0,0,0,0);
        apply(0,1,0,95);
        assert(empty);
        $display("PASS 64 full simultaneous Q/parity replacements, late data, clear, and restart");
        $finish;
    end
endmodule
