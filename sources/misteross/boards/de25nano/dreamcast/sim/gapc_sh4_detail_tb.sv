module gapc_sh4_detail_tb #(parameter bit ONE_HOT_STAGE=1);
    bit clk;
    always #2.5ns clk<=!clk;
    bit reset=1;
    logic mem_valid,mem_rvalid,mem_read_line,mem_r_last,retired;
    logic [3:0] mem_wstrb,fault,trace_gapk_cpu_detail;
    logic [31:0] mem_addr,mem_rdata,retired_pc;
    logic [6:0] trace_gapk_cpu_base,unused_wram;
    logic [1:0] trace_gapk_data_wait,trace_gapk_ifill;
    logic [31:0] image [0:63];
    fes_sh4 #(.RESET_PC(0),.RESET_CCR(16'h0101),.STOP_ON_RESET_EXCEPTION(1),
              .ONE_HOT_STAGE(ONE_HOT_STAGE),.STREAM_WRAM_REFILL(1)) cpu(
        .clk,.reset,.manual_reset(1'b0),.peripheral_restart_ready(1'b1),
        .peripheral_restart_pending(),.peripheral_restart(),.standby(1'b0),.standby_ready(1'b0),
        .sleeping(),.standby_wake(),.irq_above_mask('0),.irq_event('0),
        .nmi(1'b0),.nmi_while_blocked(1'b0),.irq_ack(),.nmi_ack(),
        .mem_valid,.mem_lock(),.mem_sq(),.mem_read_line,.mem_rmask(),.mem_ready(1'b1),
        .mem_addr,.mem_wstrb,.mem_wdata(),.mem_rvalid,.mem_r_last,.mem_rdata,
        .retired,.retired_pc,.fault,.fault_pc(),
        .trace_gapk_cpu_base,.trace_gapk_cpu_wram(unused_wram),.trace_gapk_cpu_detail,
        .trace_gapk_data_wait,.trace_gapk_ifill,.trace_gapk_irq_take(),.trace_gapk_sleep_exit());

    logic [2:0] beats_left;
    logic [5:0] next_word;
    int streams, scalar_tail;
    always_ff @(posedge clk) begin
        mem_rvalid<=!reset && (mem_valid || beats_left!=0);
        mem_r_last<=1;
        if (reset) begin
            beats_left<=0;
            streams<=0;
            scalar_tail<=0;
        end else if (mem_valid) begin
            assert(mem_wstrb==0 && mem_addr[1:0]==0 && beats_left==0);
            mem_rdata<=image[mem_addr[7:2]];
            if (mem_read_line) begin
                assert(mem_addr inside {32'h0c0000c0,32'h0c0000e0});
                streams<=streams+1;
                // Decline the second stream after two beats. The cache
                // fetches the last six words with scalar requests.
                beats_left<=mem_addr[5] ? 3'd1 : 3'd7;
                next_word<=mem_addr[7:2]+1'b1;
                mem_r_last<=0;
            end else if (mem_addr inside {[32'h0c0000e8:32'h0c0000fc]})
                scalar_tail<=scalar_tail+1;
        end else if (beats_left!=0) begin
            mem_rdata<=image[next_word];
            mem_r_last<=beats_left==1;
            beats_left<=beats_left-1'b1;
            next_word<=next_word+1'b1;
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
    int phases[32][3];
    // Independent predicate for the original internal DATA_WAIT slot.
    wire data_wait_stage=ONE_HOT_STAGE ? cpu.stage[cpu.STAGE_DATA_WAIT_BIT] : int'(cpu.stage)==6;
    wire internal_wait=data_wait_stage && trace_gapk_cpu_base==0 &&
        !unused_wram[5] && !(cpu.bus_state!=0 && !cpu.bus_fetch && !cpu.bus_sq) &&
        !cpu.data_bus_request;
    logic [15:0] core_seen;
    int entries,body,started,completed,cancelled;
    always @(posedge clk) if (!reset) begin
        assert(fault==0);
        if (trace_gapk_cpu_base[6]) begin
            case (cpu.pc)
                32'h8c12cb98: begin
                    assert(trace_gapk_cpu_detail==2);
                    entries<=entries+1;
                end
                32'h8c12cb9a,32'h8c12cb9c,32'h8c12cb9e,32'h8c12bf50,32'h8c12bf52: begin
                    assert(trace_gapk_cpu_detail==1);
                    body<=body+1;
                end
                default: assert(trace_gapk_cpu_detail==0);
            endcase
        end
        assert(started-completed-cancelled inside {0,1});
        case (trace_gapk_ifill)
            1: started<=started+1;
            2: completed<=completed+1;
            3: cancelled<=cancelled+1;
            default: ;
        endcase
        assert(internal_wait==(trace_gapk_cpu_base==0 && !unused_wram[5] && trace_gapk_cpu_detail==6));
        if (internal_wait) begin
            assert(trace_gapk_data_wait<3);
            phases[cpu.pc[5:1]][trace_gapk_data_wait]<=phases[cpu.pc[5:1]][trace_gapk_data_wait]+1;
        end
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
    task automatic check_wait(input int pc, cache_return, refill_handoff, request_setup);
        assert(phases[pc/2][0]==cache_return && phases[pc/2][1]==refill_handoff && phases[pc/2][2]==request_setup)
            else $fatal(1,"PC %h DATA_WAIT return/refill/setup %p expected %0d/%0d/%0d",
                        pc,phases[pc/2],cache_return,refill_handoff,request_setup);
    endtask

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
        emit('h1c,16'hd619); // literal 0x84 to R6
        emit('h1e,16'h6262); // MOV.L @R6,R2: cold streaming load
        emit('h20,16'h6362); // MOV.L @R6,R3: warm load
        emit('h22,16'h2632); // MOV.L R3,@R6: warm copy-back store
        emit('h24,16'hd718); // literal 0x88 to R7
        emit('h26,16'h2732); // MOV.L R3,@R7: cold copy-back store, short stream
        emit('h28,16'h6472); // MOV.L @R7,R4: warm after the store
        emit('h2a,16'hd618); emit('h2c,16'h6262); // P2 uncached load
        emit('h2e,16'hd618); emit('h30,16'h6262); // instruction-cache array read
        emit('h32,16'hd618); emit('h34,16'h6262); // UBC register read
        emit('h36,16'hd81c); emit('h38,16'h482b); // load 0xa8 then JMP @R8
        image['ha8/4]=32'h8c12cb98;
        emit('h9c,16'hb9d8); // BSR 8c12bf50, PR=8c12cba0
        emit('h50,16'h000b); // RTS, followed by its slot
        image['h80/4]='ha0;
        image['h84/4]=32'h0c0000c0; image['h88/4]=32'h0c0000e0;
        image['h8c/4]=32'hac000060; image['h90/4]=32'hf1000000; image['h94/4]=32'hff200000;
        image['ha0/4]=32'h4080_0000;
        image['ha4/4]=32'h4080_0000;
        @(negedge clk); reset=0;
        do @(negedge clk); while (!(retired && retired_pc=='h34));
        assert(streams==2 && scalar_tail==6);
        check_wait('h06,0,1,1); // ordinary scalar line refill
        check_wait('h08,1,0,1);
        check_wait('h1e,0,1,1);
        check_wait('h20,1,0,1);
        check_wait('h22,1,0,2); // CHECK, UPDATE, DONE
        check_wait('h26,0,2,1); // final refill hands off through UPDATE and DONE
        check_wait('h28,1,0,1);
        check_wait('h2c,1,0,1); // scalar bus return is not a cache-line refill
        check_wait('h30,1,0,1);
        check_wait('h34,0,0,1); // local debug register returns outside both caches
        $display("PASS executing SH-4 DATA_WAIT: scalar/stream/short refills, warm hits, stores, P2, cache array and UBC (onehot=%0d)",ONE_HOT_STAGE);
        assert(waits[0]==63 && waits[1]>0 && waits[3]>0 && waits[4]>0 && waits[8]>0 && waits[9]>0);
        assert(core_seen[3] && core_seen[5] && core_seen[6] && core_seen[7] && core_seen[10] && core_seen[11]);
        $display("PASS executing SH-4 opcode attribution, FSRRA=%0d wait clocks, core states=%h, onehot=%0d",
                 waits[0],core_seen,ONE_HOT_STAGE);
        // The instruction before entry, both delay slots, and the shared
        // helper must be classified on their own COMMIT edges.
        do @(negedge clk); while (!(retired && retired_pc==32'h8c12bf52));
        assert(entries==1 && body==5 && completed>=4);
        $display("PASS callback and I-cache starts=%0d completed=%0d cancelled=%0d",started,completed,cancelled);
        $finish;
    end
    initial begin
        #6000ns;
        $fatal(1,"timeout");
    end
endmodule
