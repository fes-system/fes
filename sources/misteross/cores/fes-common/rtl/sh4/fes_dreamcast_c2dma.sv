// Holly channel-2 DMA registers and the SH7091-to-PVR data path.
module fes_dreamcast_c2dma (
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    input  logic        device_valid, device_last,
    output logic        device_ready,
    input  logic [31:0] device_wdata,
    output logic        busy, may_stage,
    output logic        pvr_valid, pvr_last, pvr_lmmode,
    input  logic        pvr_ready,
    output logic [28:0] pvr_address,
    output logic [31:0] pvr_data,
    output logic        complete
`ifdef FES_DC_LEAN_TELEMETRY
    , output logic     trace_ta_launch, trace_ta_final_offer
`endif
);
    localparam logic [28:2] DESTINATION = 27'h017da00, LENGTH = 27'h017da01, START = 27'h017da02,
                            LMMODE0 = 27'h017da21, LMMODE1 = 27'h017da22;
    typedef enum logic [1:0] {IDLE, REQUEST, TRANSFER} state_t;
    state_t state;
    logic [25:5] destination;
    logic [24:5] remaining;
    logic [2:0] beat;
    logic [1:0] lmmode;
    logic stop_pending, write_reg, stop_request, unit_finished;
    logic [9:0] unused_reg_bits;

    assign unused_reg_bits = {reg_wdata[31:26], reg_wdata[4:1]};
    assign reg_selected = reg_address inside {DESTINATION, LENGTH, START, LMMODE0, LMMODE1};
    assign write_reg = reg_valid && reg_wstrb == 4'hf;
    assign stop_request = write_reg && reg_address == START && !reg_wdata[0];
    assign busy = state != IDLE;
    // A final or stopping unit must meet the real endpoint handshake.
    assign may_stage = state == TRANSFER && |remaining[24:6] &&
                       !stop_pending && !stop_request;
    assign ddt_valid = state == REQUEST;
    assign pvr_valid = state == TRANSFER && device_valid;
    assign pvr_last = device_last;
    assign pvr_data = device_wdata;
    assign pvr_address = {3'b100, destination, beat, 2'b00};
    assign pvr_lmmode = lmmode[destination[25]];
    assign device_ready = state == TRANSFER && pvr_ready;
    assign unit_finished = pvr_valid && pvr_ready && device_last;
`ifdef FES_DC_LEAN_TELEMETRY
    // pvr_last identifies a 32-byte unit. remaining also identifies the
    // final unit of the DMA, and the offer does not depend on downstream ready.
    wire ta_destination = pvr_address[28:23] inside {6'h20, 6'h24};
    assign trace_ta_launch = state == IDLE && write_reg && reg_address == START &&
                             reg_wdata[0] && remaining != 0 && ta_destination;
    assign trace_ta_final_offer = pvr_valid && device_last && remaining == 1 && ta_destination;
`endif
    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            DESTINATION: reg_rdata <= {3'b0, 3'b100, destination, 5'b0};
            LENGTH: reg_rdata <= {7'b0, remaining, 5'b0};
            START: reg_rdata <= {31'b0, busy};
            LMMODE0: reg_rdata <= {31'b0, lmmode[0]};
            LMMODE1: reg_rdata <= {31'b0, lmmode[1]};
            default: reg_rdata <= 0;
        endcase

        complete <= 0;
        if (reset) begin
            state <= IDLE;
            destination <= 0;
            remaining <= 0;
            beat <= 0;
            lmmode <= 0;
            stop_pending <= 0;
        end else begin
            if (write_reg) case (reg_address)
                DESTINATION: if (!busy) destination <= reg_wdata[25:5];
                LENGTH: if (!busy) remaining <= reg_wdata[24:5];
                LMMODE0: if (!busy) lmmode[0] <= reg_wdata[0];
                LMMODE1: if (!busy) lmmode[1] <= reg_wdata[0];
                default: ;
            endcase

            case (state)
                IDLE: begin
                    stop_pending <= 0;
                    if (write_reg && reg_address == START && reg_wdata[0] && remaining != 0)
                        state <= REQUEST;
                end
                REQUEST: if (ddt_ready) begin
                    // The SH7091 owns an accepted unit even if a stop arrives
                    // in the same cycle. Drain that unit before releasing BUSY.
                    beat <= 0;
                    stop_pending <= stop_request;
                    state <= TRANSFER;
                end else if (stop_request)
                    state <= IDLE;
                TRANSFER: begin
                    if (stop_request)
                        stop_pending <= 1;
                    if (pvr_valid && pvr_ready)
                        beat <= beat + 3'd1;
                    if (unit_finished) begin
                        remaining <= remaining - 20'd1;
                        if (destination[24])
                            destination <= destination + 21'd1;
                        if (stop_pending || stop_request || remaining == 1)
                            state <= IDLE;
                        else
                            state <= REQUEST;
                        if (remaining == 1 && !stop_pending && !stop_request)
                            complete <= 1;
                    end
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
