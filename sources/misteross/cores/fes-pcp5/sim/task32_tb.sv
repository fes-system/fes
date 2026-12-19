// SPDX-License-Identifier: MIT
module task32_tb;
    logic clk = 0;
    always #1 clk = ~clk;
    logic reset = 1, start = 0, paging = 1, ready, done, fault;
    logic [4:0] fault_vector;
    logic [31:0] fault_error;
    logic [1:0] cpl = 0;
    logic [31:0] gdtr_base = 'h1000;
    logic [15:0] gdtr_limit = 'h87, old_tr = 'h68, target_tr = 'h60;
    logic old_tr_valid = 1, old_tr_is_32 = 1;
    logic [31:0] old_base = 'h2011, old_limit = 'hf1;
    logic [63:0] target_descriptor = 'h004089004fe000f1;
    logic [31:0] return_eip = 'h12345678, old_flags = 'h00004246;
    logic [5:0][15:0] old_segments = {16'h30,16'h28,16'h20,16'h18,16'h10,16'h08};
    logic [2:0] save_reg;
    logic [3:0] load_slot_index;
    logic [1:0] new_cs_rpl;
    logic [31:0] save_value;
    logic load_slot_we;
    logic [31:0] incoming [0:15];
    always @(posedge clk) if (load_slot_we) incoming[load_slot_index] <= mem_rdata;
    assign save_value = 32'h11223340 + {29'd0,save_reg};
    logic [31:0] new_base, new_limit, new_cr3, new_eip, new_flags;
    logic trap_after_switch;
    logic mem_valid, mem_write, mem_lock, mem_ready = 0, mem_fault = 0;
    logic [31:0] mem_addr, mem_wdata, mem_rdata = 0, mem_fault_error = 0;
    logic [3:0] mem_be;
    logic [6:0] mem_span;
    pcp5_task32 task_switch(.*);

    byte unsigned ram [0:24575];
    function automatic logic [31:0] dword(input logic [31:0] address);
        return {ram[address+3],ram[address+2],ram[address+1],ram[address]};
    endfunction
    task automatic put(input logic [31:0] address, value);
        for (int i=0; i<4; i++) ram[address+i]=value[8*i+:8];
    endtask

    int writes;
    localparam logic [31:0] TARGET = 'h4fe0;
    localparam logic [31:0] NO_FAULT = '1;
    task automatic run(input logic [31:0] fail_at);
        assert (ready) else $fatal(1,"task unit did not return to idle");
        start = 1;
        writes = 0;
        @(negedge clk);
        start = 0;
        for (int i=0; i<128 && !done; i++) begin
            if (mem_valid) begin
                logic [31:0] address, data;
                logic [3:0] enables;
                logic store;
                address=mem_addr;
                data=mem_wdata;
                enables=mem_be;
                store=mem_write;
                @(negedge clk);
                assert (mem_valid && mem_lock && mem_addr==address && mem_be==enables &&
                        mem_write==store && (!store || mem_wdata==data))
                    else $fatal(1,"task transfer changed before acknowledgement");
                if (paging && address==TARGET)
                    assert (!store && mem_span==104) else $fatal(1,"incoming TSS lacks page preflight");
                if (address==old_base+32'h20)
                    assert (store && mem_span==62) else $fatal(1,"outgoing TSS lacks page preflight");
                mem_rdata=dword(address);
                mem_fault=address==fail_at;
                mem_fault_error=32'h5;
                if (store && !mem_fault) begin
                    for (int b=0; b<4; b++) if (enables[b]) ram[address+b]=data[8*b+:8];
                    writes++;
                end
                mem_ready=1;
                @(negedge clk);
                mem_ready=0;
                mem_fault=0;
            end else @(negedge clk);
        end
        assert (done) else $fatal(1,"task transfer timed out");
    endtask

    initial begin
        repeat (2) @(negedge clk);
        reset=0;
        @(negedge clk);
        put('h1064,target_descriptor[63:32]);
        put('h106c,32'h00408b00);
        put(TARGET+'h1c,'h26000);
        put(TARGET+'h20,'h4e871);
        put(TARGET+'h24,'h3246);
        for (int i=0;i<8;i++) put(TARGET+'h28+4*i,32'hdabc0000+i);
        for (int i=0;i<7;i++) begin
            put(TARGET+'h48+4*i,32'hdead0050+4*i);
            if (i<6) put(old_base+'h48+4*i,32'hbeef0000);
        end
        put(TARGET+'h64,1);
        run(TARGET);
        assert (fault && fault_vector==14 && fault_error==5 && writes==0 &&
                dword('h106c)==32'h00408b00 && dword('h1064)==32'h00408900)
            else $fatal(1,"paged TSS fault modified task state");
        target_descriptor[15:0]=16'h66;
        run(NO_FAULT);
        assert (fault && fault_vector==10 && fault_error==32'h60 && writes==0)
            else $fatal(1,"small target TSS was accepted");
        target_descriptor[15:0]=16'hf1;
        target_descriptor[41]=1;
        run(NO_FAULT);
        assert (fault && fault_vector==13 && fault_error==32'h60 && writes==0)
            else $fatal(1,"busy target TSS was accepted");
        target_descriptor[41]=0;
        run(NO_FAULT);
        assert (!fault && writes==18 && new_base==TARGET && new_limit=='hf1 &&
                new_cr3=='h26000 && new_eip=='h4e871 && new_flags=='h3246 && trap_after_switch &&
                dword('h106c)==32'h00408900 && dword('h1064)==32'h00408b00 &&
                dword(old_base+'h20)==return_eip && dword(old_base+'h24)==old_flags)
            else $fatal(1,"task pointers or descriptor busy states were wrong");
        for (int i=0;i<8;i++) begin
            assert (incoming[i]==32'hdabc0000+i && dword(old_base+'h28+4*i)==32'h11223340+i)
                else $fatal(1,"wrong task register %0d",i);
        end
        for (int i=0;i<7;i++) begin
            assert (incoming[8+i][15:0]==16'(32'h50+4*i)) else $fatal(1,"wrong incoming selector %0d",i);
            if (i<6)
                assert (dword(old_base+'h48+4*i)=={16'hbeef,old_segments[i]})
                    else $fatal(1,"wrong outgoing selector %0d",i);
        end
        assert (new_cs_rpl==incoming[9][1:0]) else $fatal(1,"wrong incoming CS RPL");
        $display("PASS Pentium JMP task images, supervisor page preflight and busy descriptor updates");
        $finish;
    end
endmodule
