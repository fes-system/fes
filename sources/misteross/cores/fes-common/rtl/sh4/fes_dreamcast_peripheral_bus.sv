// Programmed accesses and DMA units share a peripheral endpoint.
// A programmed access occupies one beat and a DMA grant lasts one unit.
module fes_dreamcast_peripheral_bus (
    input  logic        clk, reset,
    input  logic        mem_valid, mem_selected,
    input  logic [28:2] mem_address,
    input  logic [3:0]  mem_rmask, mem_wstrb,
    input  logic [31:0] mem_wdata,
    output logic        mem_ready, mem_rvalid,
    output logic [31:0] mem_rdata,
    output logic [4:0]  pio_timeout,
    input  logic        dma_valid, dma_write, dma_last,
    input  logic [1:0]  dma_channel,
    input  logic [28:0] dma_address,
    input  logic [31:0] dma_wdata,
    output logic        dma_ready,
    output logic [4:0]  dma_timeout,
    output logic        port_valid, port_write, port_pio, port_last,
    output logic [1:0]  port_channel,
    output logic [28:0] port_address,
    output logic [3:0]  port_mask,
    output logic [31:0] port_wdata,
    input  logic        port_ready, port_retire_pending, port_retired,
    input  logic [31:0] port_rdata,
    input  logic [4:0]  port_timeout
);
    typedef enum logic [1:0] {IDLE, PIO, DMA} owner_t;
    owner_t owner;
    logic pending, pio_write, endpoint_done, endpoint_error, dma_draining;
    logic [28:2] pio_address;
    logic [3:0] pio_mask;
    logic [31:0] pio_data;

    assign mem_ready = port_pio && endpoint_done;
    assign endpoint_error = |port_timeout;
    assign endpoint_done = port_valid && (port_ready || endpoint_error);

    assign port_pio = owner == PIO;
    assign port_valid = !reset && (port_pio ? pending : owner == DMA && dma_valid && !dma_draining);
    assign port_last = port_pio || dma_last;
    assign port_write = port_pio ? pio_write : dma_write;
    assign port_channel = port_pio ? 2'd0 : dma_channel;
    assign port_address = port_pio ? {pio_address, 2'b0} : dma_address;
    assign port_mask = port_pio ? pio_mask : 4'hf;
    assign port_wdata = port_pio ? pio_data : dma_wdata;
    assign dma_ready = !reset && owner == DMA && port_ready && !dma_draining;
    assign dma_timeout = !reset && owner == DMA ? port_timeout : 5'b0;

    always_ff @(posedge clk) begin
        mem_rvalid <= 0;
        pio_timeout <= 0;
        if (reset) begin
            owner <= IDLE;
            pending <= 0;
            dma_draining <= 0;
        end else begin
            if (mem_valid && mem_selected && !pending) begin
                pending <= 1;
                pio_address <= mem_address;
                pio_write <= mem_wstrb != 0;
                pio_mask <= mem_wstrb != 0 ? mem_wstrb : mem_rmask;
                pio_data <= mem_wdata;
            end

            case (owner)
                IDLE: if (pending)
                    owner <= PIO;
                else if (dma_valid)
                    owner <= DMA;
                PIO: if (endpoint_done) begin
                    pio_timeout <= port_timeout;
                    mem_rvalid <= !pio_write;
                    mem_rdata <= endpoint_error ? 32'hffff_ffff : port_rdata;
                    pending <= 0;
                    owner <= dma_valid ? DMA : IDLE;
                end
                DMA: begin
                    if(dma_draining)begin
                        if(port_retired || endpoint_error)begin
                            dma_draining<=0;owner<=pending ? PIO : IDLE;
                        end
                    end else if(endpoint_done && (dma_last || endpoint_error))begin
                        if(!endpoint_error && port_retire_pending)dma_draining<=1;
                        else owner<=pending ? PIO : IDLE;
                    end
                end
                default: owner <= IDLE;
            endcase
        end
    end
endmodule
