// SPDX-License-Identifier: MIT

// One byte or word operand at a time. Segment selection and limit checks
// belong to the caller. An odd word uses the upper lane at A and the lower
// lane at A+1. Prepare the second Ts while completing the first Tc.
module fes_286_data (
    input  wire        clk, reset, enable,
    input  wire        start, write, word_access,
    input  wire [23:0] linear,
    input  wire [15:0] store_data,
    // ENTER and string I/O can change both direction and alignment.
    input  wire        chain, next_write,
    input  wire [23:0] next_linear,
    input  wire [15:0] next_store_data,
    output wire        busy, done, split,
    output wire [15:0] load_data,
    output wire        request, req_write,
    output wire [23:0] req_address,
    output wire [1:0]  req_lanes,
    output wire [15:0] req_wdata,
    input  wire        admitted, cycle_done,
    input  wire [15:0] bus_rdata
);
    logic active, waiting, second, operand_write, operand_word;
    logic [23:0] operand_address;
    logic [15:0] operand_data;
    logic [7:0] low_byte;
    wire finish = active && waiting && cycle_done;
    assign split = finish && operand_word && operand_address[0] && !second;
    // The following word can enter Ts as the preceding word completes
    // Tc. Latch it even when HOLD prevents immediate admission.
    wire following = done && chain;
    wire upper_half = (second && !following) || split;
    wire selected_odd = (following ? next_linear[0] : operand_address[0]) && !upper_half;
    wire [15:0] store = following ? next_store_data : operand_data;

    assign busy = active;
    assign done = finish && !split;
    assign request = active && (!waiting || split || following);
    assign req_write = following ? next_write : operand_write;
    assign req_address = following ? next_linear : operand_address + 24'(upper_half);
    assign req_lanes = selected_odd ? 2'b10 :
                       (operand_word && !upper_half) ? 2'b11 : 2'b01;
    assign req_wdata = upper_half ? {8'd0, store[15:8]} :
                       selected_odd ? {store[7:0], 8'd0} :
                       operand_word ? store : {8'd0, store[7:0]};
    assign load_data = second ? {bus_rdata[7:0], low_byte} :
                       operand_word ? bus_rdata :
                       {8'd0, operand_address[0] ? bus_rdata[15:8] : bus_rdata[7:0]};

    always_ff @(posedge clk) begin
        if (reset) begin
            active <= 0;
            waiting <= 0;
            second <= 0;
            operand_write <= 0;
            operand_word <= 0;
            operand_address <= 0;
            operand_data <= 0;
            low_byte <= 0;
        end else if (enable && start && !active) begin
            active <= 1;
            waiting <= 0;
            second <= 0;
            operand_write <= write;
            operand_word <= word_access;
            operand_address <= linear;
            operand_data <= store_data;
        end else if (enable && active) begin
            if (admitted) waiting <= 1;
            if (split) begin
                second <= 1;
                low_byte <= bus_rdata[15:8];
                waiting <= admitted;
            end else if (done) begin
                active <= chain;
                waiting <= chain && admitted;
                second <= 0;
                if (chain) begin
                    operand_write <= next_write;
                    operand_address <= next_linear;
                    operand_data <= next_store_data;
                end
            end
        end
    end
endmodule
