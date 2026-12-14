// Private serialized normalized ARM/G2 register transaction adapter.
// Payload is already aligned to a 4-byte word; mask identifies byte lanes.
// No software request can mutate an executing DSP program.
module aica_dsp_regs (
    input logic clk, reset,
    input logic host_valid, host_write,
    input logic [14:0] host_address,
    input logic [1:0] host_mask,
    input logic [15:0] host_data,
    output logic req_ready, reply, fault,
    output logic [15:0] rdata,
    input logic dsp_ready,dsp_unsupported,
    output logic busy, cfg_we, program_enabled,
    output logic [2:0] cfg_bank,
    output logic [8:0] cfg_addr,
    output logic [31:0] cfg_data,
    input logic [31:0] cfg_rdata,
    output logic mixs_read, mixs_write,
    output logic [3:0] mixs_lane,
    output logic signed [25:0] mixs_wdata,
    input logic signed [25:0] mixs_rdata
);
    typedef enum logic [2:0] {IDLE,WAIT_DSP,READ_CFG,COMMIT,WRITE_RBL,RETURN} phase_t;
    phase_t phase;
    logic [14:0] addr;
    logic wr, selected;
    logic [1:0] mask;
    logic [15:0] data, ring_raw, merged;
    logic [2:0] bank;
    logic [8:0] entry;
    logic ring, split, mixs, high_piece;
    logic [31:0] replace_value;
    logic [9:0] program_words;
    assign program_enabled=program_words!=0;
    assign req_ready=phase==IDLE && !reset;
    assign busy=phase!=IDLE || host_valid;
    assign reply=phase==RETURN && !reset;
    always_comb begin
        selected=1; bank=0;entry=0;ring=0;split=0;
        mixs=addr>=15'h4500 && addr<15'h4580;
        high_piece=addr[2];
        if (addr==15'h2804) begin ring=1;bank=7;end
        else if(addr>=15'h3000 && addr<15'h3200) begin bank=1;entry={2'b0,addr[8:2]};end
        else if(addr>=15'h3200 && addr<15'h3300) begin bank=2;entry={3'b0,addr[7:2]};end
        else if(addr>=15'h3400 && addr<15'h3c00) begin
            bank=0;entry=9'((addr-15'h3400)>>2);
        end else if(addr>=15'h4000 && addr<15'h4400) begin
            bank=3;entry={2'b0,addr[9:3]};split=1;
        end else if(addr>=15'h4400 && addr<15'h4500) begin
            bank=4;entry={4'b0,addr[7:3]};split=1;
        end else if(mixs) begin
            bank=3'd7;
        end else if(addr>=15'h4580 && addr<15'h45c0) begin
            bank=6;entry={5'b0,addr[5:2]};
        end else selected=0;
        if(addr[1:0]!=0) selected=0;
        merged=ring ? ring_raw : cfg_rdata[15:0];
        for(int i=0;i<2;++i) if(mask[i]) merged[8*i+:8]=data[8*i+:8];
        replace_value={16'b0,merged};
        if(split) begin
            replace_value=cfg_rdata;
            if(!high_piece) begin
                if(mask[0]) replace_value[7:0]=data[7:0];
            end else begin
                if(mask[0]) replace_value[15:8]=data[7:0];
                if(mask[1]) replace_value[31:16]={{8{data[15]}},data[15:8]};
            end
        end
        cfg_bank=bank;cfg_addr=entry;cfg_data=replace_value;
        if(ring && phase==COMMIT) cfg_data={11'b0,merged[9:0],11'b0}; // (RBP*2048)&0x1fffff
        if(phase==WRITE_RBL) begin
            cfg_addr=1;
            cfg_data=(32'd8192<<ring_raw[14:13])-1;
        end
        cfg_we=!reset && (phase==WRITE_RBL || (phase==COMMIT && wr && selected && !mixs && |mask));
        mixs_lane=addr[6:3];
        mixs_read=!reset && phase==READ_CFG && selected && mixs;
        mixs_write=!reset && phase==COMMIT && wr && selected && mixs &&
                   (high_piece ? |mask : mask[0]);
        // Low word exposes only bits 3:0. Upper word exposes bits 19:4;
        // writing its high byte replaces the sign extension above bit 19.
        mixs_wdata=mixs_rdata;
        if(!high_piece) begin
            if(mask[0]) mixs_wdata[3:0]=data[3:0];
        end else begin
            if(mask[0]) mixs_wdata[11:4]=data[7:0];
            if(mask[1]) mixs_wdata[25:12]={{6{data[15]}},data[15:8]};
        end
    end
    always_ff @(posedge clk) begin
        if(reset) begin
            phase<=IDLE;ring_raw<=0;rdata<=0;fault<=0;program_words<=0;
        end else case(phase)
            IDLE: if(host_valid) begin
                addr<=host_address;wr<=host_write;mask<=host_mask;data<=host_data;
                fault<=0;phase<=WAIT_DSP;
            end
            WAIT_DSP: if(dsp_unsupported) begin
                rdata<=0;fault<=1;phase<=RETURN;
            end else if(dsp_ready) phase<=READ_CFG;
            READ_CFG: phase<=COMMIT;
            COMMIT: begin
                fault<=!selected;
                if(!selected) rdata<=0;
                else if(ring) rdata<=ring_raw;
                else if(mixs) rdata<=high_piece ? mixs_rdata[19:4] : {12'b0,mixs_rdata[3:0]};
                else if(split) rdata<= high_piece ? cfg_rdata[23:8] : {8'b0,cfg_rdata[7:0]};
                else rdata<=cfg_rdata[15:0];
                if(bank==0 && wr && selected && |mask) begin
                    if(merged!=0 && cfg_rdata[15:0]==0) program_words<=program_words+10'd1;
                    if(merged==0 && cfg_rdata[15:0]!=0) program_words<=program_words-10'd1;
                end
                if(ring && wr && |mask && selected) begin
                    ring_raw<=merged;
                    phase<=WRITE_RBL;
                end else phase<=RETURN;
            end
            WRITE_RBL: phase<=RETURN;
            RETURN: phase<=IDLE;
            default: phase<=IDLE;
        endcase
    end
endmodule
