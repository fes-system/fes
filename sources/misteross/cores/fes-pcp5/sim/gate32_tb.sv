// SPDX-License-Identifier: MIT
module gate32_tb;
    logic clk = 0;
    always #1 clk = ~clk;
    logic reset = 1, start = 0, iret = 0, iret_wide = 1, ready, done, fault, unsupported;
    logic [7:0] vector = 8'h21;
    logic software = 1, external_event = 0, fault_event = 0, push_error = 0;
    logic [31:0] error_code = 32'h32408165;
    logic [1:0] cpl = 0;
    logic [31:0] eip = 32'h12345678, esp = 32'h8000, eflags = 32'h0001_4347;
    logic [15:0] cs = 8;
    logic [31:0] ss_base = 0, ss_limit = '1;
    logic ss_big = 1, ss_expand_down = 0;
    logic [31:0] idtr_base = 32'h2000, gdtr_base = 32'h1000, ldtr_base = 0, ldtr_limit = 0;
    logic [15:0] idtr_limit = 'h7ff, gdtr_limit = 'h17;
    logic ldtr_valid = 0;
    logic [31:0] next_eip, next_esp, next_flags, next_cs_base, next_cs_limit;
    logic [15:0] next_cs, next_cs_ar;
    logic [4:0] fault_vector;
    logic [31:0] fault_error;
    logic mem_valid, mem_write, mem_user, mem_lock;
    logic [31:0] mem_addr, mem_wdata, mem_rdata = 0;
    logic [3:0] mem_be;
    logic mem_ready = 0, mem_fault = 0;
    logic [31:0] mem_fault_error = 0;
    logic [15:0] ss=16, tr=24, next_ss, next_ss_ar;
    logic tr_valid=0, tr_is_32=1, change_stack;
    logic [31:0] tr_base=0, tr_limit=0, next_ss_base, next_ss_limit;
    logic call_gate=0;
    logic [63:0] call_descriptor=0;
    logic [15:0] call_selector=0;
    logic [15:0] es=0, ds=0, fs=0, gs=0, next_es, next_ds, next_fs, next_gs;
    logic v86_return, v86_entry;
    // The gate asks the descriptor unit it shares with the sequencer.
    logic desc_start, desc_check_offset, desc_bus;
    logic [2:0] desc_operation;
    logic [15:0] desc_request;
    logic [1:0] desc_cpl;
    logic [31:0] desc_target_offset;
    logic desc_ready, desc_done, desc_fault, desc_mem_valid, desc_mem_write, desc_mem_lock;
    logic [4:0] desc_fault_vector;
    logic [31:0] desc_fault_error, desc_mem_addr, desc_mem_wdata, desc_base, desc_limit;
    logic [15:0] desc_selector, desc_ar;
    logic [63:0] raw_descriptor;
    logic [3:0] desc_mem_be;
    pcp5_gate32 gate(.*);
    pcp5_descriptor descriptor (
        .clk,.reset,.start(desc_start),.ready(desc_ready),.operation(desc_operation),.selector(desc_request),
        .cpl(desc_cpl),.check_offset(desc_check_offset),.target_offset(desc_target_offset),
        .gdtr_base,.gdtr_limit,.ldtr_base,.ldtr_limit,.ldtr_valid,
        .done(desc_done),.fault(desc_fault),.fault_vector(desc_fault_vector),.fault_error(desc_fault_error),
        .cache_valid(),.cache_selector(desc_selector),.cache_ar(desc_ar),.cache_base(desc_base),.cache_limit(desc_limit),
        .raw_descriptor,.mem_valid(desc_mem_valid),.mem_write(desc_mem_write),.mem_lock(desc_mem_lock),
        .mem_addr(desc_mem_addr),.mem_wdata(desc_mem_wdata),.mem_be(desc_mem_be),
        .mem_ready(mem_ready && desc_bus),.mem_fault,.mem_rdata,.mem_fault_error
    );

    byte unsigned ram [0:65535];
    function automatic logic [31:0] word_at(input logic [31:0] addr);
        return {ram[addr+3],ram[addr+2],ram[addr+1],ram[addr]};
    endfunction
    task automatic put(input logic [31:0] addr, data);
        for (int i=0;i<4;i++) ram[addr+i]=data[8*i+:8];
    endtask
    localparam logic [31:0] GATE = 32'h2108;
    int writes;
    logic inject_page_fault=0;
    logic [31:0] fault_address=0;
    int upper_ss_reads;
    task automatic perform();
        assert (ready);
        start = 1;
        writes = 0; upper_ss_reads=0;
        @(negedge clk);
        start = 0;
        for (int cycle=0; cycle<200 && !done; cycle++) begin
            if (mem_valid) begin
                logic [31:0] held_address, held_data;
                logic held_write;
                assert (!mem_user && mem_addr < 32'hfffc)
                    else $fatal(1,"bad bus request");
                held_address = mem_addr;
                held_data = mem_wdata;
                held_write = mem_write;
                @(negedge clk);
                assert (mem_valid && mem_addr == held_address && mem_write == held_write &&
                        (!held_write || mem_wdata == held_data))
                    else $fatal(1,"lost held request");
                mem_rdata = word_at(mem_addr);
                if (!mem_write && (mem_addr==32'h7008 || (iret && cpl==0 && esp==32'h5000 && mem_addr==32'h5010))) begin
                    assert (mem_be==3) else $fatal(1,"TSS or outer SS read beyond selector");
                    ++upper_ss_reads;
                end
                mem_fault=inject_page_fault && mem_addr==fault_address;
                mem_fault_error=3;
                if (mem_write && !mem_fault) begin
                    for (int i=0;i<4;i++) if (mem_be[i]) ram[mem_addr+i]=mem_wdata[8*i+:8];
                    writes++;
                end
                mem_ready = 1;
                @(negedge clk);
                mem_ready = 0; mem_fault=0;
            end else @(negedge clk);
        end
        assert (done) else $fatal(1,"gate transaction timed out");
    endtask

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        @(negedge clk);
        put(32'h1008,32'h0000ffff);
        put(32'h100c,32'h00cf9a00); // present DPL0 32-bit code, A initially clear
        put(GATE,32'h00085678);
        put(GATE+4,32'h12348e00);
        perform();
        assert (!fault && !unsupported && next_eip == eip && next_cs == cs &&
                next_esp == esp-12 && next_flags == (eflags & ~32'h34300) &&
                writes == 4 && word_at('h7ff4) == eip && word_at('h7ff8) == {16'd0,cs} &&
                word_at('h7ffc) == eflags && ram['h100d] == 8'h9b)
            else $fatal(1,"wrong interrupt entry state or frame");
        esp = next_esp;
        eflags = next_flags;
        iret = 1;
        perform();
        assert (!fault && !unsupported && writes == 0 && next_esp == 32'h8000 &&
                next_flags == word_at('h7ffc) && next_eip == 32'h12345678 && next_cs == 8)
            else $fatal(1,"wrong same-privilege IRETD result");
        iret = 0;
        esp = next_esp;
        eflags = next_flags & ~32'h10000;
        software = 0;
        push_error = 1; fault_event = 1;
        put(GATE+4,32'h12348f00);
        perform();
        assert (!fault && !unsupported && writes == 4 && next_esp == esp-16 &&
                word_at('h7ffc) == (eflags | 32'h10000) && word_at('h7ff0) == error_code && next_flags == (eflags & ~32'h34100))
            else $fatal(1,"wrong trap gate/error-code frame");
        external_event = 1;
        idtr_limit = 'h10f;
        put(GATE+4,32'h12340e00);
        perform();
        assert (fault && fault_vector == 11 && fault_error == 'h10b && writes == 0)
            else $fatal(1,"missing IDT #NP with EXT");
        idtr_limit = 'h10e;
        perform();
        assert (fault && fault_vector == 13 && fault_error == 'h10b && writes == 0)
            else $fatal(1,"IDT bounds fault");
        idtr_limit = 'h7ff;
        put(GATE+4,32'h12348e00);
        put(32'h100c,32'h00409a00); // offset exceeds target limit
        perform();
        assert (fault && fault_vector == 13 && writes == 0 && ram['h100d] == 8'h9a)
            else $fatal(1,"target limit fault updated A or made a frame: fault=%d vector=%d writes=%d A=%h",fault,fault_vector,writes,ram['h100d]);
        software = 1;
        external_event = 0;
        push_error = 0; fault_event = 0;
        eip = 'h5678;
        esp = 32'habcd8000;
        eflags = 32'h00240347;
        ss_limit = 'hffff;
        ss_big = 0;
        put(GATE,32'h00081122);
        put(GATE+4,32'h00008600);
        put('h8000,32'h5aa5_0110);
        perform();
        assert (!fault && !unsupported && next_eip == 'h1122 && next_cs == cs &&
                next_esp == 32'habcd7ffa && next_flags == (eflags & ~32'h34300) &&
                writes == 4 && word_at('h7ffa) == 32'h00085678 &&
                word_at('h7ffe) == 32'h01100347 && word_at('h8000) == 32'h5aa50110)
            else $fatal(1,"incorrect word interrupt frame or wrapping stack");
        esp = next_esp;
        eflags = next_flags;
        iret = 1;
        iret_wide = 0;
        perform();
        assert (!fault && !unsupported && writes == 0 && next_esp == 32'habcd8000 &&
                next_flags == 32'h00240347 && next_eip == eip && next_cs == cs)
            else $fatal(1,"wrong same-privilege IRET result");
        iret = 0;
        software = 0;
        esp = next_esp;
        eflags = next_flags;
        push_error = 1;
        put(GATE+4,32'h00008700);
        perform();
        assert (!fault && !unsupported && writes == 4 && next_esp == 32'habcd7ff8 &&
                word_at('h7ff8) == 32'h56788165 && next_flags == (eflags & ~32'h34100))
            else $fatal(1,"wrong word trap gate error frame");
        iret=0; iret_wide=1; cpl=3; cs='h1b; ss='h23; esp='h6200; ss_big=1; eflags='h3202;
        push_error=0; fault_event=1; gdtr_limit='h27; tr='h28; tr_base='h7000; tr_valid=1;
        put('h100c,'h00409b00); put('h1010,'h0000ffff); put('h1014,'h00409300);
        put('h1018,'h0000ffff); put('h101c,'h0040fb00);
        put('h1020,'h0000ffff); put('h1024,'h0040f300);
        put(GATE,'h00081234); put(GATE+4,'h0000ee00); put('h7004,'h5014); put('h7008,'h10);
        tr_limit=10; perform();
        assert (fault && fault_vector==10 && fault_error=='h28 && writes==0) else $fatal(1,"short TSS");
        tr_limit='h67;
        inject_page_fault=1; fault_address='h7008; perform();
        assert (fault && fault_vector==14 && fault_error==3 && writes==0) else $fatal(1,"SS0 paging");
        fault_address='h7004; perform();
        assert (fault && fault_vector==14 && writes==0 && upper_ss_reads==1) else $fatal(1,"ESP0 paging order");
        inject_page_fault=0;
        put('h7008,'h13); perform();
        assert (fault && fault_vector==10 && fault_error=='h10 && writes==0) else $fatal(1,"TSS stack RPL");
        put('h7008,'h10); put('h1014,'h00401300); perform();
        assert (fault && fault_vector==12 && fault_error=='h10 && writes==0) else $fatal(1,"absent TSS stack");
        put('h1014,'h00409300); perform();
        assert (!fault && !unsupported && change_stack && next_esp=='h5000 && next_ss=='h10 &&
                next_cs==8 && writes==5 && word_at('h5010)=={16'd0,ss} && word_at('h500c)==esp)
            else $fatal(1,"inner frame");
        cpl=0; cs=8; ss='h10; esp='h5000; iret=1;
        put('h5010,0); perform();
        assert (fault && fault_vector==13 && fault_error==0 && writes==0) else $fatal(1,"null outer SS");
        put('h5010,'h23); put('h1024,'h00407300); perform();
        assert (fault && fault_vector==12 && fault_error=='h20 && writes==0) else $fatal(1,"absent outer SS");
        put('h1024,'h0040f300); inject_page_fault=1; fault_address='h500c; perform();
        assert (fault && fault_vector==14 && fault_error==3 && upper_ss_reads==1 && writes==0)
            else $fatal(1,"outer ESP accessed before SS validation");
        inject_page_fault=0; perform();
        assert (!fault && !unsupported && change_stack && next_ss=='h23 && next_esp=='h6200 &&
                writes==0 && upper_ss_reads==1) else $fatal(1,"outer restore");
        // Far CALL through a DPL3 386 call gate from CPL3 to a DPL0 code segment:
        // SS, ESP, CS and EIP on the TSS stack, with no EFLAGS slot or flag change.
        iret=0; cpl=3; cs='h1b; ss='h23; esp='h6200; eflags='h3202; eip='h10e5; ss_big=1;
        call_gate=1; call_selector='h83; call_descriptor={32'h0000ec00,32'h00081234};
        perform();
        assert (!fault && !unsupported && change_stack && next_cs==8 && next_eip=='h1234 && next_ss=='h10 &&
                next_esp=='h5004 && next_flags==eflags && writes==4 && word_at('h5010)=='h23 &&
                word_at('h500c)=='h6200 && word_at('h5008)=='h1b && word_at('h5004)=='h10e5)
            else $fatal(1,"outer call-gate frame");
        call_descriptor={32'h00008c00,32'h00081234}; perform(); // gate DPL0 < CPL3
        assert (fault && fault_vector==13 && fault_error=='h80 && writes==0) else $fatal(1,"call-gate DPL");
        call_descriptor={32'h00006c00,32'h00081234}; perform();
        assert (fault && fault_vector==11 && fault_error=='h80 && writes==0) else $fatal(1,"absent call gate");
        call_descriptor={32'h0000e400,32'h00081234}; perform();
        assert (unsupported && !fault && writes==0) else $fatal(1,"286 call gate");
        call_descriptor={32'h0000ec01,32'h00081234}; perform();
        assert (unsupported && !fault && writes==0) else $fatal(1,"call gate parameter copy");
        // Same privilege: CS and EIP on the caller's stack.
        cpl=0; cs=8; ss='h10; esp='h5000; eflags='h0246; call_selector='h80;
        call_descriptor={32'h00008c00,32'h00085678}; perform();
        assert (!fault && !unsupported && !change_stack && next_cs==8 && next_eip=='h5678 &&
                next_esp=='h4ff8 && next_flags==eflags && writes==2 &&
                word_at('h4ffc)==8 && word_at('h4ff8)=='h10e5)
            else $fatal(1,"same-privilege call-gate frame");
        call_selector='h83; perform(); // RPL3 above the gate's DPL0
        assert (fault && fault_vector==13 && fault_error=='h80 && writes==0) else $fatal(1,"call-gate RPL");
        call_gate=0;
        // IRETD at ring 0 to a virtual 8086 task: ESP, SS, ES, DS, FS and GS
        // follow EFLAGS, and no selector is checked.
        iret=1; iret_wide=1; cpl=0; cs=8; ss='h10; esp='h5100; eflags='h0002; fault_event=0;
        put('h5100,'h0000abcd); put('h5104,'h4000); put('h5108,'h00023202); put('h510c,'h1000); put('h5110,'h5000);
        put('h5114,'h4200); put('h5118,'h4100); put('h511c,'h6000); put('h5120,'h6100);
        perform();
        assert (!fault && !unsupported && v86_return && change_stack && writes==0 && next_cs=='h4000 &&
                next_cs_base=='h40000 && next_cs_limit=='hffff && next_eip=='habcd && next_flags=='h00023202 &&
                next_esp=='h1000 && next_ss=='h5000 && next_ss_base=='h50000 && next_ss_limit=='hffff &&
                next_es=='h4200 && next_ds=='h4100 && next_fs=='h6000 && next_gs=='h6100)
            else $fatal(1,"virtual 8086 return");
        // An interrupt taken in the task: the ring-0 stack from the TSS, with
        // GS, FS, DS and ES above the usual SS, ESP, EFLAGS, CS and EIP.
        iret=0; cpl=3; cs='h4000; ss='h5000; esp='h1000; eflags='h00023202; eip='habcd; software=0; push_error=0;
        es='h4200; ds='h4100; fs='h6000; gs='h6100;
        put(GATE,'h00081234); put(GATE+4,'h00008e00);
        perform();
        assert (!fault && !unsupported && v86_entry && !v86_return && change_stack && next_ss=='h10 && next_esp=='h4ff0 &&
                next_cs==8 && next_eip=='h1234 && next_flags==(eflags & ~32'h34300) && writes==9 &&
                word_at('h5010)=='h6100 && word_at('h500c)=='h6000 && word_at('h5008)=='h4100 && word_at('h5004)=='h4200 &&
                word_at('h5000)=='h5000 && word_at('h4ffc)=='h1000 && word_at('h4ff8)=='h00023202 &&
                word_at('h4ff4)=='h4000 && word_at('h4ff0)=='habcd)
            else $fatal(1,"virtual 8086 interrupt frame");
        // INT n in the task through a ring-0 gate is the monitor's to emulate.
        software=1; perform();
        assert (fault && fault_vector==13 && fault_error=={21'd0,vector,3'd2} && writes==0) else $fatal(1,"virtual 8086 INT gate DPL");
        // The handler of a task's event must be ring-0 code.
        software=0; put(GATE,'h001b1234); perform();
        assert (fault && fault_vector==13 && fault_error=='h18 && writes==0) else $fatal(1,"virtual 8086 handler privilege");
        put(GATE,'h00081234);
        $display("PASS same-privilege 16-bit and 32-bit protected interrupt/trap gates and returns, 386 call gates, and virtual 8086 entry and exit");
        $finish;
    end
endmodule
