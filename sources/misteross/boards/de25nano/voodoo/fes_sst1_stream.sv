// SPDX-License-Identifier: GPL-2.0-or-later
// Private SST-1 Avalon endpoint, in machine_clk. One producer posts an
// address followed by its data. Only the data write publishes a record.
// Credits include the registered head. A full or invalid write fails
// closed instead of blocking the lightweight bridge behind a paused GPU.
module fes_sst1_stream (
    input wire dma_granted, dma_idle, dma_fault, dma_valid,
    input wire [63:0] dma_word,
    output wire dma_ready, dma_enable, dma_start,
    input wire app_idle, app_valid,
    input wire [56:0] app_word,
    output logic app_run,
    output wire app_ready,
    input logic clk, reset, hold, published, failed,
    input logic [31:0] status,
    input logic [15:0] card_events,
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
    // DMA and paired writes use the same FIFO, target checks and fence.
    // The DMA doorbell is available only on a fresh published session.
    logic dma_mode, snapshot_valid;
    logic app_mode, app_pending, app_last, app_complete;
    logic [23:0] setup_records;
    logic [31:0] setup_swaps, trap_pc;
    logic [7:0] trap;
    logic [383:0] app_sample, app_snapshot;
    assign dma_enable = active;
    wire can_dma = dma_granted && dma_idle && app_idle && active && !running && !partial && used == 0;
    // Bit 31 requests an application after a bounded setup prefix. The
    // 128-byte checkpoint immediately precedes the 32 MiB guest RAM.
    wire launch = address == 20 && can_dma &&
                  ((writedata > 0 && writedata <= 32'h00800000) ||
                   (writedata > 32'h80000000 && writedata <= 32'h803ffff0));
    wire [23:0] push_addr = app_run ? app_word[55:32] : dma_mode ? dma_word[23:0] : offset;
    wire [31:0] push_data = app_run ? app_word[31:0] : dma_mode ? dma_word[63:32] : writedata;
    wire fbi = push_addr[23:22] == 0 && (push_addr[13:10] == 0 || push_addr[10]);
    wire [9:0] reg_addr = push_addr[9:0];
    wire draw = reg_addr == 'h080 || reg_addr == 'h100 || reg_addr == 'h124;
    wire unsafe_command = fbi && ((draw && !target_set) || (reg_addr == 'h128 && !push_data[0]));
    wire begin_pair = address == 8 && !partial && !full &&
                      writedata[31:24] == 0 && writedata[1:0] == 0;
    wire end_pair = address == 12 && partial && !full && !unsafe_command;
    wire start = address == 16 && writedata == 1 && !partial;
    wire bad = byteenable != 15 || (read && write) ||
               (write && !(active && !dma_mode && (begin_pair || end_pair || start || launch))) ||
               (read && !(address == 0 || address == 4 || address == 8 || address == 12 || address == 16 ||
                          address == 20 || address == 24 || address == 28));
    assign waitrequest = reset;
    assign dma_start = write && !bad && launch;
    assign dma_ready = active && dma_mode && !app_run && !full;
    // Keep a swap's sideband bank intact until the GPU has presented it.
    // The following frame's commands can still stream in behind the swap.
    assign app_ready = active && app_run && (app_word[56] ? !app_pending : !full);
    wire marker = app_valid && app_ready && app_word[56];
    wire bad_word = (!app_run && dma_word[31:24] != 0) || push_addr[1:0] != 0 || unsafe_command;
    wire transfer = (dma_valid && dma_ready) || (app_valid && app_ready && !app_word[56]);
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
    logic [5:0] cursor;
    wire latch = read && !write && &byteenable && address == 8;
    wire next_word = read && !write && &byteenable && address == 12;
    wire [5:0] words = app_mode ? 6'd35 : 6'd23;
    wire [3:0] app_index = cursor[3:0] - 4'd7;
    wire [31:0] sample_word = cursor < 23 ? snapshot[cursor[4:0]] :
                              cursor < words ? app_snapshot[32*app_index +: 32] : 0;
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
        card <= card_events[14:0];
        port <= port_events;
        conflict <= scan_conflict;
        // DMA may already have delivered 64 records of the next frame.
        // Count actual card dequeues at swap boundaries in this mode.
        delivered <= dma_mode ? card_events[15] : valid && ready;
        clear_bank <= reset || hold || !published;
        // In DMA mode take the bank on the swap edge, without fencing
        // or waiting on the CPU. Word 22 is its sequence number.
        capture_bank <= active && (dma_mode ? swapped : latch);
        if (!active || !dma_mode) snapshot_valid <= 0;
        else if (capture_bank) snapshot_valid <= 1;
        if (!active) cursor <= 6'd35;
        else if (latch) cursor <= 0;
        else if (next_word && cursor < words) cursor <= cursor + 1'b1;
        for (int i=0; i<N; i++) begin
            if (clear_bank) cycles[i] <= 0;
            else if (count[i]) cycles[i] <= cycles[i] + 1'b1;
            if (capture_bank) snapshot[i] <= cycles[i];
        end
    end

    wire push = dma_mode ? transfer && !bad_word : write && !bad && end_pair;
    wire pop = valid && ready;
    wire fetch = (!head || pop) && used > {11'd0,head};
    wire [11:0] credits = active ? 12'd2048 - used : 12'd0;
    wire push_swap = push && fbi && reg_addr == 'h128;
    always_ff @(posedge clk) begin
        if (marker) begin
            app_sample <= {app_word[31:0],app_sample[383:32]};
            app_last <= app_word[32];
        end
        if (capture_bank) app_snapshot <= app_run ? app_sample : 0;
        if (reset || hold) begin
            app_mode <= 0;
            app_run <= 0;
            app_pending <= 0;
            app_complete <= 0;
            setup_swaps <= 0;
            trap <= 0;
        end else begin
            if (dma_start) begin
                app_mode <= writedata[31];
                setup_records <= writedata[23:0];
            end
            if (push_swap && !app_run) setup_swaps <= setup_swaps + 1'b1;
            if (app_mode && !app_run && dma_idle && snapshot_valid &&
                issued == {8'd0,setup_records} && snapshot[22] == setup_swaps) app_run <= 1;
            if (!active || !dma_granted) app_run <= 0;
            if (push_swap && app_run) app_pending <= 1;
            if (app_pending && capture_bank) begin
                app_pending <= 0;
                app_complete <= app_last;
            end
            if (marker && app_word[55]) begin
                trap <= app_word[39:32];
                trap_pc <= app_word[31:0];
            end
        end
    end

    always_ff @(posedge clk) begin
        readdatavalid <= !reset && read;
        writeresponsevalid <= !reset && write;
        response <= (read || write) && bad ? 2'b10 : 2'b00;
        case (address)
            0: readdata <= 32'h31545353; // SST1
            4: readdata <= dma_mode ? (snapshot_valid ? snapshot[22] : 0) : {20'd0,credits};
            8: readdata <= app_mode ? 32'h32504623 : 32'h31504617;
            12: readdata <= active && !clear_bank && (!dma_mode || snapshot_valid) ?
                (capture_bank && !dma_mode ? cycles[0] : sample_word) : 0;
            16: readdata <= {16'd0,|trap,app_complete,app_run,app_mode,1'b1,dma_mode,can_dma,3'b111,status[10],
                             status[9] || used != 0 || partial || !dma_idle || (app_mode && !app_complete),
                             failed || error,partial,running,active};
            20: readdata <= |trap ? {24'd0,trap} : accepted;
            24: readdata <= |trap ? trap_pc : issued;
            28: readdata <= status;
            default: readdata <= 0;
        endcase
        if (push) ram[wr] <= {push_addr,push_data};
        if (fetch) {addr,data} <= ram[rd];
        if (reset || hold) begin
            rd <= 0;
            wr <= 0;
            used <= 0;
            head <= 0;
            partial <= 0;
            running <= 0;
            dma_mode <= 0;
            error <= 0;
            accepted <= 0;
            issued <= 0;
            target_set <= 0;
        end else begin
            if ((write && bad) || dma_fault || (transfer && bad_word) ||
                (app_mode && !dma_granted) || (marker && app_word[55])) error <= 1;
            if (dma_start) begin
                running <= 1;
                dma_mode <= 1;
            end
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
