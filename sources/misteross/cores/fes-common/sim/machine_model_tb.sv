// SPDX-License-Identifier: GPL-2.0-or-later
// fes_machine_model in a core with four models and two memory sizes: the
// golden exchanges replay it with every value allowed, so only this bench
// sees a core refuse a value above its own last one.
`include "fes_computer.vh"
module machine_model_tb;
    reg clk = 1'b0;
    always #5 clk = ~clk;
    reg exec_reset = 1'b1, request = 1'b0;
    reg [6:0] opcode = 7'd0;
    reg [7:0] index = 8'd0;
    reg [15:0] argument = 16'd0;
    wire response_valid, response_error;
    wire [15:0] response_data;
    wire [3:0] model, memory;
    fes_machine_model #(.MODEL_MAX(4'd3), .MEMORY_MAX(4'd1)) dut (
        .clk(clk), .exec_reset(exec_reset), .execution_accepted(1'b0), .request(request),
        .opcode(opcode), .index(index), .argument(argument), .response_valid(response_valid),
        .response_error(response_error), .response_data(response_data), .model(model), .memory(memory)
    );

    task send(input [6:0] op, input [7:0] at, input [15:0] value, input error, input [15:0] data);
        integer waited;
        begin
            @(negedge clk);
            opcode = op; index = at; argument = value; request = 1'b1;
            waited = 0;
            while (!response_valid) begin
                @(negedge clk);
                waited = waited + 1;
                if (waited > 8) $fatal(1, "opcode %0d index %0d: no reply", op, at);
            end
            if (response_error !== error || response_data !== data)
                $fatal(1, "opcode %0d index %0d argument %0d: error %b data %0d", op, at, value,
                       response_error, response_data);
            request = 1'b0;
            @(negedge clk);
        end
    endtask

    task store(input [15:0] new_model, input [15:0] new_memory, input accepted);
        begin
            send(7'(`FES_COMPUTER_OPCODE_DATA_CONTROL), 8'd0, 16'(`FES_COMPUTER_DATA_BEGIN), 1'b0, 16'd0);
            send(7'(`FES_COMPUTER_OPCODE_DATA_WRITE), 8'd0, new_model, 1'b0, 16'd0);
            send(7'(`FES_COMPUTER_OPCODE_DATA_WRITE), 8'd1, new_memory, 1'b0, 16'd0);
            send(7'(`FES_COMPUTER_OPCODE_DATA_WRITE), 8'd2, 16'd0, 1'b0, 16'd0);
            send(7'(`FES_COMPUTER_OPCODE_DATA_WRITE), 8'd3, 16'd0, 1'b0, 16'd0);
            send(7'(`FES_COMPUTER_OPCODE_DATA_CONTROL), 8'd0, 16'(`FES_COMPUTER_DATA_COMMIT), !accepted,
                 accepted ? 16'd0 : 16'(`FES_COMPUTER_ERROR_INVALID_ARGUMENT));
        end
    endtask

    task expect_live(input [3:0] want_model, input [3:0] want_memory);
        if (model !== want_model || memory !== want_memory)
            $fatal(1, "model %0d memory %0d, want %0d %0d", model, memory, want_model, want_memory);
    endtask

    initial begin
        expect_live(4'd0, 4'd0);
        store(16'd3, 16'd1, 1'b1);
        expect_live(4'd3, 4'd1);
        store(16'd4, 16'd0, 1'b0);     // no fifth model
        store(16'd0, 16'd2, 1'b0);     // no third memory size
        store(16'd16, 16'd0, 1'b0);    // must not wrap to model 0
        store(16'd0, 16'h0100, 1'b0);
        expect_live(4'd3, 4'd1);
        store(16'd1, 16'd0, 1'b1);
        expect_live(4'd1, 4'd0);
        // Running, nothing can be staged, so the machine never changes under the guest.
        exec_reset = 1'b0;
        send(7'(`FES_COMPUTER_OPCODE_DATA_CONTROL), 8'd0, 16'(`FES_COMPUTER_DATA_BEGIN), 1'b1,
             16'(`FES_COMPUTER_ERROR_INVALID_STATE));
        expect_live(4'd1, 4'd0);
        $display("PASS machine_model_tb");
        $finish;
    end
endmodule
