// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_atapi_cd.vh"

// ATAPI CD-ROM transport on the secondary IDE channel (170h-177h, 376h, IRQ 15;
// docs/design/pc386-removable-media.md, "ATAPI CD-ROM").
//
// The RTL implements the ATAPI task file, 12-byte packet intake, IDENTIFY PACKET
// DEVICE (A1h from the control page), DEVICE RESET (08h), EXECUTE DEVICE
// DIAGNOSTIC (90h), aborted IDENTIFY DEVICE (ECh leaving 14h/EBh signature),
// SET FEATURES (EFh), power-management stubs, 2-block (2 x 512B) M10K PIO
// streaming buffer, 4x (600 KB/s) byte-rate pacing, and the control-page +
// circular ring handshake on DDR port 2. SCSI MMC-1 / SFF-8020i command
// execution runs in software against the shared control page.
//
// All DDR control fields are 64-bit aligned so each producer writes its own
// word without read-modify-write races. Data-in transfers wait for the software
// service thread to fill the chunk in the ring, preload into the M10K buffer,
// and pace DRQ chunk readiness at RATE_N/RATE_D bytes/sec.
module pc386_atapi #(
    parameter integer RESET_CLOCKS = 1000,
    parameter integer RATE_N = 3,
    parameter integer RATE_D = 500,
    parameter integer POLL_CLOCKS = 64
) (
    input wire clk, reset,
    input wire access, write, word,
    input wire command_block,            // 170h-177h; otherwise 376h
    input wire [2:0] reg_addr,
    input wire [15:0] wdata,
    output reg [15:0] rdata,
    output wire irq15,
    input wire present,
    input wire hold,
    output wire busy_out,
    // DDR port 2 master: 64-bit single-beat reads/writes in the HPS DDR window.
    output reg [28:0] mem_address,
    output wire [7:0] mem_burstcount,
    output reg mem_read, mem_write,
    output reg [63:0] mem_writedata,
    output reg [7:0] mem_byteenable,
    input wire mem_waitrequest,
    input wire mem_readdatavalid,
    input wire [63:0] mem_readdata
);
    localparam [7:0] ABRT = 8'h04;
    localparam [31:0] CTL_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_ATAPI_CD_CONTROL_OFFSET;
    localparam [31:0] RING_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_ATAPI_CD_RING_OFFSET;
    localparam [28:0] ID_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_IDENTIFY_OFFSET >> 3);
    localparam [28:0] REQ_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_REQUEST_OFFSET >> 3);
    localparam [28:0] CONS_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_CONSUMED_OFFSET >> 3);
    localparam [28:0] RESP_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_RESPONSE_OFFSET >> 3);
    localparam [28:0] PROD_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_PRODUCED_OFFSET >> 3);
    localparam [28:0] FINAL_WORD = CTL_BASE[31:3] + 29'(`FES_PC386_ATAPI_CD_FINAL_OFFSET >> 3);
    localparam [28:0] RING_START_WORD = RING_BASE[31:3];
    localparam [28:0] RING_WORDS = 29'(`FES_PC386_ATAPI_CD_RING_BYTES >> 3);
    localparam [28:0] RING_END_WORD = RING_START_WORD + RING_WORDS;

    assign mem_burstcount = 8'd1;

    // ---- 4x CD byte-rate pacer ----------------------------------------------
    wire rate_tick;
    pc386_rate #(.N(RATE_N), .D(RATE_D)) byte_rate (.clk(clk), .reset(reset), .tick(rate_tick));
    reg [15:0] pace_debt;

    // ---- Task file registers ------------------------------------------------
    reg [7:0] features, sector_count, sector_number, cyl_low, cyl_high, drive_head, error;
    reg nien, srst;
    wire device1 = drive_head[4];

    // ---- Command & handshake state machine ----------------------------------
    localparam [4:0]
        S_IDLE          = 5'd0,
        S_RESETTING     = 5'd1,
        S_ID_FETCH      = 5'd2,
        S_IDENTIFY      = 5'd3,
        S_PKT_WAIT      = 5'd4,
        S_REQ_W1        = 5'd5,
        S_REQ_W2        = 5'd6,
        S_REQ_CONS      = 5'd7,
        S_REQ_W0        = 5'd8,
        S_POLL_WAIT     = 5'd9,
        S_POLL_RESP0    = 5'd10,
        S_POLL_RESP1    = 5'd11,
        S_IN_PREP       = 5'd12,
        S_IN_WAIT_PROD  = 5'd13,
        S_IN_PREFETCH   = 5'd14,
        S_IN_XFER       = 5'd15,
        S_IN_CONS_UPD   = 5'd16,
        S_OUT_PREP      = 5'd17,
        S_OUT_WAIT_CONS = 5'd18,
        S_OUT_XFER      = 5'd19,
        S_OUT_STORE     = 5'd20,
        S_OUT_CONS_UPD  = 5'd21,
        S_WAIT_FINAL0   = 5'd22,
        S_WAIT_FINAL1   = 5'd23;

    reg [4:0] state;
    reg [3:0] after_abort_state;
    reg busy, drdy, drq, err, pending_interrupt;
    reg in_packet_cmd;
    reg [15:0] reset_timer;
    reg [15:0] poll_timer;

    // 12-byte packet intake + effective BCL
    reg [15:0] pkt_words [0:5];
    reg [2:0] pkt_idx;
    reg [15:0] effective_bcl;
    reg [31:0] req_seq;
    reg req_abort_flag;
    reg [1:0] cmd_dir;
    reg [31:0] total_bytes, remaining, consumed, produced_seen;
    reg [15:0] chunk_bytes;
    reg [15:0] chunk_words_left;
    reg [7:0] id_words_left;
    reg [28:0] ring_word;
    reg [15:0] prod_timer;

    // Pending final record from software
    reg final_status;
    reg [3:0] final_sense_key, final_err_flags;

    // 2 x 512B M10K buffer (128 x 64-bit, 2 M10Ks on Cyclone V)
    reg [1:0] loaded;
    reg [16:0] fetch_left;               // bytes remaining to fetch for current chunk (incl. start alignment)
    reg fetch_active;
    reg fetch_half;
    reg [5:0] fetch_word;
    reg half;                            // guest half (0 or 1)
    reg [7:0] pointer;                   // 16-bit word index inside 512B half (0..255)
    reg [63:0] gathered;
    reg [6:0] store_words_total;
    reg [6:0] store_word;
    reg store_prefetched;
    reg out_write_buf;
    reg [6:0] out_write_addr;
    reg [63:0] out_write_data;

    // Single DDR transaction tracker (only one read or write on Avalon-MM at a time)
    reg ddr_issued;
    reg [1:0] ddr_phase;                 // 0 idle, 1 issue read/write, 2 wait rvalid

    wire id_beat = (state == S_ID_FETCH) && (ddr_phase == 2'd2) && mem_readdatavalid;
    wire ring_beat = (state == S_IN_PREFETCH || state == S_IN_XFER) && fetch_active &&
                     (ddr_phase == 2'd2) && mem_readdatavalid;
    wire buffer_write = id_beat || ring_beat || out_write_buf;
    wire [6:0] buffer_waddr = out_write_buf ? out_write_addr :
                              {id_beat ? 1'b0 : fetch_half, fetch_word};
    wire [63:0] buffer_wdata = out_write_buf ? out_write_data : mem_readdata;
    reg [6:0] buffer_raddr;
    wire [63:0] buffer_rdata;

    pc386_ram #(.WIDTH(64), .DEPTH(128)) buffer (
        .clk(clk), .write(buffer_write), .waddress(buffer_waddr), .wdata(buffer_wdata), .wbyteenable(1'b1),
        .read(1'b1), .raddress(buffer_raddr), .rdata(buffer_rdata)
    );

    always @* begin
        if (state == S_OUT_STORE) buffer_raddr = store_word;
        else buffer_raddr = {half, pointer[7:2]};
    end

    wire [7:0] status = device1 ? 8'h00 : {busy, !busy && drdy, 1'b0, 1'b1, drq, 2'b00, err};
    assign irq15 = present && pending_interrupt && !nien && !device1;
    assign busy_out = present && (mem_read || mem_write || ddr_phase != 2'd0);

    // Current raw buffer word for 16-bit data port read (zero upper byte if last odd byte)
    wire [15:0] buf_word16 = buffer_rdata[16 * pointer[1:0] +: 16];
    wire last_odd_word = (state == S_IN_XFER) && (chunk_words_left == 16'd1) && chunk_bytes[0];
    wire [15:0] data_port_word = last_odd_word ? {8'h00, buf_word16[7:0]} : buf_word16;

    always @* begin
        rdata = 16'hffff;
        if (present) begin
            if (!command_block) rdata = {8'hff, status};
            else if (device1) rdata = (reg_addr == 3'd6) ? {8'hff, drive_head} : 16'hff00;
            else case (reg_addr)
                3'd0: rdata = (state == S_IDENTIFY || state == S_IN_XFER) ? data_port_word : 16'hffff;
                3'd1: rdata = {8'hff, error};
                3'd2: rdata = {8'hff, sector_count};
                3'd3: rdata = {8'hff, sector_number};
                3'd4: rdata = {8'hff, cyl_low};
                3'd5: rdata = {8'hff, cyl_high};
                3'd6: rdata = {8'hff, drive_head};
                3'd7: rdata = {8'hff, status};
            endcase
        end
    end

    // Helper functions for DDR address progression around circular ring
    function automatic [28:0] next_ring_word(input [28:0] cur);
        next_ring_word = (cur + 29'd1 == RING_END_WORD) ? RING_START_WORD : (cur + 29'd1);
    endfunction

    wire [31:0] next_chunk_cand = (remaining > {16'd0, effective_bcl}) ? {16'd0, effective_bcl} : remaining;
    wire [15:0] next_chunk_len = (remaining > next_chunk_cand && next_chunk_cand >= 32'd8)
                                 ? {next_chunk_cand[15:3], 3'b000}
                                 : (remaining > next_chunk_cand && next_chunk_cand == 32'd1)
                                   ? 16'd2
                                   : (next_chunk_cand[0] && remaining > next_chunk_cand)
                                     ? (next_chunk_cand[15:0] - 16'd1)
                                     : next_chunk_cand[15:0];
    wire [2:0] out_end_mod = consumed[2:0] + chunk_bytes[2:0];
    wire [7:0] out_first_mask_w = 8'hff << consumed[2:0];
    wire [7:0] out_last_mask_w  = (out_end_mod == 3'd0) ? 8'hff : ((8'h01 << out_end_mod) - 8'h01);
    wire [7:0] out_beat_mask = ((store_word == 7'd0) ? out_first_mask_w : 8'hff) &
                               ((store_word + 7'd1 == store_words_total) ? out_last_mask_w : 8'hff);

    wire [7:0] wcmd = wdata[7:0];
    wire guest_read_status = present && access && !write && command_block && reg_addr == 3'd7 && !device1;
    wire guest_write_data = present && access && write && command_block && reg_addr == 3'd0 && drq && !device1;
    wire guest_read_data = present && access && !write && command_block && reg_addr == 3'd0 && drq && !device1;
    wire guest_write_cmd = present && access && write && command_block && reg_addr == 3'd7;
    wire guest_write_ctl = present && access && write && !command_block;

    always @(posedge clk) begin
        out_write_buf <= 1'b0;
        if (rate_tick && pace_debt != 16'd0) pace_debt <= pace_debt - 16'd1;

        if (reset) begin
            features <= 8'd0; sector_count <= 8'h01; sector_number <= 8'h01;
            cyl_low <= 8'h14; cyl_high <= 8'heb; drive_head <= 8'ha0; error <= 8'h01;
            nien <= 1'b0; srst <= 1'b0;
            state <= S_IDLE; after_abort_state <= 4'd0;
            busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0; err <= 1'b0;
            pending_interrupt <= 1'b0; in_packet_cmd <= 1'b0;
            reset_timer <= 16'd0; poll_timer <= 16'd0; prod_timer <= 16'd0; pace_debt <= 16'd0;
            pkt_idx <= 3'd0; effective_bcl <= 16'd2048; req_seq <= 32'd0; req_abort_flag <= 1'b0;
            cmd_dir <= 2'd0; total_bytes <= 32'd0; remaining <= 32'd0;
            consumed <= 32'd0; produced_seen <= 32'd0;
            chunk_bytes <= 16'd0; chunk_words_left <= 16'd0; id_words_left <= 8'd0;
            ring_word <= RING_START_WORD;
            final_status <= 1'b0; final_sense_key <= 4'd0; final_err_flags <= 4'd0;
            loaded <= 2'b00; fetch_left <= 17'd0; fetch_active <= 1'b0;
            fetch_half <= 1'b0; fetch_word <= 6'd0;
            half <= 1'b0; pointer <= 8'd0; gathered <= 64'd0;
            store_words_total <= 7'd0; store_word <= 7'd0; store_prefetched <= 1'b0;
            out_write_addr <= 7'd0; out_write_data <= 64'd0;
            mem_address <= 29'd0; mem_read <= 1'b0; mem_write <= 1'b0; mem_writedata <= 64'd0;
            mem_byteenable <= 8'hff;
            ddr_issued <= 1'b0; ddr_phase <= 2'd0;
        end else begin
            // Avalon-MM single-beat transaction engine
            if (mem_read && !mem_waitrequest) begin
                mem_read <= 1'b0;
                ddr_phase <= 2'd2;
            end else if (mem_write && !mem_waitrequest) begin
                mem_write <= 1'b0;
                mem_byteenable <= 8'hff;
                ddr_phase <= 2'd0;
                ddr_issued <= 1'b0;
            end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                ddr_phase <= 2'd0;
                ddr_issued <= 1'b0;
            end

            if (guest_read_status) pending_interrupt <= 1'b0;

            // Register writes when not busy (and device control 376h always)
            if (present && access && write) begin
                if (!command_block) begin
                    nien <= wdata[1];
                    if (wdata[2] && !srst) begin
                        // Rising SRST edge
                        srst <= 1'b1;
                        busy <= 1'b1; drq <= 1'b0; err <= 1'b0;
                        pending_interrupt <= 1'b0;
                        fetch_active <= 1'b0;
                    end else if (!wdata[2] && srst) begin
                        // Falling SRST edge -> signature & reset hold
                        srst <= 1'b0;
                        sector_count <= 8'h01; sector_number <= 8'h01;
                        cyl_low <= 8'h14; cyl_high <= 8'heb;
                        drive_head <= 8'ha0; error <= 8'h01;
                        drdy <= 1'b1; drq <= 1'b0; err <= 1'b0;
                        reset_timer <= RESET_CLOCKS[15:0];
                        if (in_packet_cmd) begin
                            in_packet_cmd <= 1'b0;
                            req_seq <= req_seq + 32'd1;
                            req_abort_flag <= 1'b1;
                            after_abort_state <= 4'd1; // -> S_RESETTING after posting abort
                            state <= S_REQ_W0;
                        end else begin
                            state <= S_RESETTING;
                        end
                    end
                end else if (!srst && !busy) begin
                    case (reg_addr)
                        3'd0: begin end // handled below by S_PKT_WAIT / S_OUT_XFER
                        3'd1: if (!device1) features <= wdata[7:0];
                        3'd2: if (!device1) sector_count <= wdata[7:0];
                        3'd3: if (!device1) sector_number <= wdata[7:0];
                        3'd4: if (!device1) cyl_low <= wdata[7:0];
                        3'd5: if (!device1) cyl_high <= wdata[7:0];
                        3'd6: drive_head <= wdata[7:0];
                        3'd7: begin
                            pending_interrupt <= 1'b0;
                            if (wcmd == 8'h90) begin
                                // EXECUTE DEVICE DIAGNOSTIC resets signature for both devices
                                sector_count <= 8'h01; sector_number <= 8'h01;
                                cyl_low <= 8'h14; cyl_high <= 8'heb;
                                error <= 8'h01;
                                busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0; err <= 1'b0;
                                pending_interrupt <= 1'b1;
                                state <= S_IDLE;
                            end else if (!device1) begin
                                case (wcmd)
                                    8'h08: begin // ATAPI DEVICE RESET (no IRQ15)
                                        sector_count <= 8'h01; sector_number <= 8'h01;
                                        cyl_low <= 8'h14; cyl_high <= 8'heb;
                                        error <= error & 8'h7f;
                                        drdy <= 1'b0; drq <= 1'b0; err <= 1'b0;
                                        if (in_packet_cmd) begin
                                            in_packet_cmd <= 1'b0;
                                            busy <= 1'b1;
                                            req_seq <= req_seq + 32'd1;
                                            req_abort_flag <= 1'b1;
                                            after_abort_state <= 4'd0; // -> S_IDLE
                                            state <= S_REQ_W0;
                                        end else begin
                                            busy <= 1'b0;
                                            state <= S_IDLE;
                                        end
                                    end
                                    8'hec: begin // IDENTIFY DEVICE: abort leaving 14h/EBh
                                        sector_count <= 8'h01; sector_number <= 8'h01;
                                        cyl_low <= 8'h14; cyl_high <= 8'heb;
                                        error <= ABRT;
                                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0; err <= 1'b1;
                                        pending_interrupt <= 1'b1;
                                        state <= S_IDLE;
                                    end
                                    8'ha1: begin // IDENTIFY PACKET DEVICE
                                        error <= 8'h00;
                                        sector_count <= 8'h02; // C/D=0, I/O=1 (matches Bochs)
                                        busy <= 1'b1; drdy <= 1'b1; drq <= 1'b0; err <= 1'b0;
                                        fetch_word <= 6'd0;
                                        state <= S_ID_FETCH;
                                    end
                                    8'ha0: begin // PACKET
                                        if (features[1]) begin
                                            // Overlapped not supported
                                            error <= ABRT;
                                            busy <= 1'b0; drq <= 1'b0; err <= 1'b1;
                                            pending_interrupt <= 1'b1;
                                            state <= S_IDLE;
                                        end else begin
                                            if ({cyl_high, cyl_low} == 16'hffff)
                                                effective_bcl <= 16'hfffe;
                                            else if ({cyl_high, cyl_low} == 16'd0)
                                                effective_bcl <= 16'h0800;
                                            else
                                                effective_bcl <= {cyl_high, cyl_low};
                                            sector_count <= 8'h01; // C/D=1, I/O=0
                                            error <= 8'h00;
                                            busy <= 1'b0; drq <= 1'b1; err <= 1'b0;
                                            pkt_idx <= 3'd0;
                                            state <= S_PKT_WAIT;
                                        end
                                    end
                                    8'hef: begin // SET FEATURES
                                        if (features == 8'h03 &&
                                            (sector_count[7:3] == 5'h00 || sector_count[7:3] == 5'h01 ||
                                             sector_count[7:3] == 5'h04 || sector_count[7:3] == 5'h08) ||
                                            features == 8'h02 || features == 8'h82 ||
                                            features == 8'haa || features == 8'h55 ||
                                            features == 8'hcc || features == 8'h66) begin
                                            error <= 8'h00; err <= 1'b0;
                                        end else begin
                                            error <= ABRT; err <= 1'b1;
                                        end
                                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0;
                                        pending_interrupt <= 1'b1;
                                        state <= S_IDLE;
                                    end
                                    8'he5: begin // CHECK POWER MODE
                                        sector_count <= 8'hff;
                                        error <= 8'h00; err <= 1'b0;
                                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0;
                                        pending_interrupt <= 1'b1;
                                        state <= S_IDLE;
                                    end
                                    8'he0, 8'he1, 8'he2, 8'he3, 8'he6: begin // idle / standby stubs
                                        error <= 8'h00; err <= 1'b0;
                                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0;
                                        pending_interrupt <= 1'b1;
                                        state <= S_IDLE;
                                    end
                                    default: begin
                                        error <= ABRT; err <= 1'b1;
                                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0;
                                        pending_interrupt <= 1'b1;
                                        state <= S_IDLE;
                                    end
                                endcase
                            end
                        end
                    endcase
                end
            end

            // Background prefetch engine during DIR_IN chunk (when DDR is free from control-page op)
            if (state == S_IN_XFER && fetch_active && ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                mem_address <= ring_word;
                mem_read <= 1'b1;
                ddr_phase <= 2'd1;
                ddr_issued <= 1'b1;
            end
            if (ring_beat) begin
                if (fetch_left >= 17'd8) ring_word <= next_ring_word(ring_word);
                if (fetch_word == 6'd63 || fetch_left <= 17'd8) begin
                    loaded[fetch_half] <= 1'b1;
                    fetch_left <= (fetch_left > 17'd8) ? (fetch_left - 17'd8) : 17'd0;
                    fetch_word <= 6'd0;
                    if (fetch_left <= 17'd8) begin
                        fetch_active <= 1'b0;
                    end else if (!loaded[!fetch_half]) begin
                        fetch_half <= !fetch_half;
                    end else begin
                        fetch_active <= 1'b0;
                    end
                end else begin
                    fetch_word <= fetch_word + 6'd1;
                    fetch_left <= (fetch_left > 17'd8) ? (fetch_left - 17'd8) : 17'd0;
                end
            end

            // Main state machine (yields to SRST hold)
            if (!srst) case (state)
                S_IDLE: begin end

                S_RESETTING: begin
                    if (reset_timer == 16'd0) begin
                        busy <= 1'b0;
                        state <= S_IDLE;
                    end else begin
                        reset_timer <= reset_timer - 16'd1;
                    end
                end

                S_ID_FETCH: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= ID_WORD + {23'd0, fetch_word};
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (id_beat) begin
                        if (fetch_word == 6'd63) begin
                            busy <= 1'b0; drdy <= 1'b1; drq <= 1'b1;
                            half <= 1'b0; pointer <= 8'd0;
                            id_words_left <= 8'd255; // 256 words (0..255): compare == 0 on last
                            pending_interrupt <= 1'b1;
                            state <= S_IDENTIFY;
                        end else begin
                            fetch_word <= fetch_word + 6'd1;
                        end
                    end
                end

                S_IDENTIFY: begin
                    if (guest_read_data) begin
                        pointer <= pointer + 8'd1;
                        if (id_words_left == 8'd0) begin
                            drq <= 1'b0;
                            state <= S_IDLE;
                        end else begin
                            id_words_left <= id_words_left - 8'd1;
                        end
                    end
                end

                S_PKT_WAIT: begin
                    if (guest_write_data) begin
                        pkt_words[pkt_idx] <= wdata;
                        if (pkt_idx == 3'd5) begin
                            drq <= 1'b0; busy <= 1'b1;
                            in_packet_cmd <= 1'b1;
                            req_seq <= req_seq + 32'd1;
                            req_abort_flag <= 1'b0;
                            after_abort_state <= 4'd2;
                            consumed <= 32'd0;
                            ring_word <= RING_START_WORD;
                            ddr_issued <= 1'b0;
                            state <= S_REQ_W1;
                        end else begin
                            pkt_idx <= pkt_idx + 3'd1;
                        end
                    end
                end

                S_REQ_W1: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= REQ_WORD + 29'd1;
                        mem_write <= 1'b1;
                        mem_writedata <= {pkt_words[3], pkt_words[2], pkt_words[1], pkt_words[0]};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        state <= S_REQ_W2;
                    end
                end

                S_REQ_W2: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= REQ_WORD + 29'd2;
                        mem_write <= 1'b1;
                        mem_writedata <= {32'd0, pkt_words[5], pkt_words[4]};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        state <= S_REQ_CONS;
                    end
                end

                S_REQ_CONS: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= CONS_WORD;
                        mem_write <= 1'b1;
                        mem_writedata <= {req_seq, 32'd0};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        state <= S_REQ_W0;
                    end
                end

                S_REQ_W0: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= REQ_WORD;
                        mem_write <= 1'b1;
                        mem_writedata <= {8'd0, 7'd0, req_abort_flag, effective_bcl, req_seq};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        poll_timer <= 16'd0;
                        if (req_abort_flag) begin
                            if (after_abort_state == 4'd1) state <= S_RESETTING;
                            else begin
                                busy <= 1'b0;
                                state <= S_IDLE;
                            end
                        end else begin
                            state <= S_POLL_WAIT;
                        end
                    end
                end

                S_POLL_WAIT: begin
                    if (poll_timer == 16'd0) begin
                        ddr_issued <= 1'b0;
                        state <= S_POLL_RESP0;
                    end else begin
                        poll_timer <= poll_timer - 16'd1;
                    end
                end

                S_POLL_RESP0: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= RESP_WORD;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                        if (mem_readdata[31:0] == req_seq) begin
                            cmd_dir <= mem_readdata[33:32];
                            state <= S_POLL_RESP1;
                        end else begin
                            poll_timer <= POLL_CLOCKS[15:0];
                            state <= S_POLL_WAIT;
                        end
                    end
                end

                S_POLL_RESP1: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= RESP_WORD + 29'd1;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                        total_bytes <= mem_readdata[31:0];
                        remaining <= mem_readdata[31:0];
                        if (cmd_dir == 2'(`FES_PC386_ATAPI_CD_DIR_NONE) || mem_readdata[31:0] == 32'd0) begin
                            poll_timer <= 16'd0;
                            state <= S_WAIT_FINAL0;
                        end else if (cmd_dir == 2'(`FES_PC386_ATAPI_CD_DIR_IN)) begin
                            state <= S_IN_PREP;
                        end else begin
                            state <= S_OUT_PREP;
                        end
                    end
                end

                S_IN_PREP: begin
                    chunk_bytes <= next_chunk_len;
                    pace_debt <= next_chunk_len;
                    prod_timer <= 16'd0;
                    ddr_issued <= 1'b0;
                    state <= S_IN_WAIT_PROD;
                end

                S_IN_WAIT_PROD: begin
                    if (prod_timer != 16'd0) begin
                        prod_timer <= prod_timer - 16'd1;
                    end else if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= PROD_WORD;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                        if (mem_readdata[63:32] == req_seq &&
                            mem_readdata[31:0] >= consumed + {16'd0, chunk_bytes} &&
                            pace_debt == 16'd0) begin
                            loaded <= 2'b00;
                            half <= 1'b0;
                            pointer <= {6'd0, consumed[2:1]};
                            fetch_half <= 1'b0;
                            fetch_word <= 6'd0;
                            fetch_left <= {1'b0, chunk_bytes} + {14'd0, consumed[2:0]};
                            fetch_active <= 1'b1;
                            state <= S_IN_PREFETCH;
                        end else begin
                            prod_timer <= POLL_CLOCKS[15:0];
                        end
                    end
                end

                S_IN_PREFETCH: begin
                    // Preload half 0 (and half 1 if spanned fetch > 512 bytes) before exposing DRQ=1
                    if (fetch_active && ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= ring_word;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end
                    // Wait until half 0 is loaded AND either span <= 512 or half 1 is also loaded
                    if (!fetch_active ||
                        (loaded[0] && ((({1'b0, chunk_bytes} + {14'd0, consumed[2:0]}) <= 17'd512) || loaded[1]))) begin
                        cyl_low <= chunk_bytes[7:0];
                        cyl_high <= chunk_bytes[15:8];
                        sector_count <= 8'h02; // C/D=0, I/O=1 (Data In)
                        chunk_words_left <= 16'(({1'b0, chunk_bytes} + 17'd1) >> 1);
                        busy <= 1'b0; drdy <= 1'b1; drq <= 1'b1;
                        pending_interrupt <= 1'b1;
                        state <= S_IN_XFER;
                    end
                end

                S_IN_XFER: begin
                    if (guest_read_data) begin
                        if (chunk_words_left == 16'd1) begin
                            drq <= 1'b0; busy <= 1'b1;
                            fetch_active <= 1'b0;
                            consumed <= consumed + {16'd0, chunk_bytes};
                            remaining <= remaining - {16'd0, chunk_bytes};
                            ddr_issued <= 1'b0;
                            state <= S_IN_CONS_UPD;
                        end else begin
                            chunk_words_left <= chunk_words_left - 16'd1;
                            if (pointer == 8'd255) begin
                                loaded[half] <= 1'b0;
                                half <= !half;
                                pointer <= 8'd0;
                            if (fetch_left != 17'd0 && !fetch_active) begin
                                    fetch_half <= half;
                                    fetch_word <= 6'd0;
                                    fetch_active <= 1'b1;
                                end
                            end else begin
                                pointer <= pointer + 8'd1;
                            end
                        end
                    end
                end

                S_IN_CONS_UPD: begin
                    // Wait for any in-flight prefetch beat to drain before updating CONS_WORD
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= CONS_WORD;
                        mem_write <= 1'b1;
                        mem_writedata <= {req_seq, consumed};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        if (remaining != 32'd0) begin
                            state <= S_IN_PREP;
                        end else begin
                            poll_timer <= 16'd0;
                            state <= S_WAIT_FINAL0;
                        end
                    end
                end

                S_OUT_PREP: begin
                    // Max 512 bytes per data-out chunk (covers MODE SELECT 10 cleanly)
                    if (next_chunk_len > 16'd512) chunk_bytes <= 16'd512;
                    else chunk_bytes <= next_chunk_len;
                    prod_timer <= 16'd0;
                    ddr_issued <= 1'b0;
                    state <= S_OUT_WAIT_CONS;
                end

                S_OUT_WAIT_CONS: begin
                    if (prod_timer != 16'd0) begin
                        prod_timer <= prod_timer - 16'd1;
                    end else if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= PROD_WORD;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                        produced_seen <= (mem_readdata[63:32] == req_seq) ? mem_readdata[31:0] : 32'd0;
                        if (((mem_readdata[63:32] == req_seq) ? (consumed - mem_readdata[31:0]) : consumed)
                            + {16'd0, chunk_bytes} <= `FES_PC386_ATAPI_CD_RING_BYTES) begin
                            cyl_low <= chunk_bytes[7:0];
                            cyl_high <= chunk_bytes[15:8];
                            sector_count <= 8'h00; // C/D=0, I/O=0 (Data Out)
                            chunk_words_left <= 16'(({1'b0, chunk_bytes} + 17'd1) >> 1);
                            half <= 1'b0;
                            pointer <= {6'd0, consumed[2:1]};
                            gathered <= 64'd0;
                            store_words_total <= 7'(({1'b0, chunk_bytes} + {14'd0, consumed[2:0]} + 17'd7) >> 3);
                            store_word <= 7'd0;
                            store_prefetched <= 1'b0;
                            busy <= 1'b0; drdy <= 1'b1; drq <= 1'b1;
                            pending_interrupt <= 1'b1;
                            state <= S_OUT_XFER;
                        end else begin
                            prod_timer <= POLL_CLOCKS[15:0];
                        end
                    end
                end

                S_OUT_XFER: begin
                    if (guest_write_data) begin : out_word_blk
                        reg [63:0] next_gath;
                        next_gath = gathered;
                        case (pointer[1:0])
                            2'd0: next_gath[15:0]  = wdata;
                            2'd1: next_gath[31:16] = wdata;
                            2'd2: next_gath[47:32] = wdata;
                            2'd3: next_gath[63:48] = wdata;
                        endcase
                        gathered <= next_gath;
                        if (pointer[1:0] == 2'd3 || chunk_words_left == 16'd1) begin
                            out_write_buf <= 1'b1;
                            out_write_addr <= {half, pointer[7:2]};
                            out_write_data <= next_gath;
                        end
                        if (chunk_words_left == 16'd1) begin
                            drq <= 1'b0; busy <= 1'b1;
                            store_word <= 7'd0;
                            store_prefetched <= 1'b0;
                            state <= S_OUT_STORE;
                        end else begin
                            chunk_words_left <= chunk_words_left - 16'd1;
                            if (pointer == 8'd255) begin
                                half <= !half;
                                pointer <= 8'd0;
                            end else begin
                                pointer <= pointer + 8'd1;
                            end
                        end
                    end
                end

                S_OUT_STORE: begin
                    if (ddr_phase == 2'd0 && !ddr_issued) begin
                        if (store_word == store_words_total) begin
                            consumed <= consumed + {16'd0, chunk_bytes};
                            remaining <= remaining - {16'd0, chunk_bytes};
                            state <= S_OUT_CONS_UPD;
                        end else if (!out_write_buf && !store_prefetched) begin
                            // Wait one clock with buffer_raddr stable so M10K rdata settles
                            store_prefetched <= 1'b1;
                        end else if (store_prefetched && !hold) begin
                            mem_address <= ring_word;
                            mem_write <= 1'b1;
                            mem_writedata <= buffer_rdata;
                            mem_byteenable <= out_beat_mask;
                            ddr_phase <= 2'd1;
                            ddr_issued <= 1'b1;
                            store_prefetched <= 1'b0;
                        end
                    end else if (mem_write && !mem_waitrequest) begin
                        if ((store_word + 7'd1 < store_words_total) || (out_end_mod == 3'd0))
                            ring_word <= next_ring_word(ring_word);
                        store_word <= store_word + 7'd1;
                    end
                end

                S_OUT_CONS_UPD: begin
                    if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= CONS_WORD;
                        mem_write <= 1'b1;
                        mem_writedata <= {req_seq, consumed};
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (mem_write && !mem_waitrequest) begin
                        if (remaining != 32'd0) begin
                            state <= S_OUT_PREP;
                        end else begin
                            poll_timer <= 16'd0;
                            state <= S_WAIT_FINAL0;
                        end
                    end
                end

                S_WAIT_FINAL0: begin
                    if (poll_timer != 16'd0) begin
                        poll_timer <= poll_timer - 16'd1;
                    end else if (ddr_phase == 2'd0 && !ddr_issued && !hold) begin
                        mem_address <= FINAL_WORD;
                        mem_read <= 1'b1;
                        ddr_phase <= 2'd1;
                        ddr_issued <= 1'b1;
                    end else if (ddr_phase == 2'd2 && mem_readdatavalid) begin
                        if (mem_readdata[31:0] == req_seq) begin
                            final_status <= (mem_readdata[39:32] != 8'd0);
                            final_sense_key <= mem_readdata[43:40];
                            final_err_flags <= mem_readdata[51:48];
                            state <= S_WAIT_FINAL1;
                        end else begin
                            poll_timer <= POLL_CLOCKS[15:0];
                        end
                    end
                end

                S_WAIT_FINAL1: begin
                    sector_count <= 8'h03; // C/D=1, I/O=1 (Message / Status phase)
                    busy <= 1'b0; drdy <= 1'b1; drq <= 1'b0;
                    in_packet_cmd <= 1'b0;
                    if (final_status) begin
                        err <= 1'b1;
                        error <= {final_sense_key, final_err_flags};
                    end else begin
                        err <= 1'b0;
                        error <= 8'h00;
                    end
                    pending_interrupt <= 1'b1;
                    state <= S_IDLE;
                end

                default: state <= S_IDLE;
            endcase
        end
    end

    wire unused = ^{word, wdata[15:8], produced_seen,
                    guest_write_cmd, guest_write_ctl, total_bytes};
endmodule
