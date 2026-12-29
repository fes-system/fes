module fes_wave_dc_fifo #(parameter W=8, AW=3, parameter bit USE_MLAB=0) (
    input logic wclk,rclk,wreset,rreset,
    input logic push,
    input logic [W-1:0] wdata,
    output logic full,
    input logic pop,
    output logic [W-1:0] rdata,
    output logic empty
);
    // wreset/rreset are local qualified versions of one common hard
    // transport reset. Audio-local resets never clear this storage.
    // The port shape is synchronous dual-clock RAM, no combinational
    // memory read and no array/output-data reset. Capacity is RAM depth
    // plus a registered destination head; the caller separately caps
    // outstanding requests by reserved response storage.
    logic [AW:0] wp,rp;
    (* preserve, dont_merge *) logic [AW:0] wgray,rgray;
    (* preserve, dont_merge *) logic [AW:0] rq1,rq2,wq1,wq2;
    (* preserve, dont_merge *) logic rlive1,rlive2,wlive1,wlive2;
    logic head_valid;
    wire wlive=!wreset,rlive=!rreset;
    wire wactive=wlive&&rlive2,ractive=rlive&&wlive2;
    wire [AW:0] wn=wp+1'b1;
    wire [AW:0] rn=rp+1'b1;
    wire wpush=push&&!full;
    wire prefetch=ractive && (!head_valid||pop) && rgray!=wq2;
    assign full=!wactive || wgray=={~rq2[AW:AW-1],rq2[AW-2:0]};
    assign empty=!ractive || !head_valid;

    if (USE_MLAB) begin : mlab_store
        (* ramstyle="MLAB,no_rw_check" *) logic [W-1:0] memory[1<<AW];
        always_ff @(posedge wclk) if(wpush) memory[wp[AW-1:0]]<=wdata;
        always_ff @(posedge rclk) if(prefetch) rdata<=memory[rp[AW-1:0]];
    end else begin : m20k_store
        (* ramstyle="M20K,no_rw_check" *) logic [W-1:0] memory[1<<AW];
        always_ff @(posedge wclk) if(wpush) memory[wp[AW-1:0]]<=wdata;
        always_ff @(posedge rclk) if(prefetch) rdata<=memory[rp[AW-1:0]];
    end

    always_ff @(posedge wclk) begin
        if(wreset) begin
            wp<=0;wgray<=0;rq1<=0;rq2<=0;rlive1<=0;rlive2<=0;
        end else begin
            rq1<=rgray;rq2<=rq1;rlive1<=rlive;rlive2<=rlive1;
            if(wpush)begin wp<=wn;wgray<=wn^(wn>>1);end
        end
    end
    always_ff @(posedge rclk) begin
        if(rreset) begin
            rp<=0;rgray<=0;wq1<=0;wq2<=0;wlive1<=0;wlive2<=0;head_valid<=0;
        end else begin
            wq1<=wgray;wq2<=wq1;wlive1<=wlive;wlive2<=wlive1;
            if(prefetch)begin rp<=rn;rgray<=rn^(rn>>1);head_valid<=1;end
            else if(pop)head_valid<=0;
        end
    end
endmodule
