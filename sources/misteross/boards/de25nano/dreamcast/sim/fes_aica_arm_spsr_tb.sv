// Single-DUT ARM architectural SPSR and exception test.  All expectations are
// derived from ARM instructions and observable bus, PC and fault signals.
module fes_aica_arm_spsr_tb;
  logic clk=0, reset=1, fiq=0, ready=0;
  logic [31:0] rdata=0;
  wire va,wa,fa;
  wire [23:0] aa;
  wire [1:0] sa;
  wire [31:0] da,pa,oa;
  fes_aica_arm_boot dut(clk,reset,fiq,va,wa,aa,sa,da,ready,rdata,pa,oa,fa);
  logic [31:0] mem [0:1023];
  logic [31:0] expected [0:255];
  integer p, oi, i, j, k, slot, cycle, reset_marker, fiq_marker, bx_marker, fault_pc;
  integer fiq_count=0, epoch_fiq=0, resets=0, writes=0, stalls=0, saw_swi=0, saw_block=0, saw_bx=0;
  bit fiq_armed=0, reset_done=0, reset_transfer=0, reset_block=0, reset_fault=0;
  logic [31:0] v, mask, mode, src;
  task automatic emit(input logic [31:0] word); mem[p>>2]=word; p=p+4; endtask
  task automatic lit0(input integer addr); emit(32'he59f0000 | (addr-(p+8))); endtask
  task automatic read_store(input logic [31:0] value);
    emit(32'he14f2000); expected[oi]=value;
    emit(32'he5812000 | (oi*4)); oi=oi+1;
  endtask
  initial begin
    for(i=0;i<1024;i=i+1) mem[i]=0;
    mem[0]=32'hea000006; // Reset vector -> 0x20.
    mem[2]=32'hea00013c; // SWI vector -> 0x500.
    mem[7]=32'hea000177; // FIQ vector -> 0x600.
    mem['h700>>2]=32'h12345678; mem['h704>>2]=32'ha5c3e17b;
    mem['h708>>2]=32'h000000d3; mem['h70c>>2]=32'h00000900;
    p='h20; oi=0;
    emit(32'he3a01b02); // r1 = 0x800, capture MRS values.
    for (i=0;i<5;i=i+1) begin
      case(i) 0: mode='hd1; 1: mode='hd2; 2: mode='hd3; 3: mode='hd7; default: mode='hdb; endcase
      emit(32'he321f000 | mode); // MSR CPSR_c, #mode
      read_store(0); // confirms reset clears each bank, including after nonzero writes
      lit0('h700); emit(32'he16ff000); // MSR SPSR_fsxc,r0
      read_store(32'h12345678);
      lit0('h704); v=32'h12345678;
      for(j=0;j<4;j=j+1) begin
        emit(32'he160f000 | (1 << (16+j)));
        mask=32'hff << (j*8); v=(v & ~mask) | (32'ha5c3e17b & mask);
        read_store(v);
      end
    end
    reset_marker=p;
    // Exercise every possible SPSR byte mask in UND, alternating source words.
    v=32'ha5c3e17b;
    for(i=0;i<16;i=i+1) begin
      if(i & 1) begin lit0('h700); src=32'h12345678; end
      else begin lit0('h704); src=32'ha5c3e17b; end
      emit(32'he160f000 | (i << 16));
      mask=0; for(k=0;k<4;k=k+1) if(i & (1<<k)) mask=mask | (32'hff << (k*8));
      v=(v & ~mask) | (src & mask); read_store(v);
    end
    emit(32'he321f0df); // System mode: bank zero.
    lit0('h700); emit(32'he16ff000); read_store(0);
    emit(32'he321f0d3); lit0('h700); emit(32'he16ff000);
    emit(32'h016ff000); // Failed-condition MSR: Z=0.
    emit(32'h0f000000); // Failed-condition SWI.
    read_store(32'h12345678);
    emit(32'hef000000); // SWI from SVC: write and immediately read same bank.
    emit(32'he321f091); // FIQ mode, unmasked; next boundary takes FIQ.
    fiq_marker=p;
    emit(32'he321f0d3);
    lit0('h708); emit(32'he16ff000); // SPSR_SVC=0xd3.
    emit(32'he59f1000 | ('h70c-(p+8))); // r1=0x900
    mem['h900>>2]=p+4; emit(32'he8d18000); // LDMIA r1,{pc}^ restores SPSR.
    emit(32'he10f2000); emit(32'he58120f0); // Store restored CPSR at 0x9f0.
    emit(32'he59f3000 | ('h710-(p+8))); // Load successful BX target.
    mem['h710>>2]=p+8; emit(32'he12fff13); emit(32'he58100f4); // Skip a store to 0x9f4.
    bx_marker=p;
    emit(32'he3a03001); fault_pc=p; emit(32'he12fff13); // BX r3: Thumb fault.
    if(p >= 'h500) $fatal(1,"program overlaps handler");
    p='h500; emit(32'he14f2000); emit(32'he58120fc); emit(32'he1b0f00e); // SWI
    p='h600; emit(32'he14f2000); emit(32'he58120f8); emit(32'he25ef004); // FIQ
    for(cycle=0;cycle<200000;cycle=cycle+1) begin
      if(cycle==2 || cycle==6) reset=1;
      if(cycle==3 || cycle==7) reset=0;
      ready=(cycle % 9 == 0) || (cycle % 13 == 0);
      #1; clk=0; #1;
      if(reset_done && reset && cycle>7) reset=0;
      if(!reset_done && pa==reset_marker && va) begin reset=1; reset_done=1; resets=resets+1; end
      else if(reset_done && !reset_transfer && va && wa && aa[23:8]==16'h0008 && !ready) begin
        reset=1; reset_transfer=1; fiq_armed=0; fiq=0; resets=resets+1;
      end else if(reset_transfer && !reset_block && va && !wa && aa==24'h000900 && !ready) begin
        reset=1; reset_block=1; fiq_armed=0; fiq=0; resets=resets+1;
      end else if(reset_block && !reset_fault && fa) begin
        reset=1; reset_fault=1; fiq_armed=0; fiq=0; resets=resets+1;
      end
      if(reset) begin
        // Require results and paths to be produced after the latest reset.
        for(slot=0;slot<64;slot=slot+1) mem[('h800>>2)+slot]=32'hdeadc0de;
        mem['h9f0>>2]=32'hdeadc0de; mem['h9f4>>2]=0;
        saw_swi=0; saw_block=0; saw_bx=0; epoch_fiq=0; fiq_armed=0; fiq=0;
      end
      if(!reset && reset_done && !fiq_armed && pa==fiq_marker) begin fiq=1; fiq_armed=1; end
      if(fiq && pa==32'h1c) begin fiq=0; fiq_count=fiq_count+1; epoch_fiq=epoch_fiq+1; end
      #1;
      rdata=mem[aa[11:2]];
      if(va && !ready) stalls=stalls+1;
      if(va && ready && wa) begin mem[aa[11:2]]=da; writes=writes+1; end
      if(pa=='h500) saw_swi=1;
      if(pa==bx_marker) saw_bx=1;
      if(va && !wa && aa==24'h000900) saw_block=1;
      #1; clk=1; #1;
      if(fa && reset_fault) begin
        if(!reset_done || !reset_transfer || !reset_block || epoch_fiq<1 || !saw_swi || !saw_block || !saw_bx || stalls==0) $fatal(1,"coverage reset=%d fiq=%d swi=%d block=%d bx=%d stalls=%d",resets,epoch_fiq,saw_swi,saw_block,saw_bx,stalls);
        if(mem['h9f4>>2] !== 0) $fatal(1,"BX did not skip store");
        if(mem['h9f0>>2] !== 32'h000000d3) $fatal(1,"LDM^ did not restore CPSR");
        if(pa !== 32'(fault_pc) || oa !== 32'he12fff13) $fatal(1,"unexpected fault PC or opcode");
        for(i=0;i<oi;i=i+1) if(mem[('h800>>2)+i] !== expected[i]) $fatal(1,"MRS %0d got %h expected %h",i,mem[('h800>>2)+i],expected[i]);
        if(mem['h8fc>>2]!==32'h000000d3 || mem['h8f8>>2]!==32'h00000091) $fatal(1,"exception save mismatch SWI=%h FIQ=%h",mem['h8fc>>2],mem['h8f8>>2]);
        $display("PASS cycles=%0d writes=%0d stalls=%0d resets=%0d fiq=%0d",cycle,writes,stalls,resets,fiq_count); $finish;
      end
    end
    $fatal(1,"timeout pc=%h fault=%b",pa,fa);
  end
endmodule
