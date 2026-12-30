// SPDX-License-Identifier: GPL-2.0-or-later
// Private SST-1 Avalon endpoint, in machine_clk. One producer posts an
// address followed by its data. Only the data write publishes a record.
// Credits include the registered head. A full or invalid write fails
// closed instead of blocking the lightweight bridge behind a paused GPU.
module fes_sst1_stream (
    input logic clk, reset, hold, published, failed,
    input logic [31:0] status,
    input logic [4:0] address,
    input logic read, write,
    input logic [3:0] byteenable,
    input logic [31:0] writedata,
    output logic [31:0] readdata,
    output logic readdatavalid, writeresponsevalid, waitrequest,
    output logic [1:0] response,
    output logic valid,
    input logic ready,
    output logic [23:0] addr,
    output logic [31:0] data
);
    (* ramstyle = "M20K" *) logic [55:0] ram [2048];
    logic [10:0] rd, wr;
    logic [11:0] used;
    logic head, running, partial, error, target_set;
    logic [23:0] offset;
    logic [31:0] accepted, issued;
    wire active = published && !hold && !reset && !failed && !error;
    wire full = used == 2048;
    wire fbi = offset[23:22] == 0 && (offset[13:10] == 0 || offset[10]);
    wire [9:0] reg_addr = offset[9:0];
    wire draw = reg_addr == 'h080 || reg_addr == 'h100;
    // The card holds front triangles and fills until scanout is idle.
    // Require explicit target setup before a triangle and retrace on swap.
    wire unsafe_command = fbi && ((draw && !target_set) || (reg_addr == 'h128 && !writedata[0]));
    wire begin_pair = address == 8 && !partial && !full &&
                      writedata[31:24] == 0 && writedata[1:0] == 0;
    wire end_pair = address == 12 && partial && !full && !unsafe_command;
    wire start = address == 16 && writedata == 1 && !partial;
    wire bad = byteenable != 15 || (read && write) ||
               (write && !(active && (begin_pair || end_pair || start))) ||
               (read && !(address == 0 || address == 4 || address == 16 ||
                          address == 20 || address == 24 || address == 28));
    assign waitrequest = reset;
    assign valid = active && running && head;
    wire push = write && !bad && end_pair;
    wire pop = valid && ready;
    wire fetch = (!head || pop) && used > {11'd0,head};
    wire [11:0] credits = active ? 12'd2048 - used : 12'd0;

    always_ff @(posedge clk) begin
        readdatavalid <= !reset && read;
        writeresponsevalid <= !reset && write;
        response <= (read || write) && bad ? 2'b10 : 2'b00;
        case (address)
            0: readdata <= 32'h31545353; // SST1
            4: readdata <= {20'd0,credits};
            16: readdata <= {23'd0,3'b111,status[10],status[9] || used != 0 || partial,
                             failed || error,partial,running,active};
            20: readdata <= accepted;
            24: readdata <= issued;
            28: readdata <= status;
            default: readdata <= 0;
        endcase
        if (push) ram[wr] <= {offset,writedata};
        if (fetch) {addr,data} <= ram[rd];
        if (reset || hold) begin
            rd <= 0;
            wr <= 0;
            used <= 0;
            head <= 0;
            partial <= 0;
            running <= 0;
            error <= 0;
            accepted <= 0;
            issued <= 0;
            target_set <= 0;
        end else begin
            if (write && bad) error <= 1;
            if (write && !bad && start) running <= 1;
            if (write && !bad && begin_pair) begin
                offset <= writedata[23:0];
                partial <= 1;
            end
            if (push) begin
                partial <= 0;
                wr <= wr + 1'b1;
                accepted <= accepted + 1'b1;
                if (fbi && reg_addr == 'h110) target_set <= 1'b1;
            end
            if (pop) issued <= issued + 1'b1;
            if (fetch) rd <= rd + 1'b1;
            if (fetch || pop) head <= fetch;
            if (push != pop) used <= push ? used + 1'b1 : used - 1'b1;
        end
    end
endmodule
