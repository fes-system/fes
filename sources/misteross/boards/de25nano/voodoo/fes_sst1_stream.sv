// SPDX-License-Identifier: GPL-2.0-or-later
// Private SST-1 Avalon endpoint, in machine_clk. One producer posts an
// address followed by its data. Only the data write publishes a record.
// Credits include the registered head. A full or invalid write fails
// closed instead of blocking the lightweight bridge behind a paused GPU.
module fes_sst1_stream (
    input logic clk, reset, hold, published, failed,
    input logic [31:0] status,
    input logic [14:0] card_events,
    input logic [5:0] port_events,
    input logic scan_conflict,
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
               (read && !(address == 0 || address == 4 || address == 8 || address == 12 || address == 16 ||
                          address == 20 || address == 24 || address == 28));
    assign waitrequest = reset;
    assign valid = active && running && head;
    // Read +8 to latch all counters, then +12 repeatedly. No write to
    // the BAR, FIFO or command parser. Differences are modulo 2^32.
    localparam integer N = 23;
    logic [31:0] cycles [0:N-1], snapshot [0:N-1];
    logic [14:0] card;
    logic [5:0] port;
    logic conflict, delivered;
    // Keep board reset off both wide banks. The feeder drops published
    // on reset/hold and cannot accept records again until boot completes.
    // Delay clear alongside the event taps, masking stale reads immediately.
    (* preserve, dont_merge *) logic clear_bank = 1;
    // A snapshot represents the counters through the request edge, one
    // cycle behind the raw events. Register the enable locally. A back-to-
    // back first read bypasses the bank while it captures those same words.
    (* preserve, dont_merge *) logic capture_bank = 0;
    logic [4:0] cursor;
    wire latch = read && !write && &byteenable && address == 8;
    wire next_word = read && !write && &byteenable && address == 12;
    wire [31:0] sample_word = cursor < 5'd23 ? snapshot[cursor] : 0;
    logic [N-1:0] count;
    wire render, dirty, idle, present, retrace_wait, front_wait, swapped, empty;
    wire clear, drain, scanning, advance, z_miss, fast_ready, pixel_ready;
    assign {render, dirty, idle, present, retrace_wait, front_wait, swapped, empty,
            clear, drain, scanning, advance, z_miss, fast_ready, pixel_ready} = card;

    // Slots 1..13 partition slot 0. First blocking condition wins.
    // The remaining events overlap, including reads hidden by raster work.
    always_comb begin
        count = '0;
        count[0] = 1;
        if (!render) begin
            if (dirty || !idle) count[1] = 1;
            else if (!present && empty) count[2] = 1;
            else if (present && retrace_wait) count[3] = 1;
            else if (present && front_wait) count[4] = 1;
            else count[5] = 1;
        end else if (clear) count[6] = 1;
        else if (drain) count[7] = 1;
        else if (!scanning) count[8] = 1;
        else if (!advance) count[9] = 1;
        else if (z_miss) count[10] = 1;
        else if (!fast_ready) count[11] = 1;
        else if (!pixel_ready) count[12] = 1;
        else count[13] = 1;
        count[19:14] = port;
        count[20] = conflict;
        count[21] = delivered;
        count[22] = swapped;
    end
    always_ff @(posedge clk) begin
        card <= card_events;
        port <= port_events;
        conflict <= scan_conflict;
        delivered <= valid && ready;
        clear_bank <= reset || hold || !published;
        capture_bank <= latch && active;
        if (!active) cursor <= 5'd23;
        else if (latch) cursor <= 0;
        else if (next_word && cursor < 5'd23) cursor <= cursor + 1'b1;
        for (int i=0; i<N; i++) begin
            if (clear_bank) cycles[i] <= 0;
            else if (count[i]) cycles[i] <= cycles[i] + 1'b1;
            if (capture_bank) snapshot[i] <= cycles[i];
        end
    end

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
            8: readdata <= 32'h31504617; // v1, 23 words
            12: readdata <= active && !clear_bank ? (capture_bank ? cycles[0] : sample_word) : 0;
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
