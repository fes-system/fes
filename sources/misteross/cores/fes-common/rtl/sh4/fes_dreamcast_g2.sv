// Four independent Holly G2 channels share one 32-byte buffer and one DDT
// endpoint. Buffer the G2 half of a unit separately from the root-bus half
// so an endpoint stall or timeout never holds an accepted SH7091 DDT command.
module fes_dreamcast_g2 (
    input  logic        clk, reset,
    input  logic        reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0]  reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic [3:0]  hardware_trigger,
    input  logic        interrupt_trigger,
    output logic [3:0]  complete, illegal_address, overrun,
    output logic [4:0]  timeout_event,
    output logic        ddt_valid,
    input  logic        ddt_ready,
    output logic [63:0] ddt_command,
    input  logic        device_valid, device_write, device_done,
    output logic        device_ready,
    input  logic [31:0] device_data,
    output logic [31:0] device_rdata,
    output logic        g2_valid, g2_write, g2_last,
    output logic [1:0]  g2_channel,
    output logic [28:0] g2_address,
    output logic [31:0] g2_wdata,
    input  logic        g2_ready, g2_retire_pending, g2_retired,
    input  logic [31:0] g2_rdata,
    input  logic [4:0]  g2_timeout,
    output logic [31:0] ds_timeout, tr_timeout,
    output logic [7:0]  modem_timeout, modem_wait
);
    localparam logic [28:2] BASE = 27'h017de00;
    localparam logic [2:0] STAG = 0, STAR = 1, LEN = 2, DIR = 3, TSEL = 4, EN = 5, START = 6, SUSP = 7;
    localparam logic [5:0] G2ID = 32, DSTO = 36, TRTO = 37, MDMTO = 38, MDMW = 39, APRO = 47;

    // One register per working state, none set while picking. The DDT
    // grant then reaches only the two states it moves between.
    logic checking, requesting, root_moving, g2_moving, retiring;
    wire picking = !(checking || requesting || root_moving || g2_moving || retiring);
    // Each field has one writer and two readers (active and MMIO).
    // New rows differ from BOTH current selectors, even for an MMIO
    // read of the value being overwritten or a back-to-back retirement.
    (* ramstyle = "MLAB, no_rw_check" *) logic [23:0] target_cfg [0:15];
    (* ramstyle = "MLAB, no_rw_check" *) logic [23:0] root_cfg [0:15];
    (* ramstyle = "MLAB, no_rw_check" *) logic [19:0] length_cfg [0:15];
    (* ramstyle = "MLAB, no_rw_check" *) logic [87:0] progress [0:15];
    logic [3:0][2:0] config_valid, active_valid;
    logic [3:0][2:0][1:0] config_page, active_page;
    logic [3:0] program_done, active_done, count_live;
    logic [3:0][1:0] program_row, active_row;
    logic [2:0] trigger [4];
    logic [3:0] direction, disable_at_end, enabled, busy, suspend, trigger_seen;
    logic [6:0] protection_first, protection_last;
    // The read address is the next beat. A write always moves the beat on,
    // so a word is never read in the clock that writes it.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] buffer [8];
    logic [2:0] beat;
    logic [1:0] next_channel, channel, register_channel, counter_channel;
    logic [2:0] register_slot;
    logic [5:0] register_word;
    logic bank_selected, channel_register, counter_register, write_pending;
    logic [5:0] write_word;
    logic [31:0] write_data;
    logic [2:0] write_slot;
    logic [3:0] stop_channel, paused, trigger_level;
    logic direction_read, root_valid, target_valid, protection_valid, retire_unit, endpoint_fault;
    logic check_address, cancel_unit, root_accepted;
    logic [23:0] root_address, target_address;

    assign bank_selected = reg_address[28:8] == BASE[28:8];
    assign register_word = reg_address[7:2];
    assign channel_register = !register_word[5];
    assign counter_register = register_word[5:4] == 2'b11 && register_word[1:0] != 2'd3;
    assign register_channel = register_word[4:3];
    assign register_slot = register_word[2:0];
    assign counter_channel = register_word[3:2];
    // BIOS startup writes zero to these reserved slots.
    assign reg_selected = bank_selected && (channel_register || counter_register ||
                          register_word inside {G2ID, DSTO, TRTO, MDMTO, MDMW, APRO, [6'd40:6'd46]});
    assign write_slot = write_word[2:0];

    // The root-bus arbiter separates consecutive transactions. Latch the
    // store here so its address decode does not drive the channel counters
    // directly from the shared DMA address adder.
    always_ff @(posedge clk) begin
        write_pending <= !reset && reg_valid && bank_selected && reg_wstrb == 4'hf;
        if (reg_valid && reg_wstrb == 4'hf) begin
            write_word <= register_word;
            write_data <= reg_wdata;
        end
    end

    // Once a unit retires, count_live is set and progress holds every field.
    // The flags captured at the start then no longer count.
    wire selected_live = count_live[channel];
    wire [2:0] selected_valid = active_valid[channel];
    wire root_programmed = selected_valid[1] && !selected_live;
    wire target_programmed = selected_valid[0] && !selected_live;
    wire progress_valid = active_done[channel] || selected_live;
    wire [2:0][1:0] selected_page = active_page[channel];
    wire [87:0] selected_progress = progress[{active_row[channel],channel}];
    wire [23:0] active_stag = target_cfg[{selected_page[0], channel}];
    wire [23:0] active_star = root_cfg[{selected_page[1], channel}];
    wire [19:0] active_length = length_cfg[{selected_page[2], channel}];
    assign root_address = root_programmed ? active_star :
                          progress_valid ? selected_progress[63:40] : 24'd0;
    assign target_address = target_programmed ? active_stag :
                            progress_valid ? selected_progress[87:64] : 24'd0;
    wire [19:0] units_left = selected_live ? selected_progress[39:20] :
                             selected_valid[2] ? active_length : 20'd0;
    wire [19:0] units_done = selected_live ? selected_progress[19:0] : 20'd0;

    assign direction_read = direction[channel];
    assign root_valid = root_address[23:21] inside {3'd1, 3'd3};
    assign target_valid = channel == 0 ? target_address[23:15] inside {9'h008, 9'h009} :
                          target_address[23:21] inside {3'd0, 3'd5};
    assign protection_valid = root_address[23:21] != 3'd3 ||
                              (root_address[21:15] >= protection_first && root_address[21:15] <= protection_last);
    assign check_address = root_valid && target_valid && protection_valid;
    assign cancel_unit = !enabled[channel] || stop_channel[channel];
    // A stop concurrent with acceptance drains that unit. Do not put the
    // MMIO address decode on the path into the SH7091 command registers.
    assign ddt_valid = requesting && enabled[channel];
    assign root_accepted = ddt_valid && ddt_ready;
    assign ddt_command = {3'd4, direction_read, 2'b00, 2'b11, 8'd1, 16'b0, 3'b0, root_address, 5'b0};
    assign device_ready = root_moving;
    assign device_rdata = buffer[beat];

    assign g2_valid = g2_moving;
    assign g2_write = !direction_read;
    assign g2_last = beat == 7;
    assign g2_channel = channel;
    // The address is checked before either unit direction can move.
    // Present the selected row to the peripheral bus from a register.
    logic [23:0] unit_target;
    always_ff @(posedge clk) unit_target <= target_address;
    assign g2_address = {unit_target, beat, 2'b00};
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset && g2_valid)
        assert (g2_address == {target_address, beat, 2'b00});
`endif
    assign g2_wdata = buffer[beat];
    assign endpoint_fault = (g2_valid || retiring) && (|g2_timeout);
    // A fault cannot meet the first of these. It rules out the others.
    (* keep *) wire unit_ended = (root_moving && device_done && direction_read) ||
                                 (g2_moving && g2_ready && !direction_read && beat == 7 && !g2_retire_pending) ||
                                 (retiring && g2_retired);
    assign retire_unit = unit_ended && !endpoint_fault;

    wire [1:0] read_channel = channel_register ? register_channel : counter_channel;
    // Look up both descriptors by their own address bits, then choose. The
    // counters show progress once a unit has retired.
    wire [1:0] config_read_valid = config_valid[register_channel][1:0];
    wire [1:0] active_read_valid = active_valid[counter_channel][1:0];
    wire counter_live = count_live[counter_channel];
    wire [1:0][1:0] config_read_page = config_page[register_channel][1:0];
    wire [1:0][1:0] active_read_page = active_page[counter_channel][1:0];
    wire [1:0][1:0] read_page = channel_register ? config_read_page : active_read_page;
    wire [1:0] read_row = channel_register ? program_row[register_channel] : active_row[counter_channel];
    wire [47:0] read_addresses = progress[{read_row,read_channel}][87:40];
    wire [19:0] read_progress_count = progress[{read_row,read_channel}][19:0];
    // Address words are even for the target and odd for the root. Length
    // and count words end in two.
    wire read_root = register_word[0];
    (* keep *) wire read_programmed = channel_register ? config_read_valid[read_root] :
                                      active_read_valid[read_root] && !counter_live;
    wire read_done = channel_register ? program_done[register_channel] :
                                        active_done[counter_channel] || counter_live;
    wire [23:0] read_address =
        read_programmed ? (read_root ? root_cfg[{read_page[1], read_channel}] : target_cfg[{read_page[0], read_channel}]) :
                          (read_root ? read_addresses[23:0] : read_addresses[47:24]);
    (* keep *) wire read_is_address = !register_word[1] &&
                                      (channel_register ? !register_word[2] : register_word[4]) &&
                                      (read_programmed || read_done);
    wire [31:0] read_other;
    wire read_is_length = channel_register && register_slot == LEN && config_valid[register_channel][2];
    wire read_is_count = counter_register && register_word[1:0] == 2'd2 && counter_live;
    wire read_is_time = register_word[5:2] == 4'b1001;
    // Two select bits keep this at one four-way mux per bit.
    wire [1:0] read_from = {read_is_time, read_is_time ? register_word[0] : register_word[5]};
    wire [31:0] read_length = {7'b0, length_cfg[{config_page[register_channel][2], register_channel}], 5'b0};
    assign read_other = read_from[1] ? (read_from[0] ? tr_timeout : ds_timeout) :
                                       (read_from[0] ? {7'b0, read_progress_count, 5'b0} : read_length);
    // Judge each channel before the address picks one.
    wire [3:0] settled;
    for (genvar i = 0; i < 4; i++) begin : settle
        assign settled[i] = !busy[i] || (paused[i] && (picking || channel != 2'(i)));
    end
    logic [4:0] read_flags;
    always_comb begin
        case (register_slot)
            DIR: read_flags = {4'b0, direction[register_channel]};
            TSEL: read_flags = {2'b0, trigger[register_channel]};
            EN: read_flags = {4'b0, enabled[register_channel]};
            START: read_flags = {4'b0, busy[register_channel]};
            SUSP: read_flags = {settled[register_channel], 3'b0, suspend[register_channel]};
            default: read_flags = 0;
        endcase
        if (!channel_register) read_flags = register_word == G2ID ? 5'h12 : 5'h0;
    end

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        reg_rdata <= ({32{read_is_address}} & {3'b0, read_address, 5'b0}) |
                     ({32{read_is_length || read_is_count || (read_is_time && !register_word[1])}} & read_other) |
                     ({32{read_is_time && register_word[1]}} &
                      {24'b0, register_word[0] ? modem_wait : modem_timeout}) |
                     {channel_register && register_slot == LEN && disable_at_end[register_channel], 26'b0, read_flags};

        if (reset) begin
            protection_first <= 7'h7f;
            protection_last <= 0;
            ds_timeout <= 0;
            tr_timeout <= 0;
            modem_timeout <= 0;
            modem_wait <= 0;
        end else if (write_pending && write_word[5]) case (write_word)
            DSTO: ds_timeout <= write_data;
            TRTO: tr_timeout <= write_data;
            MDMTO: modem_timeout <= write_data[7:0];
            MDMW: modem_wait <= write_data[7:0];
            APRO: if (write_data[31:16] == 16'h4659)
                {protection_first, protection_last} <= {write_data[14:8], write_data[6:0]};
            default: ;
        endcase
    end

    // Only the active channel can retire. Other channels may still start.
    wire [23:0] next_target = target_address + 24'd1;
    wire [23:0] next_root = root_address + 24'd1;
    // Both tests come from the subtractor, so its operand mux folds into it.
    wire no_units;
    wire [19:0] next_remaining;
    assign {no_units, next_remaining} = {1'b0, units_left} - 21'd1;
    wire last_unit = next_remaining == 0;
    wire [19:0] next_transferred = units_done + 20'd1;

    wire [1:0] writing = write_word[4:3];
    // Invert the high bit of the programmed row and the low bit of
    // the active row. This also covers a start on the programming edge,
    // which must capture the old programmed values.
    wire [2:0][1:0] new_page;
    for (genvar field = 0; field < 3; field++) begin : write_rows
        assign new_page[field] = {~config_page[writing][field][1], ~active_page[writing][field][0]};
    end
    wire [1:0] new_row = {~program_row[channel][1], ~active_row[channel][0]};
    wire program_write = write_pending && !write_word[5] && !busy[writing] && write_slot <= LEN;
    always_ff @(posedge clk) begin
        if (!reset && program_write) begin
            if (write_slot == STAG) target_cfg[{new_page[0], writing}] <= write_data[28:5];
            if (write_slot == STAR) root_cfg[{new_page[1], writing}] <= write_data[28:5];
            if (write_slot == LEN) length_cfg[{new_page[2], writing}] <= write_data[24:5];
        end
        if (!reset && retire_unit)
            progress[{new_row, channel}] <= {next_target, next_root, next_remaining, next_transferred};
    end

    wire write_any = write_pending && !write_word[5];
    wire write_length = write_any && write_slot == LEN;
    wire write_direction = write_any && write_slot == DIR;
    wire write_trigger = write_any && write_slot == TSEL;
    wire write_enable = write_any && write_slot == EN;
    wire write_start = write_any && write_slot == START;
    wire write_suspend = write_any && write_slot == SUSP;

    // Decide once what happens to the active channel. It is busy in every
    // state but PICK, so it cannot start, and its direction and end mode
    // cannot change, until it is back in PICK.
    wire stop_write = write_enable && !write_data[0];
    wire stopped = stop_write && writing == channel;
    wire refused = checking && !cancel_unit && !check_address;
    // A fault switches the channel off whatever else the unit did.
    (* keep *) wire end_here = !cancel_unit && last_unit;
    (* keep *) wire end_unsent = checking && !cancel_unit && check_address && no_units;
    wire finished = (unit_ended && !endpoint_fault && end_here) || end_unsent;
    wire switch_off = refused || endpoint_fault || (finished && disable_at_end[channel]);
    wire refuse_unit = (checking && (cancel_unit || !check_address || no_units)) ||
                       (picking && stopped) || (requesting && !enabled[channel]);
    (* keep *) wire drop_unit = refuse_unit || endpoint_fault ||
                                (unit_ended && (cancel_unit || last_unit));
    // The DDT grant comes last.
    wire release_unit = drop_unit || (requesting && stopped && !ddt_ready);
    for (genvar i = 0; i < 4; i++) begin : channels
        logic mine_write, software_start, start, mine;
        assign mine_write = writing == 2'(i);
        assign software_start = mine_write && write_start && write_data[0] && trigger[i][1:0] == 0;
        assign trigger_level[i] = (trigger[i][0] && hardware_trigger[i]) ||
                                  (trigger[i][1] && interrupt_trigger);
        assign start = enabled[i] && !busy[i] && !stop_channel[i] && (software_start || (trigger_level[i] && !trigger_seen[i]));
        assign stop_channel[i] = stop_write && writing == 2'(i);
        assign paused[i] = trigger[i][2] && suspend[i];
        assign mine = channel == 2'(i);

        always_ff @(posedge clk) begin
            complete[i] <= 0;
            illegal_address[i] <= 0;
            overrun[i] <= 0;
            if (reset) begin
                config_valid[i] <= 0;
                config_page[i] <= 0;
                program_done[i] <= 0;
                program_row[i] <= 0;
                trigger[i] <= 0;
                direction[i] <= 0;
                disable_at_end[i] <= 0;
                enabled[i] <= 0;
                busy[i] <= 0;
                suspend[i] <= 0;
                trigger_seen[i] <= 0;
                active_valid[i] <= 0;
                active_page[i] <= 0;
                active_done[i] <= 0;
                active_row[i] <= 0;
                count_live[i] <= 0;
            end else begin
                trigger_seen[i] <= trigger_level[i] && enabled[i];
                for (int field = 0; field < 3; field++)
                    if (program_write && writing == 2'(i) && write_slot[1:0] == 2'(field)) begin
                        config_valid[i][field] <= 1;
                        config_page[i][field] <= new_page[field];
                    end
                if (mine_write && write_length && !busy[i]) disable_at_end[i] <= write_data[31];
                if (mine_write && write_direction && !busy[i]) direction[i] <= write_data[0];
                if (mine_write && write_trigger) trigger[i] <= write_data[2:0];
                if (mine_write && write_suspend) suspend[i] <= write_data[0];

                enabled[i] <= !(mine && switch_off) &&
                              (mine_write && write_enable ? write_data[0] : enabled[i]);
                busy[i] <= start || (busy[i] && !(mine ? release_unit : stop_channel[i]));
                complete[i] <= mine && finished;
                illegal_address[i] <= mine && refused && !count_live[i];
                overrun[i] <= mine && refused && count_live[i];
                if (start) begin
                    active_page[i] <= config_page[i];
                    active_valid[i] <= config_valid[i];
                    active_done[i] <= program_done[i];
                end
                if (start || (mine && retire_unit)) begin
                    active_row[i] <= start ? program_row[i] : new_row;
                    count_live[i] <= !start;
                end
                if (mine && retire_unit && finished) begin
                    // Publish the completed descriptor. Stop and fault
                    // paths leave the programmed row and length intact.
                    config_valid[i] <= 0;
                    program_done[i] <= 1;
                    program_row[i] <= new_row;
                end
            end
        end
    end

    wire picked = busy[next_channel] && enabled[next_channel] && !paused[next_channel] &&
                  !(stop_write && writing == next_channel);
    wire go = !cancel_unit && check_address && !no_units;
    wire g2_word = g2_moving && g2_ready && !endpoint_fault;
    wire last_word = g2_word && beat == 7;
    always_ff @(posedge clk) begin
        timeout_event <= endpoint_fault && !reset ? g2_timeout : 5'b0;
        if (reset) begin
            checking <= 0;
            requesting <= 0;
            root_moving <= 0;
            g2_moving <= 0;
            retiring <= 0;
            next_channel <= 0;
            channel <= 0;
            beat <= 0;
        end else begin
            checking <= picking && picked;
            requesting <= (checking && go && !direction_read) || (last_word && direction_read) ||
                          (requesting && !cancel_unit && !ddt_ready);
            root_moving <= root_accepted || (root_moving && !device_done);
            g2_moving <= (checking && go && direction_read) ||
                         (root_moving && device_done && !direction_read) ||
                         (g2_moving && !endpoint_fault && !(g2_ready && beat == 7));
            retiring <= (last_word && !direction_read && g2_retire_pending) ||
                        (retiring && !endpoint_fault && !g2_retired);
            if (picking) next_channel <= next_channel + 2'd1;
            if (picking && picked) channel <= next_channel;
            // This is the buffer's read address, so keep slow inputs off it.
            // It is already zero on every way into requesting, so the DDT
            // grant need not clear it. A refused unit clears it as well. The
            // ports are idle then and the next unit starts from zero again.
            if (checking || (root_moving && device_done)) beat <= 0;
            else if ((root_moving && device_valid) || g2_word) beat <= beat + 3'd1;
            if ((root_moving && device_valid && !device_done && device_write) || (g2_word && direction_read))
                buffer[beat] <= root_moving ? device_data : g2_rdata;
        end
    end
endmodule
