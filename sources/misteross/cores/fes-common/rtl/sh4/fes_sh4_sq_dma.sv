// SPDX-License-Identifier: GPL-3.0-or-later
// Autonomous Tier-B coherent L3 Store Queue DMA & IRQ Doorbell engine.
// Sits between the LWH2F AppCore MMIO aperture (0x00..0xFC, word-addressed) and
// fes_sh4_bridge, driving fes_de25_coherent_arena's 64-byte ACE5-Lite command
// conduit to:
//   1. Publish cache-line 0 (0x00) status/IRQ mirror with req_doorbell=1 when
//      IRQ state changes, VBlank/TA-done pulses arrive, or FORCE_DOORBELL fires.
//   2. Drain 64-byte Store Queue ring entries from 0x100 + (sq_tail[7:0] * 64)
//      into fes_sh4_bridge (ADDR + SQ_BUF[0..7] + SQ_FLUSH) and write back the
//      updated consumer index to cache-line 2 (0x80).
//
// CPU MMIO transactions to 0x00..0x10 always take priority over DMA submission
// to fes_sh4_bridge so no CPU register access is ever dropped.
module fes_sh4_sq_dma (
    input  logic        clk,
    input  logic        reset,

    // Host-side LWH2F MMIO slave (word-addressed 0x00..0x3F).
    input  logic        mmio_write,
    input  logic        mmio_read,
    input  logic [5:0]  mmio_addr,
    input  logic [31:0] mmio_wdata,
    output logic [31:0] mmio_rdata,
    output logic        mmio_rvalid,

    // Downstream fes_sh4_bridge port.
    output logic        bridge_write,
    output logic        bridge_read,
    output logic [5:0]  bridge_addr,
    output logic [31:0] bridge_wdata,
    input  logic [31:0] bridge_rdata,
    input  logic        bridge_rvalid,
    input  logic [31:0] bridge_status,

    // Optional Holly event pulses.
    input  logic        vblank_pulse,
    input  logic        ta_done_pulse,

    // fes_de25_coherent_arena 64-byte ACE5-Lite command conduit.
    output logic        coh_req_valid,
    output logic        coh_req_write,
    output logic        coh_req_doorbell,
    output logic [31:0] coh_req_offset,
    input  logic        coh_req_ready,
    input  logic        coh_rsp_valid,
    input  logic        coh_rsp_fault,
    input  logic [3:0]  coh_buf_addr,
    output logic [31:0] coh_buf_rdata,
    input  logic        coh_buf_we,
    input  logic [31:0] coh_buf_wdata
);
    localparam logic [5:0] REG_COH_KICK    = 6'h11; // 0x44
    localparam logic [5:0] REG_COH_CTRL    = 6'h12; // 0x48
    localparam logic [5:0] REG_COH_STATUS  = 6'h13; // 0x4C
    localparam logic [5:0] REG_COH_SQ_TAIL = 6'h14; // 0x50
    localparam logic [5:0] REG_COH_SEQ     = 6'h15; // 0x54
    localparam logic [5:0] REG_COH_DIAG    = 6'h16; // 0x58
    localparam logic [5:0] REG_COH_DIAG2   = 6'h17; // 0x5C

    localparam logic [31:0] COH_MAGIC   = 32'h5348_3443; // "SH4C"
    localparam logic [31:0] COH_VERSION = 32'd1;

    typedef enum logic [3:0] {
        ST_IDLE           = 4'd0,
        ST_DB_REQ         = 4'd1,
        ST_DB_WAIT        = 4'd2,
        ST_SQ_RD_REQ      = 4'd3,
        ST_SQ_RD_WAIT     = 4'd4,
        ST_SQ_WAIT_BRIDGE = 4'd5,
        ST_SQ_SUBMIT      = 4'd6,
        ST_SQ_SETTLE      = 4'd7,
        ST_SQ_WAIT_DONE   = 4'd8,
        ST_SQ_TAIL_REQ    = 4'd9,
        ST_SQ_TAIL_WAIT   = 4'd10
    } state_t;

    typedef enum logic {
        WR_DOORBELL = 1'b0,
        WR_TAIL     = 1'b1
    } wr_mode_t;

    state_t      state;
    wr_mode_t    wr_mode;
    logic        coh_enabled;
    logic        coh_fault;
    logic        doorbell_force;
    logic        event_dirty;

    logic [31:0] sq_target_head;
    logic [31:0] sq_tail;
    logic [15:0] sq_drained_count;
    logic [31:0] seq;
    logic [31:0] vblank_count;
    logic [31:0] ta_done_count;
    logic [7:0]  diag_rd_faults;
    logic [7:0]  diag_tail_faults;
    logic [7:0]  diag_db_faults;
    logic [3:0]  diag_first_state;
    logic [7:0]  cur_we_cnt;
    logic [7:0]  last_we_cnt;
    logic [3:0]  cur_max_addr;
    logic [3:0]  last_max_addr;
    logic [7:0]  fault_we_cnt;

    // Last published and snapshotted IRQ/event state.
    logic [16:0] last_pub_irq;
    logic        pub_irq_pending;
    logic [3:0]  pub_irq_level;
    logic [11:0] pub_irq_event;
    logic [31:0] pub_vblank;
    logic [31:0] pub_ta_done;

    // Buffered SQ burst entry read from cache line (0x100 + sq_tail[7:0] * 64).
    logic [31:0] sq_dst_addr;
    logic [31:0] sq_words [0:7];
    logic [3:0]  sq_sub_step;

    // Local MMIO read response tracking.
    logic        local_read_pending;
    logic [31:0] local_rdata_reg;

    // Extract live status fields from fes_sh4_bridge.
    wire        bridge_busy        = bridge_status[0];
    wire        bridge_irq_pending = bridge_status[2];
    wire [3:0]  bridge_irq_level   = bridge_status[15:12];
    wire [11:0] bridge_irq_event   = bridge_status[27:16];
    wire [16:0] cur_irq_sig        = {bridge_irq_pending, bridge_irq_level, bridge_irq_event};
    wire        unused_ok          = &{1'b0, bridge_status[1], bridge_status[11:3], bridge_status[31:28]};

    wire doorbell_pending = coh_enabled && (doorbell_force || event_dirty || (cur_irq_sig != last_pub_irq));
    wire sq_pending       = (sq_tail != sq_target_head);
    wire dma_busy         = (state != ST_IDLE) || doorbell_pending;
    wire [31:0] coh_status_word = {
        sq_drained_count,
        12'd0,
        sq_pending,
        coh_enabled,
        coh_fault,
        dma_busy
    };

    // CPU MMIO to 0x00..0x10 always has priority over DMA submission.
    wire is_local_addr   = (mmio_addr >= REG_COH_KICK);
    wire cpu_mmio_active = (mmio_write || mmio_read) && !is_local_addr;

    always_comb begin
        if (cpu_mmio_active) begin
            bridge_write = mmio_write;
            bridge_read  = mmio_read;
            bridge_addr  = mmio_addr;
            bridge_wdata = mmio_wdata;
        end else if (state == ST_SQ_SUBMIT) begin
            bridge_write = 1'b1;
            bridge_read  = 1'b0;
            if (sq_sub_step == 4'd0) begin
                bridge_addr  = 6'h00; // REG_ADDR
                bridge_wdata = sq_dst_addr;
            end else if (sq_sub_step <= 4'd8) begin
                bridge_addr  = 6'h08 + {3'd0, sq_sub_step[2:0] - 3'd1};
                bridge_wdata = sq_words[sq_sub_step[2:0] - 3'd1];
            end else begin
                bridge_addr  = 6'h07; // REG_SQ_FLUSH
                bridge_wdata = 32'd1;
            end
        end else begin
            bridge_write = 1'b0;
            bridge_read  = 1'b0;
            bridge_addr  = 6'd0;
            bridge_wdata = 32'd0;
        end
    end

    // Local register read mux.
    logic [31:0] local_read_mux;
    always_comb begin
        unique case (mmio_addr)
            REG_COH_KICK:    local_read_mux = sq_target_head;
            REG_COH_CTRL:    local_read_mux = {31'd0, coh_enabled};
            REG_COH_STATUS:  local_read_mux = coh_status_word;
            REG_COH_SQ_TAIL: local_read_mux = sq_tail;
            REG_COH_SEQ:     local_read_mux = seq;
            REG_COH_DIAG:    local_read_mux = {4'd0, diag_first_state, diag_db_faults, diag_tail_faults, diag_rd_faults};
            REG_COH_DIAG2:   local_read_mux = {sq_words[0][7:0], fault_we_cnt, 4'd0, last_max_addr, last_we_cnt};
            default:         local_read_mux = 32'd0;
        endcase
    end

    assign mmio_rvalid = local_read_pending || bridge_rvalid;
    assign mmio_rdata  = local_read_pending ? local_rdata_reg : bridge_rdata;

    // Combinational read port sampled by fes_de25_coherent_arena during ST_WR_FILL0/1.
    always_comb begin
        if (wr_mode == WR_TAIL) begin
            coh_buf_rdata = (coh_buf_addr == 4'd0) ? sq_tail : 32'd0;
        end else begin
            unique case (coh_buf_addr)
                4'd0:    coh_buf_rdata = COH_MAGIC;
                4'd1:    coh_buf_rdata = COH_VERSION;
                4'd2:    coh_buf_rdata = seq;
                4'd3:    coh_buf_rdata = {28'd0, pub_irq_level};
                4'd4:    coh_buf_rdata = {20'd0, pub_irq_event};
                4'd5:    coh_buf_rdata = pub_vblank;
                4'd6:    coh_buf_rdata = pub_ta_done;
                4'd7:    coh_buf_rdata = {31'd0, sq_pending};
                4'd8:    coh_buf_rdata = {31'd0, pub_irq_pending};
                default: coh_buf_rdata = 32'd0;
            endcase
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state              <= ST_IDLE;
            wr_mode            <= WR_DOORBELL;
            coh_enabled        <= 1'b0;
            coh_fault          <= 1'b0;
            doorbell_force     <= 1'b0;
            event_dirty        <= 1'b0;
            sq_target_head     <= 32'd0;
            sq_tail            <= 32'd0;
            sq_drained_count   <= 16'd0;
            seq                <= 32'd0;
            vblank_count       <= 32'd0;
            ta_done_count      <= 32'd0;
            diag_rd_faults     <= 8'd0;
            diag_tail_faults   <= 8'd0;
            diag_db_faults     <= 8'd0;
            diag_first_state   <= 4'd0;
            cur_we_cnt         <= 8'd0;
            last_we_cnt        <= 8'd0;
            cur_max_addr       <= 4'd0;
            last_max_addr      <= 4'd0;
            fault_we_cnt       <= 8'd0;
            last_pub_irq       <= 17'd0;
            pub_irq_pending    <= 1'b0;
            pub_irq_level      <= 4'd0;
            pub_irq_event      <= 12'd0;
            pub_vblank         <= 32'd0;
            pub_ta_done        <= 32'd0;
            sq_dst_addr        <= 32'd0;
            sq_sub_step        <= 4'd0;
            local_read_pending <= 1'b0;
            local_rdata_reg    <= 32'd0;
            coh_req_valid      <= 1'b0;
            coh_req_write      <= 1'b0;
            coh_req_doorbell   <= 1'b0;
            coh_req_offset     <= 32'd0;
            for (int i = 0; i < 8; i++)
                sq_words[i] <= 32'd0;
        end else begin
            // Track Holly event pulses regardless of FSM state.
            if (vblank_pulse) begin
                vblank_count <= vblank_count + 32'd1;
                event_dirty  <= 1'b1;
            end
            if (ta_done_pulse) begin
                ta_done_count <= ta_done_count + 32'd1;
                event_dirty   <= 1'b1;
            end

            // Local MMIO read response.
            local_read_pending <= mmio_read && is_local_addr;
            if (mmio_read && is_local_addr)
                local_rdata_reg <= local_read_mux;

            // Local MMIO register writes.
            if (mmio_write && is_local_addr) begin
                unique case (mmio_addr)
                    REG_COH_KICK: begin
                        sq_target_head <= mmio_wdata;
                    end
                    REG_COH_CTRL: begin
                        coh_enabled <= mmio_wdata[0];
                        if (mmio_wdata[1])
                            doorbell_force <= 1'b1;
                        if (mmio_wdata[2])
                            coh_fault <= 1'b0;
                        if (mmio_wdata[3] && state == ST_IDLE) begin
                            sq_tail          <= 32'd0;
                            sq_target_head   <= 32'd0;
                            sq_drained_count <= 16'd0;
                            seq              <= 32'd0;
                            vblank_count     <= 32'd0;
                            ta_done_count    <= 32'd0;
                            diag_rd_faults   <= 8'd0;
                            diag_tail_faults <= 8'd0;
                            diag_db_faults   <= 8'd0;
                            diag_first_state <= 4'd0;
                            cur_we_cnt       <= 8'd0;
                            last_we_cnt      <= 8'd0;
                            cur_max_addr     <= 4'd0;
                            last_max_addr    <= 4'd0;
                            fault_we_cnt     <= 8'd0;
                            last_pub_irq     <= 17'd0;
                            doorbell_force   <= 1'b0;
                            event_dirty      <= 1'b0;
                        end
                    end
                    default: ;
                endcase
            end

            // Coherent ACE5-Lite + SQ drain FSM.
            unique case (state)
                ST_IDLE: begin
                    coh_req_valid <= 1'b0;
                    if (doorbell_pending) begin
                        pub_irq_pending  <= bridge_irq_pending;
                        pub_irq_level    <= bridge_irq_level;
                        pub_irq_event    <= bridge_irq_event;
                        pub_vblank       <= vblank_count + (vblank_pulse ? 32'd1 : 32'd0);
                        pub_ta_done      <= ta_done_count + (ta_done_pulse ? 32'd1 : 32'd0);
                        seq              <= seq + 32'd1;
                        last_pub_irq     <= cur_irq_sig;
                        doorbell_force   <= 1'b0;
                        event_dirty      <= 1'b0;
                        wr_mode          <= WR_DOORBELL;
                        coh_req_valid    <= 1'b1;
                        coh_req_write    <= 1'b1;
                        coh_req_doorbell <= 1'b1;
                        coh_req_offset   <= 32'h0000_0000;
                        state            <= ST_DB_REQ;
                    end else if (coh_enabled && sq_pending && !bridge_busy) begin
                        cur_we_cnt       <= 8'd0;
                        cur_max_addr     <= 4'd0;
                        coh_req_valid    <= 1'b1;
                        coh_req_write    <= 1'b0;
                        coh_req_doorbell <= 1'b0;
                        coh_req_offset   <= 32'h0000_0100 + {18'd0, sq_tail[7:0], 6'd0};
                        state            <= ST_SQ_RD_REQ;
                    end
                end

                ST_DB_REQ: begin
                    if (coh_req_valid && coh_req_ready) begin
                        coh_req_valid <= 1'b0;
                        state         <= ST_DB_WAIT;
                    end
                end

                ST_DB_WAIT: begin
                    if (coh_rsp_valid) begin
                        if (coh_rsp_fault) begin
                            coh_fault      <= 1'b1;
                            diag_db_faults <= diag_db_faults + 8'd1;
                            if (diag_first_state == 4'd0)
                                diag_first_state <= state;
                        end
                        state <= ST_IDLE;
                    end
                end

                ST_SQ_RD_REQ: begin
                    if (coh_req_valid && coh_req_ready) begin
                        coh_req_valid <= 1'b0;
                        state         <= ST_SQ_RD_WAIT;
                    end
                end

                ST_SQ_RD_WAIT: begin
                    if (coh_buf_we) begin
                        cur_we_cnt <= cur_we_cnt + 8'd1;
                        if (coh_buf_addr > cur_max_addr)
                            cur_max_addr <= coh_buf_addr;
                        if (coh_buf_addr == 4'd0)
                            sq_dst_addr <= coh_buf_wdata;
                        else if (coh_buf_addr[3])
                            sq_words[coh_buf_addr[2:0]] <= coh_buf_wdata;
                    end
                    if (coh_rsp_valid) begin
                        last_we_cnt   <= cur_we_cnt + (coh_buf_we ? 8'd1 : 8'd0);
                        last_max_addr <= (coh_buf_we && coh_buf_addr > cur_max_addr) ? coh_buf_addr : cur_max_addr;
                        if (coh_rsp_fault) begin
                            coh_fault      <= 1'b1;
                            diag_rd_faults <= diag_rd_faults + 8'd1;
                            if (diag_first_state == 4'd0) begin
                                diag_first_state <= state;
                                fault_we_cnt     <= cur_we_cnt + (coh_buf_we ? 8'd1 : 8'd0);
                            end
                            state          <= ST_IDLE;
                        end else begin
                            state <= ST_SQ_WAIT_BRIDGE;
                        end
                    end
                end

                ST_SQ_WAIT_BRIDGE: begin
                    if (!bridge_busy) begin
                        sq_sub_step <= 4'd0;
                        state       <= ST_SQ_SUBMIT;
                    end
                end

                ST_SQ_SUBMIT: begin
                    if (!cpu_mmio_active) begin
                        if (sq_sub_step == 4'd9) begin
                            sq_sub_step <= 4'd0;
                            state       <= ST_SQ_SETTLE;
                        end else begin
                            sq_sub_step <= sq_sub_step + 4'd1;
                        end
                    end
                end

                ST_SQ_SETTLE: begin
                    state <= ST_SQ_WAIT_DONE;
                end

                ST_SQ_WAIT_DONE: begin
                    if (!bridge_busy) begin
                        sq_tail          <= sq_tail + 32'd1;
                        sq_drained_count <= sq_drained_count + 16'd1;
                        wr_mode          <= WR_TAIL;
                        coh_req_valid    <= 1'b1;
                        coh_req_write    <= 1'b1;
                        coh_req_doorbell <= 1'b0;
                        coh_req_offset   <= 32'h0000_0080;
                        state            <= ST_SQ_TAIL_REQ;
                    end
                end

                ST_SQ_TAIL_REQ: begin
                    if (coh_req_valid && coh_req_ready) begin
                        coh_req_valid <= 1'b0;
                        state         <= ST_SQ_TAIL_WAIT;
                    end
                end

                ST_SQ_TAIL_WAIT: begin
                    if (coh_rsp_valid) begin
                        if (coh_rsp_fault) begin
                            coh_fault        <= 1'b1;
                            diag_tail_faults <= diag_tail_faults + 8'd1;
                            if (diag_first_state == 4'd0)
                                diag_first_state <= state;
                        end
                        state <= ST_IDLE;
                    end
                end

                default: begin
                    coh_req_valid <= 1'b0;
                    state         <= ST_IDLE;
                end
            endcase
        end
    end
endmodule
