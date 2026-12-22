module fes_holly_plod_qfifo #(parameter int DATA_W=21) (
    input logic clk, reset, clear,
    input logic reserve,pop,
    input logic [DATA_W-1:0] data,
    output logic full,empty,
    output logic [DATA_W-1:0] head
);
    (* ramstyle = "MLAB, no_rw_check" *) logic [DATA_W-1:0] qmem[16];
    logic [3:0] rd,wr;
    logic [4:0] used;
    logic [DATA_W-1:0] ram_head,bypass_data;
    logic bypass;
    wire run=!(reset||clear);
    // A reservation owns a slot immediately. Its normalized data arrives
    // on the next clock, ahead of the first sampler vote for this token.
    // Count that slot for full, but only expose committed words to pop.
    logic pending;
    wire accept=reserve && run;
    wire store=pending && run;
    wire consume=pop&&run;
    wire [3:0] rd_next=rd+4'(consume);
    assign empty=used==5'(pending);
    assign full=used==16;
    assign head=bypass?bypass_data:ram_head;
    always_ff @(posedge clk) begin
        pending<=accept;
        if(store) qmem[wr]<=data;
        ram_head<=qmem[rd_next];
        bypass<=store&&wr==rd_next;
        if(store) bypass_data<=data;
        if(!run)begin rd<=0;wr<=0;used<=0;end
        else begin
            rd<=rd_next;
            if(store) wr<=wr+1'b1;
            case({accept,consume})
                2'b10:used<=used+1'b1;
                2'b01:used<=used-1'b1;
                default:;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset||clear) used<=16 && used>=5'(pending));
    assert property (@(posedge clk) disable iff(reset||clear) wr==rd+used[3:0]-4'(pending));
    assert property (@(posedge clk) disable iff(reset||clear) pop |-> !empty);
    assert property (@(posedge clk) disable iff(reset||clear) reserve |-> !full||pop);
    assert property (@(posedge clk) disable iff(reset||clear) pop |->
        head==qmem[rd]);
`endif
endmodule
