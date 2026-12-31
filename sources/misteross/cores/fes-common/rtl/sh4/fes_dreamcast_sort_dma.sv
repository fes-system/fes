// Holly walks the link table and asks SH7091 channel 0 to read each unit.
module fes_dreamcast_sort_dma (
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    output logic        busy, complete, parameter_error,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    output logic [63:0] ddt_command,
    input  logic        device_valid, device_last,
    output logic        device_ready,
    input  logic [31:0] device_data,
    output logic        pvr_valid, pvr_last,
    input  logic        pvr_ready,
    output logic [31:0] pvr_data
);
    localparam logic [28:2] TABLE = 27'h017da04, BASE = 27'h017da05, WIDTH = 27'h017da06,
                            SHIFT = 27'h017da07, START = 27'h017da08, DIVIDER = 27'h017da18;
    typedef enum logic [3:0] {IDLE, TABLE_REQ, TABLE_DATA, LINK, ADDRESS, HEADER_REQ, HEADER_DATA,
                              HEADER_CHECK, HEADER_OUT, BODY_REQ, BODY_DATA} state_t;
    state_t state;
    logic [28:5] table_base, link_base, packet_address;
    logic [28:1] table_address;
    logic [31:0] link, header [0:7];
    logic [27:0] table_count;
    logic [8:0] total_blocks;
    // Before the global header this counts control units. A global header
    // replaces the count with remaining body units, always in 0..255.
    logic [7:0] blocks;
    logic [2:0] beat;
    logic wide_link, scaled_link, write_reg, stop_request, stop_pending;
    logic global_parameter, control_parameter, header_error, emit_header, body_accept;
    logic [2:0] dtr_size;
    logic [28:0] read_address;
    logic [7:0] unused_write_bits;

    assign unused_write_bits = {reg_wdata[31:29], reg_wdata[4:0]};
    assign reg_selected = reg_address inside {TABLE, BASE, WIDTH, SHIFT, START, DIVIDER};
    assign write_reg = reg_valid && reg_wstrb == 4'hf;
    assign busy = state != IDLE;
    assign stop_request = write_reg && reg_address == START && !reg_wdata[0];
    assign ddt_valid = state inside {TABLE_REQ, HEADER_REQ, BODY_REQ};
    assign dtr_size = state == TABLE_REQ ? (wide_link ? 3'd2 : 3'd1) : 3'd4;
    assign read_address = state == TABLE_REQ ? {table_address, 1'b0} : {packet_address, 5'b0};
    assign ddt_command = {dtr_size, 1'b0, 2'b00, 2'b11, 8'd1, 16'b0, 3'b0, read_address};

    // Check the first global parameter before forwarding it. Control units
    // may precede that parameter and are included in its total block count.
    assign global_parameter = header[0][31:29] inside {3'd4, 3'd5};
    assign control_parameter = header[0][31:29] inside {3'd1, 3'd2};
    assign total_blocks = header[6][7:0] == 0 ? 9'd256 : {1'b0, header[6][7:0]};
    assign header_error = global_parameter ? total_blocks < 4 || total_blocks <= {1'b0,blocks} :
                          !control_parameter || (&blocks);
    assign emit_header = state == HEADER_OUT;
    assign pvr_valid = emit_header || (state == BODY_DATA && device_valid);
    assign pvr_data = emit_header ? header[beat] : device_data;
    assign pvr_last = emit_header ? beat == 7 : device_last;
    assign device_ready = state inside {TABLE_DATA, HEADER_DATA} || (state == BODY_DATA && pvr_ready);
    assign body_accept = state == BODY_DATA && device_valid && pvr_ready && device_last;

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            TABLE: reg_rdata <= {3'b0, table_base, 5'b0};
            BASE: reg_rdata <= {3'b0, link_base, 5'b0};
            WIDTH: reg_rdata <= {31'b0, wide_link};
            SHIFT: reg_rdata <= {31'b0, scaled_link};
            START: reg_rdata <= {31'b0, busy};
            DIVIDER: reg_rdata <= {4'b0, table_count};
            default: reg_rdata <= 0;
        endcase

        complete <= 0;
        parameter_error <= 0;
        if (reset) begin
            state <= IDLE;
            table_base <= 0;
            link_base <= 0;
            wide_link <= 0;
            scaled_link <= 0;
            table_count <= 0;
            stop_pending <= 0;
        end else begin
            if (write_reg && !busy) case (reg_address)
                TABLE: table_base <= reg_wdata[28:5];
                BASE: link_base <= reg_wdata[28:5];
                WIDTH: wide_link <= reg_wdata[0];
                SHIFT: scaled_link <= reg_wdata[0];
                default: ;
            endcase
            if (stop_request && busy)
                stop_pending <= 1;

            case (state)
                IDLE: if (write_reg && reg_address == START && reg_wdata[0]) begin
                    table_address <= {table_base, 4'b0};
                    table_count <= 0;
                    stop_pending <= 0;
                    state <= TABLE_REQ;
                end
                TABLE_REQ: if (ddt_ready)
                    state <= TABLE_DATA;
                else if (stop_pending || stop_request)
                    state <= IDLE;
                TABLE_DATA: if (device_valid && device_last) begin
                    link <= wide_link ? device_data : {16'b0, device_data[15:0]};
                    table_address <= table_address + (wide_link ? 28'd2 : 28'd1);
                    table_count <= table_count + 28'd1;
                    state <= LINK;
                end
                LINK: if (stop_pending || stop_request)
                    state <= IDLE;
                else if (link == 2) begin
                    complete <= 1;
                    table_base <= table_base + 24'd1;
                    state <= IDLE;
                end else if (link == 1)
                    state <= TABLE_REQ;
                else if ((scaled_link ? |link[31:22] : (|link[31:27] || |link[4:0]))) begin
                    parameter_error <= 1;
                    state <= IDLE;
                end else begin
                    // The decoded link is dead until the first global parameter.
                    // Keep the scaled offset in it for the ADDRESS adder.
                    link <= scaled_link ? {10'b0, link[21:0]} : {10'b0, link[26:5]};
                    blocks <= 0;
                    state <= ADDRESS;
                end
                ADDRESS: begin
                    packet_address <= link_base + link[23:0];
                    state <= stop_pending || stop_request ? IDLE : HEADER_REQ;
                end
                HEADER_REQ: begin
                    // Nothing consumes beat until the request is accepted.
                    // Keep the command arbiter off its synchronous clear.
                    beat <= 0;
                    if (ddt_ready)
                        state <= HEADER_DATA;
                    else if (stop_pending || stop_request)
                        state <= IDLE;
                end
                HEADER_DATA: if (device_valid) begin
                    header[beat] <= device_data;
                    beat <= beat + 3'd1;
                    if (device_last)
                        state <= HEADER_CHECK;
                end
                HEADER_CHECK: if (stop_pending || stop_request)
                    state <= IDLE;
                else if (header_error) begin
                    parameter_error <= 1;
                    state <= IDLE;
                end else begin
                    if (global_parameter) begin
                        link <= header[7];
                        blocks <= total_blocks[7:0] - blocks - 8'd1;
                    end
                    beat <= 0;
                    state <= HEADER_OUT;
                end
                HEADER_OUT: if (pvr_ready) begin
                    beat <= beat + 3'd1;
                    if (pvr_last) begin
                        packet_address <= packet_address + 24'd1;
                        if (!global_parameter) blocks <= blocks + 8'd1;
                        if (stop_pending || stop_request)
                            state <= IDLE;
                        else if (!global_parameter)
                            state <= HEADER_REQ;
                        else
                            state <= blocks == 0 ? LINK : BODY_REQ;
                    end
                end
                BODY_REQ: if (ddt_ready)
                    state <= BODY_DATA;
                else if (stop_pending || stop_request)
                    state <= IDLE;
                BODY_DATA: if (body_accept) begin
                    packet_address <= packet_address + 24'd1;
                    blocks <= blocks - 8'd1;
                    state <= stop_pending || stop_request ? IDLE : blocks == 1 ? LINK : BODY_REQ;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
