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

    typedef enum logic [2:0] {PICK, CHECK, ROOT_REQUEST, ROOT_DATA, G2_DATA, G2_RETIRE} state_t;
    state_t state;
    logic [23:0] stag [4], star [4], g2_current [4], root_current [4];
    logic [19:0] length [4], remaining [4], transferred [4];
    logic [2:0] trigger [4];
    logic [3:0] direction, disable_at_end, enabled, busy, suspend, trigger_seen;
    logic [6:0] protection_first, protection_last;
    (* ramstyle = "M20K" *) logic [31:0] buffer [8];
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

    assign root_address = root_current[channel];
    assign target_address = g2_current[channel];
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
    assign ddt_valid = state == ROOT_REQUEST && enabled[channel];
    assign root_accepted = ddt_valid && ddt_ready;
    assign ddt_command = {3'd4, direction_read, 2'b00, 2'b11, 8'd1, 16'b0, 3'b0, root_address, 5'b0};
    assign device_ready = state == ROOT_DATA;
    assign device_rdata = buffer[beat];

    assign g2_valid = state == G2_DATA;
    assign g2_write = !direction_read;
    assign g2_last = beat == 7;
    assign g2_channel = channel;
    assign g2_address = {target_address, beat, 2'b00};
    assign g2_wdata = buffer[beat];
    assign endpoint_fault = (g2_valid || state == G2_RETIRE) && (|g2_timeout);
    assign retire_unit = (state == ROOT_DATA && device_done && direction_read) ||
                         (g2_valid && g2_ready && !endpoint_fault && !direction_read && beat == 7 && !g2_retire_pending) ||
                         (state == G2_RETIRE && g2_retired && !endpoint_fault);

    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        if (channel_register) case (register_slot)
            STAG: reg_rdata <= {3'b0, stag[register_channel], 5'b0};
            STAR: reg_rdata <= {3'b0, star[register_channel], 5'b0};
            LEN: reg_rdata <= {disable_at_end[register_channel], 6'b0, length[register_channel], 5'b0};
            DIR: reg_rdata <= {31'b0, direction[register_channel]};
            TSEL: reg_rdata <= {29'b0, trigger[register_channel]};
            EN: reg_rdata <= {31'b0, enabled[register_channel]};
            START: reg_rdata <= {31'b0, busy[register_channel]};
            SUSP: reg_rdata <= {27'b0, !busy[register_channel] ||
                                (paused[register_channel] && (state == PICK || channel != register_channel)),
                                3'b0, suspend[register_channel]};
            default: reg_rdata <= 0;
        endcase
        else if (counter_register) case (register_word[1:0])
            0: reg_rdata <= {3'b0, g2_current[counter_channel], 5'b0};
            1: reg_rdata <= {3'b0, root_current[counter_channel], 5'b0};
            2: reg_rdata <= {7'b0, transferred[counter_channel], 5'b0};
            default: reg_rdata <= 0;
        endcase
        else case (register_word)
            G2ID: reg_rdata <= 32'h12;
            DSTO: reg_rdata <= ds_timeout;
            TRTO: reg_rdata <= tr_timeout;
            MDMTO: reg_rdata <= {24'b0, modem_timeout};
            MDMW: reg_rdata <= {24'b0, modem_wait};
            default: reg_rdata <= 0;
        endcase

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
    wire [19:0] next_remaining = remaining[channel] - 20'd1;
    wire [19:0] next_transferred = transferred[channel] + 20'd1;

    for (genvar i = 0; i < 4; i++) begin : channels
        logic write_channel, software_start, start, active_unit;
        assign write_channel = write_pending && !write_word[5] && write_word[4:3] == 2'(i);
        assign software_start = write_channel && write_slot == START && write_data[0] && trigger[i][1:0] == 0;
        assign trigger_level[i] = (trigger[i][0] && hardware_trigger[i]) ||
                                  (trigger[i][1] && interrupt_trigger);
        assign start = enabled[i] && !busy[i] && !stop_channel[i] && (software_start || (trigger_level[i] && !trigger_seen[i]));
        assign stop_channel[i] = write_channel && write_slot == EN && !write_data[0];
        assign paused[i] = trigger[i][2] && suspend[i];
        assign active_unit = state != PICK && channel == 2'(i);

        always_ff @(posedge clk) begin
            complete[i] <= 0;
            illegal_address[i] <= 0;
            overrun[i] <= 0;
            if (reset) begin
                stag[i] <= 0;
                star[i] <= 0;
                length[i] <= 0;
                trigger[i] <= 0;
                direction[i] <= 0;
                disable_at_end[i] <= 0;
                enabled[i] <= 0;
                busy[i] <= 0;
                suspend[i] <= 0;
                trigger_seen[i] <= 0;
                g2_current[i] <= 0;
                root_current[i] <= 0;
                transferred[i] <= 0;
            end else begin
                trigger_seen[i] <= trigger_level[i] && enabled[i];
                if (write_channel) case (write_slot)
                    STAG: if (!busy[i]) stag[i] <= write_data[28:5];
                    STAR: if (!busy[i]) star[i] <= write_data[28:5];
                    LEN: if (!busy[i]) {disable_at_end[i], length[i]} <= {write_data[31], write_data[24:5]};
                    DIR: if (!busy[i]) direction[i] <= write_data[0];
                    TSEL: trigger[i] <= write_data[2:0];
                    EN: enabled[i] <= write_data[0];
                    SUSP: suspend[i] <= write_data[0];
                    default: ;
                endcase

                if (start) begin
                    g2_current[i] <= stag[i];
                    root_current[i] <= star[i];
                    remaining[i] <= length[i];
                    transferred[i] <= 0;
                    busy[i] <= 1;
                end else if (active_unit && retire_unit) begin
                    g2_current[i] <= next_target;
                    root_current[i] <= next_root;
                    remaining[i] <= next_remaining;
                    transferred[i] <= next_transferred;
                    if (!enabled[i] || stop_channel[i])
                        busy[i] <= 0;
                    else if (remaining[i] == 1) begin
                        stag[i] <= next_target;
                        star[i] <= next_root;
                        length[i] <= 0;
                        busy[i] <= 0;
                        enabled[i] <= !disable_at_end[i];
                        complete[i] <= 1;
                    end
                end else if (active_unit && state == CHECK && enabled[i] && !stop_channel[i] &&
                             !check_address) begin
                    enabled[i] <= 0;
                    busy[i] <= 0;
                    illegal_address[i] <= transferred[i] == 0;
                    overrun[i] <= transferred[i] != 0;
                end else if (active_unit && state == CHECK && !cancel_unit && remaining[i] == 0) begin
                    busy[i] <= 0;
                    enabled[i] <= !disable_at_end[i];
                    complete[i] <= 1;
                end else if (active_unit && endpoint_fault) begin
                    enabled[i] <= 0;
                    busy[i] <= 0;
                end else if ((stop_channel[i] && !active_unit) ||
                             (active_unit && cancel_unit && (state == CHECK ||
                              (state == ROOT_REQUEST && !root_accepted))))
                    busy[i] <= 0;
            end
        end
    end

    always_ff @(posedge clk) begin
        timeout_event <= endpoint_fault ? g2_timeout : 5'b0;
        if (reset) begin
            state <= PICK;
            next_channel <= 0;
            channel <= 0;
            beat <= 0;
            timeout_event <= 0;
        end else case (state)
            PICK: begin
                next_channel <= next_channel + 2'd1;
                if (busy[next_channel] && enabled[next_channel] && !paused[next_channel] &&
                    !stop_channel[next_channel]) begin
                    channel <= next_channel;
                    state <= CHECK;
                end
            end
            CHECK: if (cancel_unit || !check_address || remaining[channel] == 0)
                state <= PICK;
            else begin
                beat <= 0;
                state <= direction_read ? G2_DATA : ROOT_REQUEST;
            end
            ROOT_REQUEST: if (root_accepted) begin
                beat <= 0;
                state <= ROOT_DATA;
            end else if (cancel_unit)
                state <= PICK;
            ROOT_DATA: begin
                if (device_done) begin
                    beat <= 0;
                    state <= direction_read ? PICK : G2_DATA;
                end else if (device_valid) begin
                    if (device_write)
                        buffer[beat] <= device_data;
                    beat <= beat + 3'd1;
                end
            end
            G2_DATA: if (endpoint_fault)
                state <= PICK;
            else if (g2_ready) begin
                if (direction_read)
                    buffer[beat] <= g2_rdata;
                beat <= beat + 3'd1;
                if (beat == 7)
                    state <= direction_read ? ROOT_REQUEST : g2_retire_pending ? G2_RETIRE : PICK;
            end
            G2_RETIRE: if(endpoint_fault || g2_retired)state<=PICK;
            default: state <= PICK;
        endcase
    end
endmodule
