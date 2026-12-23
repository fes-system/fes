// Holly's channel-2 YUV420 input. One macroblock is two 8x8 chroma
// planes followed by four 8x8 luma quadrants, all in raster order.
module fes_dreamcast_yuv (
    input  logic clk, reset,
    input  logic reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0] reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic in_valid,
    input  logic [31:0] in_data,
    output logic in_ready,
    output logic out_valid,
    output logic [22:2] out_address,
    output logic [31:0] out_data,
    input  logic out_ready,
    output logic complete
);
    localparam logic [28:2] BASE = 27'h17e052, CTRL = 27'h17e053, COUNT = 27'h17e054;
    logic [22:2] base, row_start;
    logic [5:0] width_m1, height_m1, block_x, block_y;
    logic [12:0] count;
    logic form, tiled, restart;
    logic [6:0] index;
    typedef enum logic [2:0] {LOAD, READ_U, READ_V, READ_Y, PACK, STORE} state_t;
    state_t state;

    wire unused_bits = &{1'b0,reg_wdata[31:25],reg_wdata[23]};
    assign reg_selected = reg_address inside {BASE, CTRL, COUNT};
    wire configure = reg_valid && reg_wstrb == 4'hf && state == LOAD;
    wire set_base = configure && reg_address == BASE;
    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            BASE: reg_rdata <= {9'b0,base,2'b0};
            CTRL: reg_rdata <= {7'b0,form,7'b0,tiled,2'b0,height_m1,2'b0,width_m1};
            default: reg_rdata <= {19'b0,count};
        endcase
        if (reset) begin
            base <= 0;
            {form,tiled,height_m1,width_m1} <= 0;
        end else if (set_base)
            base <= reg_wdata[22:2];
        else if (configure && reg_address == CTRL)
            {form,tiled,height_m1,width_m1} <= {reg_wdata[24],reg_wdata[16],reg_wdata[13:8],reg_wdata[5:0]};
    end

    // Time-share a single synchronous store. During output index counts
    // pixel pairs. One chroma sample covers the same pair on two rows.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] block [96];
    logic [31:0] word;
    logic [7:0] u, v;
    wire [15:0] luma = index[0] ? word[31:16] : word[15:0];
    wire [7:0] chroma = word[{index[1:0],3'b0} +: 8];
    wire [6:0] read_index = state == READ_Y ?
        {2'b01,5'b0} + {1'b0,index[6],index[2],index[5:3],index[1]} :
        {2'b0,state == READ_V,index[6:4],index[2]};
    wire last_pair = &index;
    wire last_column = block_x == width_m1;
    wire last_block = last_column && block_y == height_m1;
    wire [6:0] width_blocks = {1'b0,width_m1} + 7'd1;
    wire [22:2] stride = {11'b0,width_blocks,3'b0};
    assign out_valid = state == STORE;

    // Hold the final input beat until its VRAM writes retire. Thus C2
    // completion cannot race the next BASE write or texture fetch.
    assign in_ready = state == LOAD ? !form && !tiled && index != 95 :
                      out_valid && out_ready && last_pair;
    always_ff @(posedge clk) begin
        if (state == LOAD && in_valid && !form && !tiled)
            block[index] <= in_data;
        word <= block[read_index];
    end
    always_ff @(posedge clk) begin
        complete <= 0;
        if (reset || set_base) begin
            state <= LOAD;
            count <= 0;
            restart <= 0;
            index <= 0;
            {block_x,block_y} <= 0;
            row_start <= reset ? '0 : reg_wdata[22:2];
        end else case (state)
            LOAD: if (in_valid && !form && !tiled) begin
                if (restart) begin
                    count <= 0;
                    restart <= 0;
                    row_start <= base;
                end
                if (index == 95) begin
                    state <= READ_U;
                    index <= 0;
                    out_address <= row_start;
                end else index <= index + 1'b1;
            end
            READ_U: state <= READ_V;
            READ_V: begin u <= chroma; state <= READ_Y; end
            READ_Y: begin v <= chroma; state <= PACK; end
            PACK: begin
                out_data <= {luma[15:8],v,luma[7:0],u};
                state <= STORE;
            end
            STORE: if (out_ready) begin
                index <= index + 1'b1;
                if (last_pair) begin
                    state <= LOAD;
                    complete <= last_block;
                    restart <= last_block;
                    count <= count + 1'b1;
                    block_x <= last_column ? 0 : block_x + 1'b1;
                    if (last_column)
                        block_y <= last_block ? 0 : block_y + 1'b1;
                    // At the right edge the next block starts immediately
                    // after this word. Otherwise advance 16 pixels across.
                    row_start <= last_column ? out_address + 1'b1 : row_start + 21'd8;
                end else begin
                    state <= READ_U;
                    out_address <= out_address + ((&index[2:0]) ? stride - 21'd7 : 21'd1);
                end
            end
            default: state <= LOAD;
        endcase
    end
endmodule
