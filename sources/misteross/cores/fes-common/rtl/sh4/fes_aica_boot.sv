// AICA endpoint. Wave RAM is supplied by the board. The guest, ARM and
// optional dry voice engine observe the same ordered RAM and registers.
module fes_aica_boot #(parameter bit MIX_AUDIO = 0) (
    input  logic [31:0] cdda_sample,
    output logic cdda_tick,
    input  logic        clk, reset,
    input  logic        g2_valid, g2_pio, g2_write,
    input  logic [28:0] g2_address,
    input  logic [3:0]  g2_mask,
    input  logic [31:0] g2_wdata,
    output logic        g2_selected, g2_ready,
    output logic [31:0] g2_rdata,
    output logic        wave_valid, wave_write,
    output logic [20:2] wave_word,
    output logic [3:0]  wave_mask,
    output logic [31:0] wave_wdata,
    input  logic        wave_ready,
    input  logic [31:0] wave_rdata,
    output logic        main_irq, arm_reset, arm_fault,
    output logic [31:0] arm_pc, arm_fault_op, arm_mailbox,
    output logic        pcm_valid, pcm_overrun,
    output logic signed [15:0] pcm_left, pcm_right
);
    typedef enum logic [2:0] {CLEAR, IDLE, REGISTERS, WAVE, REPLY, MIX_WAVE} state_t;
    state_t state;
    logic arm_fiq, arm_valid, arm_write, arm_ready;
    logic [23:0] arm_address;
    logic [1:0] arm_size;
    logic [31:0] arm_wdata;
    logic arm_owner, last_arm;
    logic write_access;
    logic [20:0] access_address;
    logic [1:0] arm_access_size;
    logic [3:0] lanes;
    logic [31:0] data;
    logic [31:0] response;
    logic io_selected;
    logic [15:0] io_rdata;
    logic [12:0] clear_word;
    logic [7:0] regs_lo [0:8191], regs_hi [0:8191];
    logic [15:0] scratch_read;
    logic scratch_reply;
    logic reply_wave;
    logic sample_tick, mixer_request;
    logic [1:0][15:0] exts;
    logic [15:0] audio_control;
    logic [20:2] mixer_word;
    logic last_mixer;
    logic mixer_reg_selected, key_read;
    logic [15:0] mixer_reg_data;
    // Bits 22:21 are AICA wave/RAM mirror bits on the ARM bus.
    wire unused_arm_mirror = |arm_address[22:21];
    wire g2_wave = g2_address[28:21] == 8'h04;
    assign g2_selected = g2_wave || (g2_pio && g2_address[28:15] == 14'h00e0);
    wire g2_request = g2_valid && g2_selected;
    wire select_arm = arm_valid && (!g2_request || !last_arm);
    wire select_mixer = mixer_request && (!(arm_valid || g2_request) || !last_mixer);

    // Wave word accesses align down and rotate ARM loads. Halfwords in
    // wave RAM align down, while AICA I/O observes the selected byte lanes.
    wire arm_word_io = arm_address[23] && arm_size == 2;
    wire [1:0] arm_lane = arm_size == 2 ? 2'b0 :
                          arm_size == 1 && !arm_address[23] ? {arm_address[1], 1'b0} : arm_address[1:0];
    wire [3:0] arm_lanes = (arm_size == 0 ? 4'b0001 : arm_size == 1 || arm_word_io ? 4'b0011 : 4'b1111) << arm_lane;
    wire [31:0] arm_data = arm_wdata << {arm_lane, 3'b000};
    wire [1:0] read_lane = arm_access_size == 1 && reply_wave ?
                               {access_address[1], 1'b0} : access_address[1:0];
    wire [31:0] reply_data = scratch_reply ? {16'b0, scratch_read} : response;
    wire [31:0] rotated = 32'({reply_wave ? reply_data : 32'b0, reply_data} >> {read_lane, 3'b0});
    wire [31:0] arm_rdata = arm_access_size == 0 ? {24'b0, rotated[7:0]} :
                            arm_access_size == 1 || !reply_wave ? {16'b0, rotated[15:0]} : rotated;
    assign arm_ready = !reset && state == REPLY && arm_owner;
    assign g2_ready = !reset && state == REPLY && !arm_owner;
    assign g2_rdata = reply_data;

    fes_aica_arm_boot cpu (
        .clk, .reset(reset || arm_reset), .fiq(arm_fiq), .valid(arm_valid), .write(arm_write),
        .address(arm_address), .size(arm_size), .wdata(arm_wdata), .ready(arm_ready),
        .rdata(arm_rdata), .pc(arm_pc), .fault_op(arm_fault_op), .fault(arm_fault)
    );

    fes_aica_boot_io control (
        .clk, .reset, .valid(state == REGISTERS), .arm(arm_owner), .write(write_access),
        .offset({access_address[14:2], 2'b0}), .byte_enable(lanes[1:0]), .wdata(data[15:0]),
        .selected(io_selected), .rdata(io_rdata), .arm_reset, .arm_fiq, .main_irq, .sample_tick, .audio_control
    );

    assign wave_valid = !reset && (state == WAVE || state == MIX_WAVE);
    assign wave_write = state != MIX_WAVE && write_access;
    assign wave_word = state == MIX_WAVE ? mixer_word : access_address[20:2];
    assign wave_mask = state == MIX_WAVE ? 4'hf : lanes;
    assign wave_wdata = data;

    function automatic logic [15:0] scratch_mask(input logic [14:2] word);
        logic [14:0] offset;
        offset = {word, 2'b00};
        if (offset < 15'h2000) begin
            case (offset[6:2])
                0: return 16'h47ff;
                1, 2, 3, 7: return 16'hffff;
                4: return 16'hffdf;
                5: return 16'h7fff;
                6: return 16'h7bff;
                8: return 16'h00ff;
                9: return 16'h0f1f;
                10: return 16'hff7f;
                11, 12, 13, 14, 15: return 16'h1fff;
                16, 17: return 16'h1f1f;
                default: return 0;
            endcase
        end
        if (offset < 15'h2048) return 16'h0f1f;
        if (offset >= 15'h3000 && offset < 15'h3200) return 16'hfff8;
        if ((offset >= 15'h3200 && offset < 15'h3300) ||
            (offset >= 15'h3400 && offset < 15'h3c00)) return 16'hffff;
        if (offset >= 15'h4000 && offset < 15'h45c0) begin
            if (offset >= 15'h4580 || offset[2]) return 16'hffff;
            return offset >= 15'h4500 ? 16'h000f : 16'h00ff;
        end
        return 0;
    endfunction

    wire [12:0] reg_word = access_address[14:2];
    wire [15:0] store_data = data[15:0] & scratch_mask(reg_word);
    if (MIX_AUDIO) begin : dry_audio
        logic cd_valid;
        logic signed [16:0] cd_left, cd_right;
        fes_aica_cdda external_audio (
            .clk, .reset, .start(cdda_tick), .samples(cdda_sample), .exts,
            .write(state == REGISTERS && write_access && reg_word[12:1] == 12'h408),
            .channel(reg_word[0]), .lanes(lanes[1:0]), .level(data[11:8]), .pan(data[4:0]),
            .valid(cd_valid), .left(cd_left), .right(cd_right)
        );
        logic cfg_read;
        logic [10:0] cfg_word;
        logic [5:0] monitor_slot;
        logic monitor_afsel;
        logic [15:0] monitor_status, monitor_position;
        always_comb begin
            mixer_reg_selected = 1;
            case (reg_word)
                13'h0a03: mixer_reg_data = {1'b0, monitor_afsel, monitor_slot, 8'b0};
                13'h0a04: mixer_reg_data = monitor_status;
                13'h0a05: mixer_reg_data = monitor_position;
                13'h1170, 13'h1171: mixer_reg_data = exts[reg_word[0]];
                default: begin mixer_reg_selected = 0; mixer_reg_data = 0; end
            endcase
        end
        always_ff @(posedge clk) begin
            if (reset) {monitor_afsel, monitor_slot} <= 0;
            else if (state == REGISTERS && write_access && reg_word == 13'h0a03 && lanes[1])
                {monitor_afsel, monitor_slot} <= data[14:8];
        end
        wire scratch_write = state == REGISTERS && !io_selected && !mixer_reg_selected && write_access;
        // The mixer reads words 0..10 from each 32-word slot. Mirror those
        // words without adding a read port to the full ARM/G2 register RAM.
        wire cfg_clear = !reset && state == CLEAR;
        wire [12:0] cfg_write_word = cfg_clear ? clear_word : reg_word;
        wire cfg_write = (cfg_clear || (scratch_write && !reset)) &&
                         cfg_write_word[12:11] == 0 && !cfg_write_word[4] && cfg_write_word[3:0] < 4'd11;
        wire [9:0] cfg_write_addr = {cfg_write_word[10:5], cfg_write_word[3:0]};
        wire [9:0] cfg_read_addr = {cfg_word[10:5], cfg_word[3:0]};
        wire [1:0] cfg_lanes = cfg_clear ? 2'b11 : lanes[1:0];
        wire [15:0] cfg_write_data = cfg_clear ? 16'b0 : store_data;
        logic [15:0] cfg_from_ram, cfg_forward_data;
        logic [1:0] cfg_forward_lane;
        wire [15:0] cfg_data;
        // A masked write cannot corrupt a read of the other byte, since
        // each lane has its own RAM. Explicit forwarding owns the colliding byte.
        for (genvar lane = 0; lane < 2; lane++) begin : cfg_byte
            (* ramstyle = "M20K, no_rw_check" *) logic [7:0] storage [0:1023];
            always_ff @(posedge clk) begin
                if (cfg_write && cfg_lanes[lane])
                    storage[cfg_write_addr] <= cfg_write_data[8*lane+:8];
                if (cfg_read)
                    cfg_from_ram[8*lane+:8] <= storage[cfg_read_addr];
            end
            assign cfg_data[8*lane+:8] = cfg_forward_lane[lane] ?
                        cfg_forward_data[8*lane+:8] : cfg_from_ram[8*lane+:8];
        end
        always_ff @(posedge clk) if (cfg_read) begin
            cfg_forward_lane <= scratch_write && !cfg_clear && reg_word == {2'b0, cfg_word} ? lanes[1:0] : 2'b0;
            cfg_forward_data <= store_data;
        end
        fes_aica_mixer mixer (
            .begin_frame(cdda_tick), .cd_valid, .cd_left, .cd_right,
            .clk, .reset, .sample_tick(sample_tick && state != CLEAR), .master(audio_control),
            .key_write(scratch_write && reg_word[12:11] == 0 && reg_word[4:0] == 0 && lanes[1]),
            .key_on(data[14]), .key_execute(data[15]), .key_slot(reg_word[10:5]),
            .key_read, .monitor_slot, .monitor_status, .monitor_position,
            .monitor_status_read(state == REGISTERS && !write_access && reg_word == 13'h0a04 && lanes[1]),
            .cfg_read, .cfg_word, .cfg_data,
            .wave_valid(mixer_request), .wave_word(mixer_word),
            .wave_ready(state == MIX_WAVE && wave_ready), .wave_data(wave_rdata),
            .wave_write_done(state == WAVE && write_access && wave_ready), .wave_write_word(access_address[20:2]),
            .pcm_valid, .overrun(pcm_overrun), .pcm_left, .pcm_right
        );
    end else begin : headless_audio
        assign cdda_tick = 0;
        assign exts = 0;
        assign mixer_request = 1'b0;
        assign mixer_word = 0;
        assign pcm_valid = 1'b0;
        assign pcm_overrun = 1'b0;
        assign pcm_left = 0;
        assign pcm_right = 0;
        assign mixer_reg_selected = 1'b0;
        assign mixer_reg_data = 0;
        assign key_read = 0;
        wire unused = &{1'b0, sample_tick, audio_control, cdda_sample, exts};
    end

    always_ff @(posedge clk) begin
        if (!reset && state == CLEAR) begin
            regs_lo[clear_word] <= 0;
            regs_hi[clear_word] <= 0;
        end else if (!reset && state == REGISTERS && !io_selected && !mixer_reg_selected && write_access) begin
            if (lanes[0]) regs_lo[reg_word] <= store_data[7:0];
            if (lanes[1]) regs_hi[reg_word] <= store_data[15:8];
        end
        if (state == REGISTERS) begin
            scratch_read <= {regs_hi[reg_word], regs_lo[reg_word]};
            if (MIX_AUDIO && reg_word[12:11] == 0 && reg_word[4:0] == 0) scratch_read[14] <= key_read;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= CLEAR;
            last_arm <= 0;
            last_mixer <= 0;
            clear_word <= 0;
            arm_mailbox <= 0;
        end else begin
            case (state)
                CLEAR: begin
                    clear_word <= clear_word + 13'd1;
                    if (&clear_word) state <= IDLE;
                end
                IDLE: if (select_mixer) begin
                    last_mixer <= 1;
                    state <= MIX_WAVE;
                end else if (arm_valid || g2_request) begin
                    last_mixer <= 0;
                    arm_owner <= select_arm;
                    last_arm <= select_arm;
                    if (select_arm) begin
                        access_address <= arm_address[20:0];
                        arm_access_size <= arm_size;
                        write_access <= arm_write;
                        lanes <= arm_lanes;
                        data <= arm_data;
                        state <= arm_address[23] ? REGISTERS : WAVE;
                    end else begin
                        access_address <= g2_address[20:0];
                        write_access <= g2_write;
                        lanes <= g2_mask;
                        data <= g2_wdata;
                        state <= g2_wave ? WAVE : REGISTERS;
                    end
                end
                REGISTERS: begin
                    response <= {16'b0, mixer_reg_selected ? mixer_reg_data : io_rdata};
                    scratch_reply <= !io_selected && !mixer_reg_selected;
                    reply_wave <= 0;
                    state <= REPLY;
                end
                WAVE: if (wave_ready) begin
                    if (write_access && wave_word == 19'h3e)
                        for (int i = 0; i < 4; i++)
                            if (lanes[i]) arm_mailbox[i*8+:8] <= data[i*8+:8];
                    response <= wave_rdata;
                    scratch_reply <= 0;
                    reply_wave <= 1;
                    state <= REPLY;
                end
                MIX_WAVE: if (wave_ready) state <= IDLE;
                REPLY: state <= IDLE;
                default: state <= CLEAR;
            endcase
        end
    end
endmodule
