// The HPS mailbox accepts one request until its response. Hold firmware
// accesses on the loader bus until Bank B completes them. This is not a
// general HPS memory aperture: only loader control, ROM and flash are exposed.
module fes_dreamcast_hps_boot (
    input  logic clk, reset,
    input  logic [5:0] address,
    input  logic read, write,
    input  logic [3:0] mask,
    input  logic [31:0] wdata,
    output logic selected, owner,
    output logic rvalid, wvalid,
    output logic [31:0] rdata,
    output logic [31:0] loader_address, loader_wdata,
    output logic loader_read, loader_write,
    input  logic loader_wait, loader_valid,
    input  logic [31:0] loader_rdata,
    input  logic loader_busy
);
    localparam logic [31:0] ID = 32'h44434231, CLAIM = 32'h434c414d;
    typedef enum logic [1:0] {IDLE, READ, READ_DATA, WRITE} state_t;
    state_t state;
    logic [31:0] cursor;
    wire address_ok = cursor[1:0] == 0 &&
                      ((cursor >= 32'h00800000 && cursor < 32'h00a20000) ||
                       cursor == 4 || cursor == 8 || cursor == 24);
    assign selected = (read && (address == 6'h10 || address == 6'h18)) ||
                      (write && (address == 6'h34 || address == 6'h38));
    assign loader_read = state == READ;
    assign loader_write = state == WRITE;
    assign loader_address = cursor;

    always_ff @(posedge clk) begin
        rvalid <= 0;
        wvalid <= 0;
        if (reset) begin
            state <= IDLE;
            owner <= 0;
            cursor <= 0;
            loader_wdata <= 0;
            rdata <= 0;
        end else begin
            case (state)
                IDLE: if (selected) begin
                    if (read && address == 6'h10) begin
                        rvalid <= 1;
                        rdata <= ID | (owner ? 32'h80000000 : 32'b0);
                    end else if (write && address == 6'h34) begin
                        wvalid <= 1;
                        if (mask == 4'hf && wdata == CLAIM && !loader_busy)
                            owner <= 1;
                        else if (mask == 4'hf && owner)
                            cursor <= wdata;
                    end else if (read) begin
                        if (owner && address_ok && cursor != 8)
                            state <= READ;
                        else begin
                            rvalid <= 1;
                            rdata <= '1;
                        end
                    end else if (owner && mask == 4'hf && address_ok &&
                                 (cursor == 8 || cursor >= 32'h00800000)) begin
                        loader_wdata <= wdata;
                        state <= WRITE;
                    end else
                        wvalid <= 1;
                end
                READ: if (!loader_wait)
                    state <= READ_DATA;
                READ_DATA: if (loader_valid) begin
                    rdata <= loader_rdata;
                    if (cursor >= 32'h00800000) cursor <= cursor + 32'd4;
                    rvalid <= 1;
                    state <= IDLE;
                end
                WRITE: if (!loader_wait) begin
                    if (cursor >= 32'h00800000) cursor <= cursor + 32'd4;
                    wvalid <= 1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
