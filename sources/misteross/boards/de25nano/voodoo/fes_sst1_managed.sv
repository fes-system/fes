// A single-shot replay has two users of the same LPDDR4 AXI port. The
// player owns it through the last response and retrace. Only then can the
// display read the published surface. A hold drains both before restarting.
module fes_sst1_managed #(
    parameter logic [6:0] WINDOW = 0
) (
    input  logic clk, reset, hold, calibrated, controller_ready,
    input  logic [1:0] media_state, write_enable,
    input  logic [15:0] write_addr, write_data,
    input  logic pixel_clk, pixel_reset_n, pixel_hs, pixel_vs,
    output logic de,
    output logic [23:0] rgb,
    output logic underflow, done, failed,
    output logic [31:0] status,
    output logic [23:0] fault_addr,
    output logic line_we,
    output logic [8:0] line_y,
    output logic [6:0] line_beat,
    output logic [127:0] line_data,
    output logic frame_done,
    output logic [29:0] awaddr, araddr,
    output logic [7:0] awlen, arlen,
    output logic awvalid, wvalid, wlast, arvalid, rready, bready,
    output logic [255:0] wdata,
    output logic [31:0] wstrb,
    input  logic awready, wready, arready, rvalid, rlast, bvalid,
    input  logic [1:0] bresp, rresp,
    input  logic [255:0] rdata
);
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    logic [1:0] calibrated_sync = 0;
    logic stopping, ready, port_lost;
    logic drained, scan_idle, fault, mem_fault, scan_fault, invalid;
    wire halted = hold || stopping;
    wire card_reset = reset || (halted && drained && scan_idle);
    always_ff @(posedge clk) begin
        calibrated_sync <= {calibrated_sync[0],calibrated};
        if (reset) begin
            stopping <= 1;
            ready <= 0;
            port_lost <= 0;
        end else begin
            if (hold) stopping <= 1;
            else if (drained && scan_idle) stopping <= 0;
            ready <= calibrated_sync[1] && controller_ready;
            if (ready && (!calibrated_sync[1] || !controller_ready)) port_lost <= 1;
        end
    end

    logic fetch, host_valid, host_ready, complete, vblank;
    logic [12:0] index;
    logic [13:0] length;
    logic [23:0] host_addr;
    logic [31:0] host_data;
    assign failed = port_lost || scan_fault || mem_fault || fault || (!halted && invalid);
    assign done = !halted && complete;
    fes_sst1_cartridge cartridge (
        .clk, .reset, .media_state, .write_enable, .write_addr, .write_data, .fetch, .index,
        .length, .invalid, .addr(host_addr), .data(host_data)
    );
    fes_sst1_sequencer player (
        .clk, .reset(card_reset || halted), .length, .busy(status[9] || !drained), .failed,
        .fetch, .index, .host_valid, .host_ready, .done(complete)
    );

    logic card_arvalid, card_rready, scan_arvalid, scan_rready;
    logic [29:0] card_araddr, scan_araddr;
    logic [7:0] card_arlen;
    wire reading = done || !scan_idle;
    assign arvalid = reading ? scan_arvalid : card_arvalid;
    assign araddr = reading ? scan_araddr : card_araddr;
    assign arlen = reading ? 8'd7 : card_arlen;
    assign rready = reading ? scan_rready : card_rready;

    fes_sst1_de25 #(.WINDOW(WINDOW)) card (
        .clk, .reset(card_reset), .memory_ready(ready && !halted && !port_lost), .vblank,
        .host_valid, .host_ready, .host_addr, .host_data,
        .status, .fault, .mem_fault, .drained, .fault_addr,
        .awaddr, .awlen, .awvalid, .wvalid, .wlast, .bready, .wdata, .wstrb,
        .awready, .wready, .bvalid, .bresp,
        .araddr(card_araddr), .arlen(card_arlen), .arvalid(card_arvalid), .rready(card_rready),
        .arready(!reading && arready), .rvalid(!reading && rvalid), .rlast, .rresp, .rdata
    );
    fes_sst1_scanout #(.WINDOW(WINDOW)) display (
        .clk, .reset, .enable(done), .front(status[10]), .failed,
        .pixel_clk, .pixel_reset_n, .pixel_hs, .pixel_vs, .vblank, .de, .rgb, .underflow,
        .idle(scan_idle), .fault(scan_fault),
        .arvalid(scan_arvalid), .araddr(scan_araddr), .arready(reading && arready),
        .rvalid(reading && rvalid), .rlast, .rresp, .rready(scan_rready), .rdata,
        .line_we, .line_y, .line_beat, .line_data, .frame_done
    );
endmodule
