module gapc_sh4_detail_tb #(parameter bit ONE_HOT_STAGE=1);
    bit clk;
    always #2.5ns clk<=!clk;
    bit reset=1;
    logic mem_valid,mem_rvalid,retired;
    logic [3:0] mem_wstrb,fault,trace_gapk_cpu_detail;
    logic [31:0] mem_addr,mem_rdata,retired_pc;
    logic [6:0] trace_gapk_cpu_base,unused_wram;
    logic [31:0] image [0:63];
    fes_sh4 #(.RESET_PC(0),.RESET_CCR(16'h0103),.STOP_ON_RESET_EXCEPTION(1),
              .ONE_HOT_STAGE(ONE_HOT_STAGE)) cpu(
        .clk,.reset,.manual_reset(1'b0),.peripheral_restart_ready(1'b1),
        .peripheral_restart_pending(),.peripheral_restart(),.standby(1'b0),.standby_ready(1'b0),
        .sleeping(),.standby_wake(),.irq_above_mask('0),.irq_event('0),
        .nmi(1'b0),.nmi_while_blocked(1'b0),.irq_ack(),.nmi_ack(),
        .mem_valid,.mem_lock(),.mem_sq(),.mem_read_line(),.mem_rmask(),.mem_ready(1'b1),
        .mem_addr,.mem_wstrb,.mem_wdata(),.mem_rvalid,.mem_r_last(1'b1),.mem_rdata,
        .retired,.retired_pc,.fault,.fault_pc(),
        .trace_gapk_cpu_base,.trace_gapk_cpu_wram(unused_wram),.trace_gapk_cpu_detail,
        .trace_gapk_irq_take(),.trace_gapk_sleep_exit());

    always_ff @(posedge clk) begin
        mem_rvalid<=mem_valid && !reset;
        if (mem_valid) begin
            assert(mem_wstrb==0 && mem_addr[31:8]==0 && mem_addr[1:0]==0);
            mem_rdata<=image[mem_addr[7:2]];
        end
    end
    task automatic emit(input int addr, input logic [15:0] word);
        image[addr/4][16*((addr/2)%2)+:16]=word;
    endtask

    logic [15:0] probe_opcode;
    logic [3:0] probe_code;
    gapc_sh4_fp_opcode probe(.ir(probe_opcode),.code(probe_code));
    localparam logic [15:0] FP_OPS[16]='{
        16'hf47d,16'hf5fd,16'hf9ed,16'hf45e,16'hf452,16'hf450,16'hf451,16'hf453,
        16'hf56d,16'hfefd,16'hf455,16'hf42d,16'hf43d,16'hf4ad,16'hf4bd,16'hf3fd
    };
    int waits[16];
    logic [15:0] core_seen;
    always @(posedge clk) if (!reset) begin
        assert(fault==0);
        if (trace_gapk_cpu_base[4]) begin
            // Separate instructions in consecutive guest PCs. The last
            // retired instruction and a prefetched next word are wrong.
            case (cpu.pc)
                'h0a: assert(trace_gapk_cpu_detail==0); // FSRRA
                'h0c: assert(trace_gapk_cpu_detail==8); // FSQRT
                'h0e: assert(trace_gapk_cpu_detail==4); // FMUL
                'h12: assert(trace_gapk_cpu_detail==3); // FMAC
                'h16: assert(trace_gapk_cpu_detail==9); // FSCA
                'h18: assert(trace_gapk_cpu_detail==1); // FTRV
                default: $fatal(1,"unexpected FP wait at guest PC %h",cpu.pc);
            endcase
            waits[trace_gapk_cpu_detail]<=waits[trace_gapk_cpu_detail]+1;
        end else if (trace_gapk_cpu_base==0 && !unused_wram[5])
            core_seen[trace_gapk_cpu_detail]<=1;
    end

    initial begin
        for (int i=0;i<16;i++) begin
            probe_opcode=FP_OPS[i];
            #1ns;
            assert(probe_code==4'(i)) else $fatal(1,"wrong opcode group %0d",i);
        end
        image='{default:32'h0009_0009};
        emit('h00,16'he000); // MOV #0,R0
        emit('h02,16'h406a); // LDS R0,FPSCR
        emit('h04,16'hd51e); // MOV.L literal at 0x80,R5
        emit('h06,16'hf459); // FMOV.S @R5+,FR4 (4.0)
        emit('h08,16'hf559); // FMOV.S @R5+,FR5 (4.0)
        emit('h0a,16'hf47d);
        emit('h0c,16'hf56d);
        emit('h0e,16'hf452);
        emit('h10,16'hf08d); // FLDI0 FR0
        emit('h12,16'hf45e);
        emit('h14,16'h405a); // LDS R0,FPUL
        emit('h16,16'hfefd);
        emit('h18,16'hf5fd);
        emit('h1a,16'h6213); // MOV R1,R2
        image['h80/4]='ha0;
        image['ha0/4]=32'h4080_0000;
        image['ha4/4]=32'h4080_0000;
        @(negedge clk); reset=0;
        do @(negedge clk); while (!(retired && retired_pc=='h1a));
        assert(waits[0]==63 && waits[1]>0 && waits[3]>0 && waits[4]>0 && waits[8]>0 && waits[9]>0);
        assert(core_seen[3] && core_seen[5] && core_seen[6] && core_seen[7] && core_seen[10] && core_seen[11]);
        $display("PASS executing SH-4 opcode attribution, FSRRA=%0d wait clocks, core states=%h, onehot=%0d",
                 waits[0],core_seen,ONE_HOT_STAGE);
        $finish;
    end
    initial begin
        #6000ns;
        $fatal(1,"timeout");
    end
endmodule
