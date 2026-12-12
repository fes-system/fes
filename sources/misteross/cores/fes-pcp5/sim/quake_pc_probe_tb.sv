module frame_probe_tb;
    bit clk, reset, game, stop, issue_terminal, executing;
    logic [31:0] eip=0, fetch_eip=0, u=0, v=0, edx=0;
    logic [1:0] n=0;
    logic [4:0] count=0, issue_count=0;
    logic [127:0] bytes=0, issue_bytes=0;
    quake_pc_probe probe(.clk,.reset,.paged_game(game),.stopped(stop),.cs(16'ha4),
                         .linear_pc(32'h10000000+eip),.cr0(32'h80000011),.cr3(32'h36000),.cr4(32'h10),
                         .eip,.fetch_eip,.executing,.retired_u(u),.retired_v(v),.host_frame(edx),.retired(n),
                         .bytes,.count,.issue_terminal,.issue_bytes,.issue_count);
    bit issue, gate_done;
    logic [31:0] stub_ip, stub_base, a, c, cr0;
    logic [15:0] op;
    quake_dpmi_probe dpmi(.clk,.reset,.issue,.gate_delivered(gate_done),.vector(8'h31),
                          .cs(16'h84),.ss(16'h8c),.cs_ar(16'h9a),.ss_ar(16'h4093),
                          .handler_cs(16'h28),.ip(stub_ip),.cs_base(stub_base),.ss_base(32'h2baf0),
                          .eax(a),.ecx(c),.esp(32'h770),.cr0,.cr3(32'h36000),.cr4(32'h10),
                          .handler_ip(32'h3b0d),.handler_base(32'h216b0),.handler_esp(32'h764),
                          .count(5'd2),.opcode(op));
    logic callback, keyboard_issue, keyboard_retired;
    logic [31:0] keyboard_pc;
    logic [7:0] keyboard_op;
    quake_keyboard_probe keyboard(.clk,.reset,.paged_callback(callback),.issue(keyboard_issue),
                                 .retired(keyboard_retired),.linear_pc(keyboard_pc),.opcode(keyboard_op));
    task automatic tick;
        #1 clk=1; #1 clk=0;
    endtask
    task automatic set_fetch(input logic [31:0] pc, input logic [127:0] insns, input logic [4:0] valid_bytes,
                             input bit terminal=1);
        n=0; eip=pc; fetch_eip=pc; executing=0; bytes=insns; count=valid_bytes;
        issue_terminal=terminal; issue_bytes=insns; issue_count=valid_bytes; tick();
    endtask
    task automatic retire(input logic [31:0] pc, input logic [31:0] first, second, input logic [1:0] number);
        eip=pc; fetch_eip=pc; executing=1; u=first; v=second; n=number; bytes=0; count=0; issue_terminal=0; tick();
    endtask
    task automatic key_op(input logic valid, input logic [7:0] op,
                          input logic [31:0] address, target);
        callback=valid;keyboard_issue=1;keyboard_retired=0;keyboard_pc=address;keyboard_op=op;tick();
        keyboard_issue=0;tick();
        keyboard_retired=1;keyboard_pc=target;tick();
        keyboard_retired=0;
    endtask
    initial begin
        reset=1;tick();reset=0;game=1;
        set_fetch(32'h3aad,128'h0006c98c1589,5); retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c158a,6); retire(32'h3ab3,32'h3aad,0,1);
        game=0;set_fetch(32'h3aad,128'h0006c98c1589,6); game=1;
        retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6); retire(32'h3ab3,32'h0100,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6,0); retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6,0);
        issue_bytes=128'h0006c98c158a; issue_terminal=1; tick();
        retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6);
        fetch_eip=32'h3ab3; executing=0; issue_terminal=0; tick(); // Abandoned in execute by a fault.
        retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6);
        fetch_eip=32'h3ab3; executing=1; issue_terminal=0; tick(); tick(); // The store waits in execute.
        edx=43;retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3aad,128'h0006c98c1589,6,0);
        bytes=0; count=0; issue_terminal=1; tick(); // The held issue packet outlives the raw window.
        edx=44;retire(32'h3ab3,32'h3aad,0,1);
        set_fetch(32'h3ba0,128'h00000001b89090,7);
        edx=45;retire(32'h3ba7,32'h3ba0,32'h3ba2,2);
        set_fetch(32'h3aad,128'h0006c98c1589,6);reset=1;tick();reset=0;
        retire(32'h3ab3,32'h3aad,0,1);
        #1 clk=1; stop=1; #1 clk=0; #1;
        stop=0;issue=1;stub_base=32'h2baf0;stub_ip=32'h24c;cr0=32'he0000019;
        a=0;c=1;op=16'h31cd;tick(); // Missing real-mode query.
        cr0=32'h60000010;stub_ip=32'hde;a=32'h1687;op=16'h2fcd;tick();
        cr0=32'he0000019;stub_ip=32'h24c;a=0;op=16'h31cd;stub_base=32'h2caf0;tick();
        stub_base=32'h2baf0;tick();
        issue=0;gate_done=1;stub_ip=32'h300;tick();
        stub_ip=32'h24c;tick();tick();
        key_op(0,8'h60,32'h10ee0006,32'h10ee0007); // Not the original paged vector.
        key_op(1,8'h61,32'h10ee0006,32'h10ee0007); // Not the right opcode.
        key_op(1,8'h60,32'h10ee0006,32'h00001a07); // Fault/redirect, not a retire.
        key_op(1,8'h60,32'h10ee0006,32'h10ee0007);
        key_op(1,8'h61,32'h10ee004b,32'h10ee004c);
        key_op(1,8'hcf,32'h10ee0053,32'h10003123);
        $finish;
    end
endmodule
