// Holly Maple descriptor DMA. The board endpoint transports framed words;
// SH7091 channel 0 reads the command table and commits the response to RAM.
module fes_dreamcast_maple (
    input  logic        clk, reset, peripheral_tick, vblank,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic        complete, address_error, overrun, command_error,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    output logic [63:0] ddt_command,
    input  logic        device_valid, device_write, device_done,
    output logic        device_ready,
    input  logic [31:0] device_data,
    output logic [31:0] device_rdata,
    output logic        tx_valid, tx_last, cancel,
    input  logic        tx_ready,
    output logic [1:0]  port_number,
    output logic [2:0]  tx_operation,
    output logic [31:0] tx_data, system_control,
    input  logic        rx_valid, rx_last,
    output logic        rx_ready,
    input  logic [31:0] rx_data
);
    localparam logic [28:2] MDSTAR = 27'h017db01, MDTSEL = 27'h017db04, MDEN = 27'h017db05,
                            MDST = 27'h017db06, MSYS = 27'h017db20, MST = 27'h017db21, MSHTCL = 27'h017db22,
                            MDAPRO = 27'h017db23, MMSEL = 27'h017db3a, MTXDAD = 27'h017db3d,
                            MRXDAD = 27'h017db3e, MRXDBD = 27'h017db3f;
    typedef enum logic [3:0] {IDLE, MEMORY_CHECK, MEMORY_REQUEST, MEMORY_READ, MEMORY_WRITE,
                              WRITE_DRAIN, PORT_CONTROL, RESPONSE, NEXT_DESCRIPTOR} state_t;
    typedef enum logic [1:0] {DESCRIPTOR, DESTINATION, REQUEST_WORD, RESPONSE_WORD} access_t;
    state_t state;
    access_t access_kind;
    logic [28:5] table_base, response_base;
    logic [28:2] tx_address, rx_address, dma_address;
    logic [6:0] protection_first, protection_last;
    logic [8:0] tx_remaining, rx_count;
    logic [15:0] response_ticks;
    logic [31:0] response_word;
    logic enabled, hardware_trigger, trigger_pending, msb_first, last_descriptor, last_response;
    logic write_reg, stop_request, active, software_start, hardware_start, address_ok, receive_word, timeout;
    logic [2:0] descriptor_operation;

    function automatic logic [31:0] swap_bytes(input logic [31:0] data);
        return {data[7:0], data[15:8], data[23:16], data[31:24]};
    endfunction

    assign reg_selected = reg_address inside {MDSTAR, MDTSEL, MDEN, MDST, MSYS, MST, MSHTCL,
                                              MDAPRO, MMSEL, MTXDAD, MRXDAD, MRXDBD};
    assign write_reg = reg_valid && reg_wstrb == 4'hf;
    assign stop_request = write_reg && reg_address == MDEN && !reg_wdata[0];
    assign active = enabled && !stop_request;
    assign software_start = !hardware_trigger && write_reg && reg_address == MDST && reg_wdata[0];
    assign hardware_start = vblank && hardware_trigger && !trigger_pending;
    assign dma_address = access_kind == RESPONSE_WORD ? rx_address : tx_address;
    assign address_ok = dma_address[28:26] == 3 && dma_address[26:20] >= protection_first &&
                        dma_address[26:20] <= protection_last;
    assign ddt_valid = state == MEMORY_REQUEST && enabled;
    assign ddt_command = {3'd2, access_kind == RESPONSE_WORD, 2'b00, 2'b11, 8'd1,
                          16'b0, 3'b0, dma_address, 2'b0};
    assign receive_word = device_valid && device_write && device_ready;
    assign device_ready = state == MEMORY_WRITE ||
                          (state == MEMORY_READ && (access_kind != REQUEST_WORD || tx_ready || !active));
    assign device_rdata = response_word;
    assign descriptor_operation = device_data[10:8];
    assign tx_valid = active && (state == PORT_CONTROL ||
                      (state == MEMORY_READ && access_kind == REQUEST_WORD && device_valid && device_write));
    assign tx_last = state == PORT_CONTROL || tx_remaining == 1;
    assign tx_data = state == PORT_CONTROL ? 32'b0 : msb_first ? device_data : swap_bytes(device_data);
    assign rx_ready = state == RESPONSE && active;
    assign timeout = peripheral_tick && response_ticks == system_control[31:16];

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            MDSTAR: reg_rdata <= {3'b0, table_base, 5'b0};
            MDTSEL: reg_rdata <= {31'b0, hardware_trigger};
            MDEN: reg_rdata <= {31'b0, enabled};
            MDST: reg_rdata <= {31'b0, state != IDLE};
            MSYS: reg_rdata <= system_control;
            MMSEL: reg_rdata <= {31'b0, msb_first};
            MTXDAD: reg_rdata <= {3'b0, tx_address, 2'b0};
            MRXDAD: reg_rdata <= {3'b0, rx_address, 2'b0};
            MRXDBD: reg_rdata <= {3'b0, response_base, 5'b0};
            default: reg_rdata <= 0;
        endcase

        complete <= 0;
        address_error <= 0;
        overrun <= 0;
        command_error <= 0;
        cancel <= 0;
        if (reset) begin
            state <= IDLE;
            access_kind <= DESCRIPTOR;
            table_base <= 0;
            response_base <= 0;
            tx_address <= 0;
            rx_address <= 0;
            enabled <= 0;
            hardware_trigger <= 0;
            trigger_pending <= 0;
            system_control <= 32'h3a98_0000;
            msb_first <= 1;
            protection_first <= 7'h7f;
            protection_last <= 0;
            port_number <= 0;
            tx_operation <= 0;
        end else begin
            if (write_reg) case (reg_address)
                MDSTAR: if (state == IDLE) table_base <= reg_wdata[28:5];
                MDTSEL: begin
                    hardware_trigger <= reg_wdata[0];
                    if (!reg_wdata[0])
                        trigger_pending <= 0;
                end
                MDEN: begin
                    enabled <= reg_wdata[0];
                    if (stop_request && state != IDLE)
                        cancel <= 1;
                end
                MSYS: if (state == IDLE) system_control <= reg_wdata & 32'hffff_130f;
                MSHTCL: if (reg_wdata[0]) trigger_pending <= 0;
                MDAPRO: if (state == IDLE && reg_wdata[31:16] == 16'h6155)
                    {protection_first, protection_last} <= {reg_wdata[14:8], reg_wdata[6:0]};
                MMSEL: if (state == IDLE) msb_first <= reg_wdata[0];
                default: ;
            endcase

            case (state)
                IDLE: if (active && (software_start || hardware_start)) begin
                    tx_address <= {table_base, 3'b0};
                    access_kind <= DESCRIPTOR;
                    if (hardware_start && system_control[12])
                        trigger_pending <= 1;
                    state <= MEMORY_CHECK;
                end
                // Check the selected word before exposing its DMA request.
                MEMORY_CHECK: if (!active)
                    state <= IDLE;
                else if (!address_ok) begin
                    address_error <= access_kind != RESPONSE_WORD || rx_count == 1;
                    overrun <= access_kind == RESPONSE_WORD && rx_count != 1;
                    cancel <= 1;
                    state <= IDLE;
                end else
                    state <= MEMORY_REQUEST;
                MEMORY_REQUEST: if (ddt_valid && ddt_ready)
                    state <= access_kind == RESPONSE_WORD ? MEMORY_WRITE : MEMORY_READ;
                else if (!active)
                    state <= IDLE;
                MEMORY_READ: if (receive_word) begin
                    tx_address <= tx_address + 27'd1;
                    if (!active)
                        state <= IDLE;
                    else case (access_kind)
                        DESCRIPTOR: begin
                            last_descriptor <= device_data[31];
                            port_number <= device_data[17:16];
                            tx_operation <= descriptor_operation;
                            tx_remaining <= {1'b0, device_data[7:0]} + 9'd1;
                            case (descriptor_operation)
                                0: begin
                                    access_kind <= DESTINATION;
                                    state <= MEMORY_CHECK;
                                end
                                2, 3, 4: state <= PORT_CONTROL;
                                7: state <= NEXT_DESCRIPTOR;
                                default: begin
                                    command_error <= 1;
                                    state <= IDLE;
                                end
                            endcase
                        end
                        DESTINATION: begin
                            response_base <= device_data[28:5];
                            rx_address <= {device_data[28:5], 3'b0};
                            access_kind <= REQUEST_WORD;
                            state <= MEMORY_CHECK;
                        end
                        REQUEST_WORD: begin
                            tx_remaining <= tx_remaining - 9'd1;
                            if (tx_remaining == 1) begin
                                rx_count <= 0;
                                response_ticks <= 0;
                                state <= RESPONSE;
                            end else
                                state <= MEMORY_CHECK;
                        end
                        default: state <= IDLE;
                    endcase
                end
                PORT_CONTROL: if (!active)
                    state <= IDLE;
                else if (tx_ready)
                    state <= NEXT_DESCRIPTOR;
                RESPONSE: if (!active)
                    state <= IDLE;
                else if (rx_valid) begin
                    if (rx_count == 256) begin
                        overrun <= 1;
                        cancel <= 1;
                        state <= IDLE;
                    end else begin
                        response_word <= msb_first ? rx_data : swap_bytes(rx_data);
                        rx_count <= rx_count + 9'd1;
                        last_response <= rx_last;
                        response_ticks <= 0;
                        access_kind <= RESPONSE_WORD;
                        state <= MEMORY_CHECK;
                    end
                end else if (timeout) begin
                    response_word <= rx_count == 0 ? 32'hffff_ffff : 32'hffff_ff00;
                    rx_address <= {response_base, 3'b0};
                    rx_count <= 1;
                    last_response <= 1;
                    access_kind <= RESPONSE_WORD;
                    cancel <= 1;
                    state <= MEMORY_CHECK;
                end else if (peripheral_tick)
                    response_ticks <= response_ticks + 16'd1;
                MEMORY_WRITE: if (device_valid && !device_write)
                    state <= WRITE_DRAIN;
                WRITE_DRAIN: if (device_done) begin
                    rx_address <= rx_address + 27'd1;
                    state <= !active ? IDLE : last_response ? NEXT_DESCRIPTOR : RESPONSE;
                end
                NEXT_DESCRIPTOR: if (!active)
                    state <= IDLE;
                else if (last_descriptor) begin
                    complete <= 1;
                    state <= IDLE;
                end else begin
                    access_kind <= DESCRIPTOR;
                    state <= MEMORY_CHECK;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
