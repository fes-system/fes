// Palette and VRAM DMA through Holly's root-bus interface. The PVR backend
// handles the actual memory layout and sees one aligned word per handshake.
module fes_dreamcast_pvr_dma (
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic        interrupt_trigger,
    output logic        complete, illegal_address, overrun,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    output logic [63:0] ddt_command,
    input  logic        device_valid, device_write, device_done,
    output logic        device_ready,
    input  logic [31:0] device_data,
    output logic [31:0] device_rdata,
    output logic        pvr_mem_valid, pvr_mem_write, pvr_mem_last,
    output logic [28:0] pvr_mem_address,
    output logic [31:0] pvr_mem_wdata,
    input  logic        pvr_mem_ready,
    input  logic [31:0] pvr_mem_rdata
);
    localparam logic [28:8] REGISTER_BANK = 21'h005f7c;
    localparam logic [5:0] PDSTAP = 0, PDSTAR = 1, PDLEN = 2, PDDIR = 3,
                           PDTSEL = 4, PDEN = 5, PDST = 6, PDAPRO = 32,
                           PDSTAPD = 60, PDSTARD = 61, PDLEND = 62;
    typedef enum logic [1:0] {IDLE, CHECK, REQUEST, TRANSFER} state_t;
    state_t state;
    logic [23:0] pvr_start, root_start, pvr_current, root_current;
    logic [18:0] length, remaining, transferred;
    logic [2:0] beat;
    logic enabled, direction, trigger_select, trigger_seen, read_pvr, busy;
    logic [6:0] protection_first, protection_last, active_first, active_last;
    logic [5:0] register_word, write_word;
    logic [31:0] write_data;
    logic bank_selected, write_pending, start_request, stop_request, cancelled, accepted, address_valid;

    function automatic logic pvr_address_valid(input logic [2:0] area, input logic [12:0] aperture);
        return area == 3'd1 || (area == 0 && aperture == 13'h05f9);
    endfunction

    assign bank_selected = reg_address[28:8] == REGISTER_BANK;
    assign register_word = reg_address[7:2];
    assign reg_selected = bank_selected && register_word inside {PDSTAP, PDSTAR, PDLEN, PDDIR, PDTSEL,
                                                                 PDEN, PDST, PDAPRO, PDSTAPD, PDSTARD, PDLEND};

    assign busy = state != IDLE;
    assign stop_request = write_pending && write_word == PDEN && !write_data[0];
    assign cancelled = !enabled || stop_request;
    assign start_request = enabled && !stop_request &&
                           (trigger_select ? interrupt_trigger && !trigger_seen :
                            write_pending && write_word == PDST && write_data[0]);
    assign address_valid = pvr_address_valid(pvr_current[23:21], pvr_current[19:7]) && root_current[23:21] == 3'd3 &&
                           root_current[21:15] >= active_first && root_current[21:15] <= active_last;
    assign ddt_valid = state == REQUEST && enabled;
    assign accepted = ddt_valid && ddt_ready;
    assign ddt_command = {3'd4, read_pvr, 2'b00, 2'b11, 8'd1, 16'b0, 3'b0, root_current, 5'b0};

    assign pvr_mem_valid = state == TRANSFER && device_valid;
    assign pvr_mem_write = device_write;
    assign pvr_mem_last = beat == 7;
    assign pvr_mem_address = {pvr_current, beat, 2'b00};
    assign pvr_mem_wdata = device_data;
    assign device_ready = pvr_mem_ready;
    assign device_rdata = pvr_mem_rdata;

    // Separate the shared bus address from the state and command inputs.
    always_ff @(posedge clk) begin
        write_pending <= !reset && reg_valid && bank_selected && reg_wstrb == 4'hf;
        if (reg_valid && reg_wstrb == 4'hf) begin
            write_word <= register_word;
            write_data <= reg_wdata;
        end
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (register_word)
            PDSTAP: reg_rdata <= {3'b0, pvr_start, 5'b0};
            PDSTAR: reg_rdata <= {3'b0, root_start, 5'b0};
            PDLEN: reg_rdata <= {8'b0, length, 5'b0};
            PDDIR: reg_rdata <= {31'b0, direction};
            PDTSEL: reg_rdata <= {31'b0, trigger_select};
            PDEN: reg_rdata <= {31'b0, enabled};
            PDST: reg_rdata <= {31'b0, busy};
            PDSTAPD: reg_rdata <= {3'b0, pvr_current, 5'b0};
            PDSTARD: reg_rdata <= {3'b0, root_current, 5'b0};
            PDLEND: reg_rdata <= {8'b0, transferred, 5'b0};
            default: reg_rdata <= 0;
        endcase
    end

    always_ff @(posedge clk) begin
        complete <= 0;
        illegal_address <= 0;
        overrun <= 0;
        if (reset) begin
            state <= IDLE;
            pvr_start <= 0;
            root_start <= 0;
            pvr_current <= 0;
            root_current <= 0;
            length <= 0;
            transferred <= 0;
            enabled <= 0;
            direction <= 0;
            read_pvr <= 0;
            trigger_select <= 0;
            trigger_seen <= 0;
            protection_first <= 7'h7f;
            protection_last <= 0;
            beat <= 0;
        end else begin
            trigger_seen <= interrupt_trigger && enabled && trigger_select;
            if (write_pending) case (write_word)
                PDSTAP: begin
                    pvr_start <= write_data[28:5];
                    if (!busy && !pvr_address_valid(write_data[28:26], write_data[24:12]))
                        illegal_address <= 1;
                end
                PDSTAR: begin
                    root_start <= write_data[28:5];
                    if (!busy && write_data[28:26] != 3'd3)
                        illegal_address <= 1;
                end
                PDLEN: length <= write_data[23:5];
                PDDIR: direction <= write_data[0];
                PDTSEL: trigger_select <= write_data[0];
                PDEN: enabled <= write_data[0];
                PDAPRO: if (write_data[31:16] == 16'h6702)
                    {protection_first, protection_last} <= {write_data[14:8], write_data[6:0]};
                default: ;
            endcase

            case (state)
                IDLE: if (start_request) begin
                    pvr_current <= pvr_start;
                    root_current <= root_start;
                    remaining <= length;
                    transferred <= 0;
                    read_pvr <= direction;
                    {active_first, active_last} <= {protection_first, protection_last};
                    state <= CHECK;
                end
                CHECK: if (cancelled)
                    state <= IDLE;
                else if (!address_valid) begin
                    illegal_address <= transferred == 0;
                    overrun <= transferred != 0;
                    state <= IDLE;
                end else if (remaining == 0) begin
                    complete <= 1;
                    state <= IDLE;
                end else
                    state <= REQUEST;
                REQUEST: if (accepted)
                    state <= TRANSFER;
                else if (cancelled)
                    state <= IDLE;
                TRANSFER: if (device_done) begin
                    // Start every unit at beat zero. Retire the index with
                    // the unit so it no longer depends on the next grant.
                    beat <= 0;
                    pvr_current <= pvr_current + 24'd1;
                    root_current <= root_current + 24'd1;
                    remaining <= remaining - 19'd1;
                    transferred <= transferred + 19'd1;
                    if (cancelled)
                        state <= IDLE;
                    else if (remaining == 1) begin
                        complete <= 1;
                        state <= IDLE;
                    end else
                        state <= CHECK;
                end else if (pvr_mem_valid && pvr_mem_ready)
                    beat <= beat + 3'd1;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
