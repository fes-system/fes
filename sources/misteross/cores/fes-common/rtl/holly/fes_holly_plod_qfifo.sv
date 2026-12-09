module fes_holly_plod_qfifo (
    input logic clk, reset, clear,
    input logic push,pop,
    input logic [20:0] data,
    output logic full,empty,
    output logic [20:0] head
);
    (* ramstyle = "MLAB, no_rw_check" *) logic [20:0] qmem[16];
    logic [3:0] rd,wr;
    logic [4:0] used;
    logic [20:0] ram_head,bypass_data;
    logic bypass;
    wire run=!(reset||clear);
    wire store=push&&run;
    wire consume=pop&&run;
    wire [3:0] rd_next=rd+4'(consume);
    assign empty=used==0;
    assign full=used==16;
    assign head=bypass?bypass_data:ram_head;
    always_ff @(posedge clk) begin
        if(store) qmem[wr]<=data;
        ram_head<=qmem[rd_next];
        bypass<=store&&wr==rd_next;
        if(store) bypass_data<=data;
        if(!run)begin rd<=0;wr<=0;used<=0;end
        else begin
            rd<=rd_next;
            if(store) wr<=wr+1'b1;
            case({store,consume})
                2'b10:used<=used+1'b1;
                2'b01:used<=used-1'b1;
                default:;
            endcase
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset||clear) pop |-> !empty);
    assert property (@(posedge clk) disable iff(reset||clear) push |-> !full||pop);
    assert property (@(posedge clk) disable iff(reset||clear) pop |->
        head==qmem[rd]);
`endif
endmodule
