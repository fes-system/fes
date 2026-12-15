module fes_holly_mate_qfifo_tb;
    logic clk=0,reset=1,clear=0,push=0,pop=0;
    logic [20:0] data=0;
    wire full,empty;
    wire [20:0] head;
    always #5 clk<=~clk;
    fes_holly_plod_qfifo dut(.*);
    function automatic logic [20:0] token(input int n);
        return {2'((n^(n>>2))&3),19'(14513+n*2049)};
    endfunction
    task automatic apply(input bit put,get0,input int dst,expected);
        push=put;pop=get0;data=token(dst);
        #1;
        if(get0) assert(!empty && head==token(expected))
            else $fatal(1,"Q/parity separation or mismatch");
        @(negedge clk);
    endtask
    initial begin
        repeat(2) @(negedge clk);reset=0;
        for(int i=0;i<16;i++) apply(1,0,i,0);
        assert(full);
        for(int i=16;i<80;i++) begin
            apply(1,1,i,i-16);
            assert(full);
        end
        for(int i=64;i<80;i++) apply(0,1,0,i);
        assert(empty);
        apply(1,0,90,0);
        apply(1,1,91,90);
        apply(0,1,0,91);
        assert(empty);
        apply(1,0,92,0);
        clear=1;
        apply(1,1,93,92);
        clear=0;push=0;pop=0;
        assert(empty);
        apply(1,0,94,0);
        apply(0,1,0,94);
        assert(empty);
        $display("PASS 64 full simultaneous Q/parity replacements, bypass, clear, and restart");
        $finish;
    end
endmodule
