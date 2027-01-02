// SH7091 DMA. Each transfer unit is read into a buffer before
// writes begin, so a wide unit can travel over the 32-bit external port.
module fes_sh7091_dmac #(parameter bit LINE_READS=0) (
    input  logic        clk, reset, nmi, pause, stopped,
    output logic        idle,
    input  logic        reg_request,
    input  logic [31:2] reg_addr,
    input  logic [3:0]  reg_rmask, reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic        reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic [1:0]  dreq_n,
    output logic [1:0]  dreq_ack,
    input  logic        capture_pending,
    input  logic [31:0] capture_value,
    output logic        capture_accept,
    output logic [4:0]  irq,
    input  logic [3:0]  serial_request,
    input  logic        ddt_valid,
    input  logic [1:0]  ddt_kind,
    input  logic [63:0] ddt_command,
    output logic        ddt_ready,
    output logic        device_valid, device_write, device_last, device_unit_done,
    output logic [1:0]  device_channel,
    output logic [3:0]  device_mask,
    output logic [31:0] device_wdata,
    output logic        c2_look_valid, c2_look_last,
    output logic [31:0] c2_look_data,
    input  logic        device_ready,
    input  logic [31:0] device_rdata,
    output logic        mem_valid, mem_burst,
    output logic [1:0]  mem_serial,
    input  logic        mem_ready,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0]  mem_rmask, mem_wstrb,
    output logic        mem_unit_read,
    input  logic        mem_r_last,
    input  logic        mem_rvalid,
    input  logic [31:0] mem_rdata,
    input  logic        mem_quartet,
    input  logic [95:0] mem_rest,
    output logic [31:0] trace_channel2
);
    typedef enum logic [3:0] {IDLE, CAPTURE, CHECK, READ_REQUEST, READ_REPLY, WRITE_REQUEST, DEVICE_READ, DEVICE_WRITE, RETIRE} state_t;
    state_t state;
    logic [31:0] sar [0:3], dar [0:3], chcr [0:3];
    logic [23:0] count [0:3];
    logic [3:0] end_seen;
    logic [1:0] error_seen;
    logic [15:0] dmaor;
    logic [1:0] dreq_meta, dreq_sync, dreq_last, edge_pending;
    logic prior_nmi;
    logic [1:0] reg_channel, round_robin, chosen, channel;
    logic [1:0] priority_start, priority_second, priority_third, priority_last;
    logic [3:0] eligible;
    logic have_request, write_reg, read_reg, op_register, channel_write;
    logic [31:0] source, destination;
    (* ramstyle = "MLAB, no_rw_check" *) logic [33:0] buffer [0:7];
    wire [31:0] lane_q [0:3];
    logic [1:0] packed_half;
    logic [3:0] resource_mode;
    // Decode the SCI and SCIF directions with the channel descriptor.
    // These are held through stalls and cannot follow a later CHCR write.
    (* preserve *) logic [1:0] read_serial, write_serial;
    logic [2:0] size_code, beat, last_beat;
    logic [5:0] unit_bytes;
    logic [1:0] source_mode, dest_mode;
    logic transfer_burst, captured_source, serial_tx, serial_rx, address_error;
    logic [4:0] alignment_mask;
    logic [3:0] source_mask, dest_mask;
    logic [1:0] source_lane, dest_lane;
    logic [31:0] next_source, next_destination;
    logic [5:0] unit_negative;
    logic [28:0] serial_tx_addr, serial_rx_addr;
    logic [28:2] memory_word;
    logic [2:0] ddt_queued [1:3];
    logic [23:0] remaining;
    logic last_unit;
    logic [2:0] cpu_field, setup_field, port_write, port_same, retire_field, update, update_held;
    logic update_read;
    logic [31:0] sar_value, dar_value, update_value;
    logic [23:0] count_value;
    logic [1:0] ddt_channel, ddt_prior_channel, ddt_mode;
    logic [2:0] dtr_size, dtr_chcr_size;
    logic ddt_prior_valid, ddt_pending, ddt_accept, ddt_setup, ddt_end, ddt_reg_command, ddt_direct_ready;
    logic ddt_device_to_mem, single_read, single_write, stop_unit, start_unit;
    logic [3:0] external_request, external_enabled;
    logic [15:0] unused_dtr_reserved;

    // Channel registers and DMAOR are longword P4 accesses.
    assign idle = state == IDLE;
    assign reg_channel = reg_addr[5:4];
    assign op_register = reg_addr[6];
    assign reg_selected = reg_addr[31:7] == 25'h1ff4000 && (!op_register || reg_addr[5:2] == 0);
    assign write_reg = reg_request && reg_selected && !stopped && reg_wstrb == 4'hf;
    assign read_reg = reg_request && reg_selected && !stopped && reg_wstrb == 0 && reg_rmask == 4'hf;
    wire channel_access = !op_register && (reg_channel != 0 || !dmaor[15]);
    assign channel_write = write_reg && channel_access;

    // The board converts the external bus handshake to command, repeat and
    // direct-channel-2 requests. The data port carries one packed 32-bit beat.
    localparam logic [1:0] DTR = 0, REPEAT = 1, DIRECT = 2;
    assign ddt_channel = ddt_kind == DIRECT ? 2'd2 :
                         ddt_kind == REPEAT ? ddt_prior_channel : ddt_command[59:58];
    assign unused_dtr_reserved = ddt_command[47:32];
    assign ddt_mode = ddt_command[57:56];
    assign dtr_size = ddt_command[63:61];
    assign dtr_chcr_size = dtr_size == 3 ? 3'd0 : dtr_size == 4 ? 3'd4 : dtr_size + 3'd1;
    assign ddt_device_to_mem = ddt_command[60];
    assign ddt_reg_command = ddt_kind == DTR && ddt_command[59:58] == 0 && ddt_mode != 0;
    // Holly waits for each accepted unit to drain when SB_C2DST is cleared.
    // Recheck channel 2 after retirement, when CHCR2 may set transfer end.
    assign ddt_direct_ready = dmaor[0] && dmaor[2:1] == 0 && chcr[2][0] && !chcr[2][1] &&
                              external_enabled[2] && !(state == RETIRE && channel == 2);
    wire ddt_enabled = dmaor[15] && !stopped;
    wire ddt_free = !ddt_pending && !(channel == 0 && !idle);
    wire ddt_possible = ddt_enabled &&
                        (ddt_kind == DTR || (ddt_kind == DIRECT && ddt_direct_ready) ||
                         (ddt_kind == REPEAT && ddt_prior_valid)) &&
                        (ddt_channel == 0 ? ddt_free &&
                         (ddt_reg_command || (chcr[0][0] && !chcr[0][1])) :
                         ddt_queued[ddt_channel] < 4);
    assign ddt_ready = ddt_possible && !write_reg;
    assign ddt_accept = ddt_valid && ddt_ready;
    // Evaluate the offer before the CPU register write is known. A CPU
    // write still blocks every external command on that same clock.
    // A register command is always DTR on channel zero. It needs only
    // that channel free, regardless of the other queues and CHCR bits.
    wire register_offer = ddt_enabled && ddt_valid && ddt_reg_command && ddt_free;
    (* keep *) wire setup_offer = register_offer && dtr_size < 5;
    assign ddt_setup = setup_offer && !write_reg;
    assign ddt_end = register_offer && dtr_size == 7 && !write_reg;

    for (genvar i = 0; i < 4; i++) begin : request_channel
        logic pin_request, ddt_request;
        if (i < 2) begin : has_external_pin
            assign pin_request = chcr[i][19] ? edge_pending[i] : !dreq_sync[i];
        end else begin : internal_requests_only
            assign pin_request = 0;
        end
        if (i == 0) begin : demand
            assign ddt_request = ddt_pending;
        end else begin : queued
            assign ddt_request = ddt_queued[i] != 0;
            logic enqueue, dequeue;
            assign enqueue = ddt_accept && ddt_channel == 2'(i);
            assign dequeue = dmaor[15] && start_unit && channel == 2'(i) && external_enabled[i];
            always_ff @(posedge clk)
                if (reset || !dmaor[15])
                    ddt_queued[i] <= 0;
                else if (enqueue != dequeue)
                    ddt_queued[i] <= enqueue ? ddt_queued[i] + 3'd1 : ddt_queued[i] - 3'd1;
        end
        assign external_request[i] = dmaor[15] ? ddt_request : pin_request;
        assign external_enabled[i] = chcr[i][11:8] inside {4'd0, 4'd2, 4'd3};
        assign eligible[i] = chcr[i][0] && !chcr[i][1] &&
                             ((external_enabled[i] && external_request[i]) ||
                              (i != 0 || !dmaor[15]) &&
                              (chcr[i][11:8] == 4 ||
                               (chcr[i][11:10] == 2'b10 && serial_request[chcr[i][9:8]]) ||
                               ((chcr[i][11:8] inside {4'd12, 4'd14}) && capture_pending)));
        assign irq[i] = chcr[i][2] && chcr[i][1];
    end
    assign irq[4] = dmaor[2];
    assign have_request = dmaor[0] && dmaor[2:1] == 0 && (|eligible);

    always_comb begin
        case (dmaor[9:8])
            0: {priority_start, priority_second, priority_third, priority_last} = 8'b00_01_10_11;
            1: {priority_start, priority_second, priority_third, priority_last} = 8'b00_10_11_01;
            2: {priority_start, priority_second, priority_third, priority_last} = 8'b10_00_01_11;
            default: begin
                priority_start = round_robin;
                priority_second = round_robin + 2'd1;
                priority_third = round_robin + 2'd2;
                priority_last = round_robin + 2'd3;
            end
        endcase
        chosen = eligible[priority_start] ? priority_start :
                 eligible[priority_second] ? priority_second :
                 eligible[priority_third] ? priority_third : priority_last;

        case (size_code)
            0: begin unit_bytes = 8; last_beat = 1; end
            1: begin unit_bytes = 1; last_beat = 0; end
            2: begin unit_bytes = 2; last_beat = 0; end
            3: begin unit_bytes = 4; last_beat = 0; end
            default: begin unit_bytes = 32; last_beat = 7; end
        endcase
    end

    assign remaining = count[channel];
    assign last_unit = remaining == 24'd1;
    assign alignment_mask = unit_bytes[4:0] - 5'd1;
    assign captured_source = resource_mode == 14;
    assign serial_tx = resource_mode[3:2] == 2'b10 && !resource_mode[0];
    assign serial_rx = resource_mode[3:2] == 2'b10 && resource_mode[0];
    assign serial_tx_addr = resource_mode[1] ? 29'h1fe8_000c : 29'h1fe0_000c;
    assign serial_rx_addr = resource_mode[1] ? 29'h1fe8_0014 : 29'h1fe0_0014;
    assign single_read = resource_mode == 2;
    assign single_write = resource_mode == 3;
    assign address_error = size_code > 4 ||
                           (!single_write && (source_mode == 3 || |(source[4:0] & alignment_mask) ||
                            (serial_rx ? source[28:0] != serial_rx_addr || size_code != 1 :
                             captured_source ? source != 32'hffd8_002c || size_code != 3 :
                                               source[28:26] == 3'b111))) ||
                           (!single_read && (dest_mode == 3 || |(destination[4:0] & alignment_mask) ||
                            (serial_tx ? destination[28:0] != serial_tx_addr || size_code != 1 :
                                         destination[28:26] == 3'b111)));
    assign stop_unit = pause || !dmaor[0] || dmaor[2:1] != 0 || !chcr[channel][0] || (nmi && !prior_nmi);
    assign start_unit = state == CHECK && !stop_unit && !address_error;
    always_ff @(posedge clk)
        trace_channel2 <= {chcr[2][15:0], dmaor[15], dmaor[2:0], ddt_queued[2],
                           channel, state, stop_unit, state == CHECK && address_error, start_unit};
    assign device_valid = state inside {DEVICE_READ, DEVICE_WRITE};
    assign device_write = state == DEVICE_WRITE;
    assign device_unit_done = state == RETIRE && (single_read || single_write);
    assign device_last = beat == last_beat;
    assign device_channel = channel;
    assign device_mask = size_code == 1 ? 4'b0001 : size_code == 2 ? 4'b0011 : 4'b1111;
    // A scalar half may follow a valid quartet when a short response
    // returns to single reads. In a packed half, the shared RAM supplies
    // word 2 and the three side banks supply aligned words 0, 1 and 3.
    // In a scalar half, every word carries its original byte offset.
    wire [1:0] this_lane = packed_half[beat[2]] ? beat[1:0] : 2'd2;
    wire [33:0] this_scalar = buffer[beat];
    wire [33:0] buffered = (this_lane[1] ?
        (this_lane[0] ? {2'd0,lane_q[3]} : this_scalar) :
        (this_lane[0] ? {2'd0,lane_q[1]} : {2'd0,lane_q[0]}));
    wire [31:0] packed_word = buffered[31:0] >> {buffered[33:32], 3'b0};
    assign device_wdata = packed_word;
    assign source_lane = source[1:0];
    assign dest_lane = destination[1:0];
    assign source_mask = size_code == 1 ? (4'b0001 << source_lane) :
                         size_code == 2 ? (4'b0011 << source_lane) : 4'hf;
    assign dest_mask = size_code == 1 ? (4'b0001 << dest_lane) :
                       size_code == 2 ? (4'b0011 << dest_lane) : 4'hf;
    // UNIT_BYTES is a power of two. Its negation sets every bit from there
    // up, so one adder per address moves either way. RETIRE holds back
    // the fixed mode, and CHECK has already rejected the reserved one.
    assign unit_negative = {1'b1, ~alignment_mask};
    assign next_source = source + {{26{source_mode[1]}}, source_mode[1] ? unit_negative : unit_bytes};
    assign next_destination = destination + {{26{dest_mode[1]}}, dest_mode[1] ? unit_negative : unit_bytes};

    // Channel 2 burst DDT reads of a full aligned WRAM unit have
    // exclusive ownership from request through the final data beat.
    logic wide, receiving;
    always_ff @(posedge clk) begin
        if (state == CHECK)
            wide <= channel == 2 && size_code == 4 && single_read && transfer_burst &&
                    source_mode == 1 && source[28:26] == 3'b011;
        if (state == READ_REQUEST && mem_ready)
            receiving <= mem_unit_read;
    end
    // A wide channel-two burst is fully captured before DEVICE_WRITE.
    // Present the adjacent word without advancing any device handshake.
    wire [2:0] look_at = beat + 3'd1;
    wire take_four = LINE_READS && receiving && mem_quartet;
    wire [1:0] next_lane = packed_half[look_at[2]] ? look_at[1:0] : 2'd2;
    wire [33:0] next_scalar = buffer[look_at];
    wire [33:0] adjacent = (next_lane[1] ?
        (next_lane[0] ? {2'd0,lane_q[3]} : next_scalar) :
        (next_lane[0] ? {2'd0,lane_q[1]} : {2'd0,lane_q[0]}));
    assign c2_look_valid = LINE_READS && state == DEVICE_WRITE && wide && beat != 7;
    assign c2_look_last = beat == 6;
    assign c2_look_data = adjacent[31:0];
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) c2_look_valid |->
        channel == 2 && device_valid && device_write && !device_last &&
        last_beat == 7 && adjacent[33:32] == 0);
    assert property (@(posedge clk) disable iff(reset)
        c2_look_valid && device_ready |=> device_valid && device_write &&
        {device_last,device_wdata} == $past({c2_look_last,c2_look_data}));
`endif
    assign mem_unit_read = LINE_READS && state == READ_REQUEST && wide && beat == 0;
    assign mem_valid = state inside {READ_REQUEST, WRITE_REQUEST};
`ifdef VERILATOR
    int long_reads, long_words;
    initial begin
        long_reads = 0;
        long_words = 0;
    end
    always @(posedge clk) if (!reset && LINE_READS) begin
        if (mem_unit_read) begin
            assert(beat==0 && mem_valid && channel==2 && last_beat==7 &&
                   source[4:0]==0 && !serial_rx && source[28:26] == 3'b011);
            if(mem_ready)long_reads <= long_reads + 1;
        end
        if (receiving && state==READ_REPLY && mem_rvalid) begin
            if (beat==7) assert(mem_r_last);
            if (take_four)
                assert (channel == 2 && wide && last_beat == 7 &&
                        !serial_rx && beat[1:0] == 0 && source_lane == 0 &&
                        (!beat[2] || mem_r_last));
            long_words <= long_words + (take_four ? 4 : 1);
        end
    end
    final $display("C2LINES requests=%0d words=%0d",long_reads,long_words);
`endif
    assign mem_serial = ({2{state == READ_REQUEST}} & read_serial) |
                        ({2{state == WRITE_REQUEST}} & write_serial);
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (mem_serial == (((state == READ_REQUEST && serial_rx) ||
                                (state == WRITE_REQUEST && serial_tx)) ?
                               (resource_mode[1] ? 2'b10 : 2'b01) : 2'b00));
        if (|mem_serial) assert (mem_valid && $onehot(mem_serial));
    end
`endif
    assign mem_burst = transfer_burst && !serial_tx && !serial_rx && state inside {READ_REQUEST, READ_REPLY, WRITE_REQUEST};
    assign memory_word = state == WRITE_REQUEST ? destination[28:2] : source[28:2];
    // CHECK enforces unit alignment. For multiword units the beat occupies
    // bits that are zero in the unit base, and a single-word unit uses beat 0.
    assign mem_addr = {3'b0, memory_word[28:5], memory_word[4:2] | beat, 2'b00};
    assign mem_wstrb = state == WRITE_REQUEST ? dest_mask : 4'b0;
    assign mem_rmask = source_mask;
    assign mem_wdata = packed_word << {dest_lane, 3'b0};

    // Capture, device and memory returns use distinct states. A
    // quartet's word 2 is already on mem_rdata. Keep the scalar RAM
    // input unchanged and store the other lanes without a data mux.
    // A full unit is buffered before either consumer can advance.
    wire buffer_capture = !reset && state == CHECK && !stop_unit && !address_error && captured_source;
    wire buffer_device = !reset && state == DEVICE_READ && device_ready;
    wire buffer_memory = !reset && state == READ_REPLY && mem_rvalid;
    wire [2:0] buffer_write_index = buffer_capture ? 3'd0 : beat;
    // Select the local sources before merging the later VRAM return.
    (* keep *) wire [31:0] local_payload = state == DEVICE_READ ? device_rdata : capture_value;
    wire [33:0] buffer_write_value = state == READ_REPLY ? {source_lane, mem_rdata} :
        {2'b00, local_payload};
    wire write_four = buffer_memory && take_four;
    always_ff @(posedge clk) begin
        if (state == CHECK)
            packed_half <= 0;
        else if (write_four)
            packed_half[beat[2]] <= 1'b1;
        if (buffer_capture || buffer_device || buffer_memory)
            buffer[write_four ? {beat[2],2'b10} : buffer_write_index] <= buffer_write_value;
    end
    // The only adjacent read spanning both halves is 3 to 4, so
    // address the word-0 bank with the successor's half. Its high bit
    // agrees with the current beat on both possible word-0 reads.
    for (genvar slot = 0; slot < 3; ++slot) begin : unit_ram
        (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] block [0:1];
        wire high = slot == 0 ? look_at[2] : beat[2];
        assign lane_q[slot == 2 ? 3 : slot] = block[high];
        always_ff @(posedge clk)
            if (write_four)
                block[beat[2]] <= mem_rest[32*slot+:32];
    end
    assign lane_q[2] = '0;

    // SAR, DAR and DMATCR each have one write bus, shared by the four
    // channels. A register write or DDT setup takes its bus first, and the
    // unit's update then waits. Both also hold the engine in IDLE, so the
    // update always lands before CAPTURE can replace SOURCE, DESTINATION
    // or CHANNEL. A read in between returns the waiting value.
    // Bit 0 is SAR, bit 1 is DAR and bit 2 is DMATCR.
    // Decode the low address and retirement collision while the processor
    // request and register page are checked. Neither candidate writes alone.
    wire [2:0] register_lanes = reset || !channel_access ? 3'b0 :
        {reg_addr[3:2] == 2, reg_addr[3:2] == 1, reg_addr[3:2] == 0};
    assign cpu_field = write_reg ? register_lanes : 3'b0;
    (* keep *) wire [2:0] setup_mask = reset || !setup_offer ? 3'b0 :
        {1'b1, ddt_device_to_mem, !ddt_device_to_mem};
    assign setup_field = write_reg ? 3'b0 : setup_mask;
    // RETIRE overrides a write to the count it is decrementing.
    wire [2:0] register_mask = {register_lanes[2] && !(state == RETIRE && reg_channel == channel),
                                register_lanes[1:0]};
    assign port_write = write_reg ? register_mask : setup_mask;
    assign port_same = (cpu_field & {3{reg_channel == channel}}) | (setup_field & {3{channel == 0}});
    assign retire_field = reset || state != RETIRE ? 3'b0 :
                          {1'b1, !single_read && dest_mode != 0, !single_write && source_mode != 0};
    assign update = retire_field | update_held;
    assign sar_value = cpu_field[0] ? reg_wdata : setup_field[0] ? ddt_command[31:0] : next_source;
    assign dar_value = cpu_field[1] ? reg_wdata : setup_field[1] ? ddt_command[31:0] : next_destination;
    assign count_value = port_write[2] ? (setup_field[2] ? {16'b0, ddt_command[55:48]} : reg_wdata[23:0]) :
                                         remaining - 24'd1;
    assign update_read = |(update_held & {reg_addr[3:2] == 2, reg_addr[3:2] == 1, reg_addr[3:2] == 0}) &&
                         reg_channel == channel;
    assign update_value = reg_addr[3] ? {8'b0, remaining - 24'd1} : reg_addr[2] ? next_destination : next_source;
    for (genvar i = 0; i < 4; i++) begin : channel_registers
        wire [2:0] retiring = update & {3{channel == 2'(i)}};
        (* keep *) wire [2:0] register_enable = (register_mask & {3{reg_channel == 2'(i)}}) |
                                                (retiring & ~register_mask);
        (* keep *) wire [2:0] setup_enable = (setup_mask & {3{i == 0}}) | (retiring & ~setup_mask);
        wire [2:0] enable = write_reg ? register_enable : setup_enable;
`ifdef VERILATOR
        wire original_channel = write_reg ? reg_channel == 2'(i) : i == 0;
        wire [2:0] original_field = reset || !channel_write ? 3'b0 :
            {reg_addr[3:2] == 2, reg_addr[3:2] == 1, reg_addr[3:2] == 0};
        wire [2:0] original_write = {original_field[2] && !(state == RETIRE && reg_channel == channel),
                                     original_field[1:0]} | setup_field;
        always @(posedge clk) begin
            assert (original_field == cpu_field && original_write == port_write);
            assert (enable == ((original_write & {3{original_channel}}) |
                               (update & ~original_write & {3{channel == 2'(i)}})));
        end
`endif
        always_ff @(posedge clk) begin
            if (enable[0]) sar[i] <= sar_value;
            if (enable[1]) dar[i] <= dar_value;
            if (enable[2]) count[i] <= count_value;
        end
    end
    // A later write to the same register replaces the waiting update.
    always_ff @(posedge clk)
        update_held <= update & port_write & ~(port_same & ~retire_field);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset) update_held != 0 |-> state == IDLE);
`endif

    // An uncontended direct request for the current channel has no
    // earlier descriptor to arbitrate. The normal CHECK edge still
    // validates stop, alignment and address before issuing a bus request.
    (* keep *) wire direct_offer = LINE_READS && idle && !pause && channel == 2 &&
        dmaor[9:8] == 2 && !have_request && update_held == 0 &&
        ddt_kind == DIRECT && ddt_valid && ddt_possible &&
        chcr[2][11:8] == 2 && chcr[2][7:4] == 4'hc &&
        chcr[2][13:12] == 1 && sar[2][28:26] == 3'b011;
    wire direct_capture = direct_offer && !write_reg;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        direct_capture |-> !write_reg && !ddt_setup && !ddt_end && ddt_queued[2] == 0);
    assert property (@(posedge clk) disable iff (reset)
        direct_capture |=> state == CHECK && channel == 2 && ddt_queued[2] == 1 &&
        source == $past(sar[2]) && destination == $past(dar[2]) && beat == 0);
`endif
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            dmaor <= 0;
            round_robin <= 0;
            end_seen <= 0;
            error_seen <= 0;
            dreq_meta <= '1;
            dreq_sync <= '1;
            dreq_last <= '1;
            edge_pending <= 0;
            prior_nmi <= 0;
            ddt_pending <= 0;
            ddt_prior_channel <= 0;
            ddt_prior_valid <= 0;
            dreq_ack <= 0;
            capture_accept <= 0;
            reg_rvalid <= 0;
            for (int i = 0; i < 4; i++)
                chcr[i] <= 0;
        end else begin
            reg_rvalid <= reg_request && reg_selected && reg_wstrb == 0;
            if (reg_request && reg_selected && reg_wstrb == 0) begin
                reg_rdata <= 0;
                if (read_reg) begin
                    if (op_register) begin
                        reg_rdata <= {16'b0, dmaor};
                        error_seen <= dmaor[2:1];
                    end else if (update_read)
                        reg_rdata <= update_value;
                    else case (reg_addr[3:2])
                        0: reg_rdata <= sar[reg_channel];
                        1: reg_rdata <= dar[reg_channel];
                        2: reg_rdata <= {8'b0, count[reg_channel]};
                        3: begin
                            reg_rdata <= chcr[reg_channel];
                            end_seen[reg_channel] <= chcr[reg_channel][1];
                        end
                    endcase
                end
            end
            if (ddt_setup) begin
                chcr[0] <= {12'b0, ddt_mode == 1, 3'b0, 4'b0101, 3'b001, ddt_device_to_mem,
                            ddt_mode != 3, dtr_chcr_size, 4'b0001};
                end_seen[0] <= 0;
            end else if (ddt_end) begin
                chcr[0][0] <= 0;
            end
            // ddt_ready excludes write_reg. The CPU write enable therefore
            // needs no path from the external DDT setup or end handshake.
            if (channel_write && reg_addr[3:2] == 3) begin
                chcr[reg_channel] <= (reg_wdata & (reg_channel[1] ? 32'hff02_fff5 : 32'hff0f_fff5)) |
                                     {30'b0, chcr[reg_channel][1] && (reg_wdata[1] || !end_seen[reg_channel]), 1'b0};
                end_seen[reg_channel] <= 0;
            end
            if (write_reg && op_register) begin
                dmaor <= (reg_wdata[15:0] & 16'h8301) |
                         {13'b0, dmaor[2:1] & (reg_wdata[2:1] | ~error_seen), 1'b0};
                error_seen <= 0;
            end
            if (!dmaor[15]) begin
                ddt_prior_valid <= 0;
                ddt_pending <= 0;
            end else begin
                if (ddt_accept && ddt_kind == DTR && (!ddt_reg_command || dtr_size < 5)) begin
                    ddt_prior_channel <= ddt_channel;
                    ddt_prior_valid <= 1;
                end
                if (ddt_accept && ddt_channel == 0 && (!ddt_reg_command || dtr_size < 5))
                    ddt_pending <= 1;
                else if (channel == 0 && ((start_unit && !chcr[0][19]) ||
                         (state == RETIRE && last_unit)))
                    ddt_pending <= 0;
            end
            prior_nmi <= nmi;
            if (nmi && !prior_nmi) begin
                dmaor[1] <= 1;
                error_seen[0] <= 0;
            end
            dreq_meta <= dreq_n;
            dreq_sync <= dreq_meta;
            dreq_last <= dreq_sync;
            for (int i = 0; i < 2; i++)
                if (dmaor[15] || !chcr[i][0])
                    edge_pending[i] <= 0;
                else if (dreq_last[i] && !dreq_sync[i])
                    edge_pending[i] <= 1;
            dreq_ack <= 0;
            capture_accept <= 0;

            if (state == CAPTURE || direct_capture) begin
                source <= sar[channel];
                destination <= dar[channel];
                {dest_mode, source_mode, resource_mode, transfer_burst, size_code} <= chcr[channel][15:4];
                read_serial <= {chcr[channel][11:8] == 4'hb, chcr[channel][11:8] == 4'h9};
                write_serial <= {chcr[channel][11:8] == 4'ha, chcr[channel][11:8] == 4'h8};
                beat <= 0;
            end
            case (state)
                IDLE: if (!pause && have_request && !write_reg && !(ddt_setup || ddt_end)) begin
                    channel <= chosen;
                    state <= CAPTURE;
                end else if (!have_request) begin
                    round_robin <= 0;
                    if (direct_capture) state <= CHECK;
                end
                CAPTURE: state <= CHECK;
                CHECK: if (stop_unit)
                    state <= IDLE;
                else if (address_error) begin
                    dmaor[2] <= 1;
                    error_seen[1] <= 0;
                    state <= IDLE;
                end else begin
                    if (external_enabled[channel] && !dmaor[15] && !channel[1]) begin
                        if (!(chcr[channel][19] && transfer_burst))
                            edge_pending[channel[0]] <= 0;
                        dreq_ack[channel[0]] <= 1;
                    end
                    if (resource_mode inside {4'd12, 4'd14})
                        capture_accept <= 1;
                    if (captured_source) begin
                        state <= WRITE_REQUEST;
                    end else
                        state <= single_write ? DEVICE_READ : READ_REQUEST;
                end
                DEVICE_READ: if (device_ready) begin
                    if (device_last) begin
                        beat <= 0;
                        state <= WRITE_REQUEST;
                    end else
                        beat <= beat + 3'd1;
                end
                DEVICE_WRITE: if (device_ready) begin
                    beat <= beat + 3'd1;
                    if (device_last)
                        state <= RETIRE;
                end
                READ_REQUEST: if (mem_ready)
                    state <= READ_REPLY;
                READ_REPLY: if (mem_rvalid) begin
                    if (take_four ? beat[2] : beat == last_beat) begin
                        beat <= 0;
                        state <= single_read ? DEVICE_WRITE : WRITE_REQUEST;
                    end else begin
                        beat <= beat + (take_four ? 3'd4 : 3'd1);
                        // A scalar terminal reply (including an error)
                        // leaves the remaining words on the scalar path.
                        if (!LINE_READS || !receiving || mem_r_last)
                            state <= READ_REQUEST;
                    end
                end
                WRITE_REQUEST: if (mem_ready) begin
                    beat <= beat + 3'd1;
                    if (beat == last_beat)
                        state <= RETIRE;
                end
                RETIRE: begin
                    if (last_unit) begin
                        if (!channel[1] && !dmaor[15] && external_enabled[channel])
                            edge_pending[channel[0]] <= 0;
                        chcr[channel][1] <= 1;
                        end_seen[channel] <= 0;
                    end
                    round_robin <= channel + 2'd1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
