// Holly's G1 registers and GD-ROM DMA. The disk endpoint exchanges words
// while SH7091 channel 0 moves each 32-byte unit on the root bus.
module fes_dreamcast_g1 #(
    parameter bit EXTERNAL_ROM = 1
) (
    input  logic        clk, reset,
    input  logic        reg_valid, rom_read_accepted,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic        complete, illegal_address, overrun, rom_access_error,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    output logic [63:0] ddt_command,
    input  logic        device_valid, device_write, device_done,
    output logic        device_ready,
    input  logic [31:0] device_data,
    output logic [31:0] device_rdata,
    output logic        dma_active, dma_read,
    input  logic        dmarq, rx_valid, tx_ready, drive_abort, dbreq_mask,
    output logic        rx_ready, tx_valid,
    input  logic [31:0] rx_data,
    output logic [31:0] tx_data,
    output logic [3:0]  config_write,
    output logic [5:0]  config_word,
    output logic [31:0] config_data
);
    localparam logic [28:2] BASE = 27'h017dd00;
    localparam logic [5:0] GDSTAR = 1, GDLEN = 2, GDDIR = 3, GDEN = 5, GDST = 6,
                           G1RRC = 32, G1RWC = 33, G1FRC = 34, G1FWC = 35, G1CRC = 36, G1CWC = 37,
                           G1GDRC = 40, G1GDWC = 41, G1SYSM = 44, G1CRDYC = 45, GDAPRO = 46,
                           G1RESET = 57, G1ROMSTATUS = 59, GDSTARD = 61, GDLEND = 62;
    typedef enum logic [1:0] {IDLE, REQUEST, BUFFERED, TRANSFER} state_t;
    state_t state;
    logic [23:0] start_address, current_address;
    logic [19:0] length, active_length, transferred, next_transferred;
    logic [6:0] protection_first, protection_last, active_first, active_last;
    logic [5:0] reg_word;
    logic register_bank, config_selected, rom_blocked, write_long, stop_request;
    logic enabled, direction, address_valid, start_address_valid;

    // A drive word can take hundreds of cycles. Fill all eight slots
    // before SH7091 enters DEVICE_READ. No unit can read a stale slot.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] read_unit [0:7];
    logic [2:0] beat;
    logic partial_unit, read_sent, stop_pending, abort_read;

    function automatic logic allowed_address(input logic [28:20] address,
                                             input logic [6:0] first, last);
        case (address[28:26])
            0: return address[25:20] == 6'h08 || address[25:20] == 6'h09; // AICA wave RAM
            1: return 1;                                            // Texture memory
            3: return address[26:20] >= first && address[26:20] <= last;
            default: return 0;
        endcase
    endfunction

    assign reg_word = reg_address[7:2];
    assign register_bank = reg_address[28:8] == BASE[28:8];
    assign config_selected = register_bank && reg_word inside {G1RRC, G1RWC, G1FRC, G1FWC, G1CRC, G1CWC,
                                                                G1GDRC, G1GDWC, G1CRDYC, G1RESET};
    assign rom_blocked = EXTERNAL_ROM && dma_active &&
                         (reg_address[28:21] == 0 || reg_address[28:17] == 12'h010);
    assign reg_selected = rom_blocked || config_selected ||
                          (register_bank && reg_word inside {GDSTAR, GDLEN, GDDIR, GDEN, GDST,
                                                            G1SYSM, GDAPRO, G1ROMSTATUS, GDSTARD, GDLEND});
    assign write_long = reg_valid && register_bank && reg_wstrb == 4'hf;
    assign stop_request = write_long && reg_word == GDEN && !reg_wdata[0];
    assign address_valid = allowed_address(current_address[23:15], active_first, active_last);
    assign start_address_valid = allowed_address(reg_wdata[28:20], protection_first, protection_last);
    assign dma_active = state != IDLE;
    // Commit one read unit at the first accepted word. A GDEN stop
    // drains that unit only. A drive abort can discard a partial unit,
    // but cannot retract a complete one from the DMA engine.
    assign abort_read = drive_abort && dma_read;
    assign partial_unit = beat != 0;
    assign rx_ready = !reset && state == REQUEST && dma_read && address_valid && !drive_abort &&
                      (partial_unit || (enabled && !stop_request && !dbreq_mask && dmarq));
    assign ddt_valid = state == BUFFERED ||
                       (state == REQUEST && !dma_read && enabled && !stop_request && address_valid && dmarq);
    assign ddt_command = {3'd4, dma_read, 2'b00, 2'b11, 8'd1, 16'b0, 3'b0, current_address, 5'b0};
    assign next_transferred = transferred + 20'd1;

    always_ff @(posedge clk)
        if (rx_valid && rx_ready)
            read_unit[beat] <= rx_data;

    assign tx_valid = device_valid && device_write;
    assign device_ready = device_write ? tx_ready : state == TRANSFER && dma_read && !read_sent;
    assign device_rdata = read_unit[beat];
    assign tx_data = device_data;

    // The drive reactivation sequence streams the programmed BIOS extent
    // in ascending word order. Observe completed bus requests through stalls.
    logic [1:0] rom_status;
    logic [20:2] rom_next, rom_last;
    always_ff @(posedge clk) begin
        if (reset) begin
            rom_status <= 2'd2;
            rom_next <= '0;
            rom_last <= '0;
        end else if (write_long && reg_word == G1RESET) begin
            rom_status <= reg_wdata inside {32'h3ff, 32'h1f_ffff} ? 2'd0 : 2'd2;
            rom_next <= '0;
            rom_last <= reg_wdata[20:2];
        end else if (rom_status == 0 && rom_read_accepted && reg_address[20:2] == rom_next) begin
            rom_next <= rom_next + 1'b1;
            if (rom_next == rom_last)
                rom_status <= 2'd3;
        end
    end

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_word)
            GDSTAR: reg_rdata <= {3'b0, start_address, 5'b0};
            GDLEN: reg_rdata <= {7'b0, length, 5'b0};
            GDDIR: reg_rdata <= {31'b0, direction};
            GDEN: reg_rdata <= {31'b0, enabled};
            GDST: reg_rdata <= {31'b0, dma_active};
            G1SYSM: reg_rdata <= 1;
            G1ROMSTATUS: reg_rdata <= {30'b0, rom_status};
            GDSTARD: reg_rdata <= {3'b0, current_address, 5'b0};
            GDLEND: reg_rdata <= {7'b0, transferred, 5'b0};
            default: reg_rdata <= 0;
        endcase
        if (!register_bank)
            reg_rdata <= 0;

        config_write <= !reset && reg_valid && config_selected ? reg_wstrb : 4'b0;
        if (reg_valid && config_selected && reg_wstrb != 0) begin
            config_word <= reg_word;
            config_data <= reg_wdata;
        end

        complete <= 0;
        illegal_address <= 0;
        overrun <= 0;
        rom_access_error <= !reset && reg_valid && rom_blocked;
        if (reset) begin
            state <= IDLE;
            beat <= 0;
            read_sent <= 0;
            stop_pending <= 0;
            enabled <= 0;
            direction <= 0;
            dma_read <= 0;
            start_address <= 0;
            current_address <= 0;
            length <= 0;
            transferred <= 0;
            protection_first <= 7'h7f;
            protection_last <= 0;
        end else begin
            if (write_long) case (reg_word)
                GDSTAR: begin
                    start_address <= reg_wdata[28:5];
                    if (state == IDLE && !start_address_valid) begin
                        enabled <= 0;
                        illegal_address <= 1;
                    end
                end
                GDLEN: length <= reg_wdata[24:5];
                GDDIR: direction <= reg_wdata[0];
                GDEN: enabled <= reg_wdata[0];
                GDAPRO: if (reg_wdata[31:16] == 16'h8843)
                    {protection_first, protection_last} <= {reg_wdata[14:8], reg_wdata[6:0]};
                default: ;
            endcase

            case (state)
                IDLE: if (enabled && write_long && reg_word == GDST && reg_wdata[0]) begin
                    active_length <= length;
                    {active_first, active_last} <= {protection_first, protection_last};
                    current_address <= start_address;
                    transferred <= 0;
                    dma_read <= direction;
                    state <= REQUEST;
                end
                REQUEST: begin
                    if (abort_read || (!partial_unit && (!enabled || stop_request))) begin
                        state <= IDLE;
                        beat <= 0;
                        stop_pending <= 0;
                    end else if (!address_valid) begin
                        illegal_address <= transferred == 0;
                        overrun <= transferred != 0;
                        enabled <= 0;
                        state <= IDLE;
                    end else if (dma_read) begin
                        if (stop_request)
                            stop_pending <= 1;
                        if (rx_valid && rx_ready) begin
                            beat <= beat + 1'b1;
                            if (beat == 7)
                                state <= BUFFERED;
                        end
                    end else if (ddt_valid && ddt_ready)
                        state <= TRANSFER;
                end
                BUFFERED: begin
                    if (stop_request || abort_read)
                        stop_pending <= 1;
                    if (ddt_ready)
                        state <= TRANSFER;
                end
                TRANSFER: begin
                    // Writes retain the original enable check at retirement.
                    if (dma_read && (stop_request || drive_abort))
                        stop_pending <= 1;
                    if (device_valid && !device_write && device_ready) begin
                        beat <= beat + 1'b1;
                        if (beat == 7)
                            read_sent <= 1;
                    end
                    if (device_done) begin
                        read_sent <= 0;
                        stop_pending <= 0;
                        current_address <= current_address + 24'd1;
                        transferred <= next_transferred;
                        if (!enabled || stop_request || stop_pending || abort_read)
                            state <= IDLE;
                        else if (next_transferred == active_length) begin
                            complete <= 1;
                            state <= IDLE;
                        end else
                            state <= REQUEST;
                    end
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
