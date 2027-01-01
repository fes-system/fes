// SPDX-License-Identifier: GPL-3.0-or-later
//
// fes_de25_sh4_hybrid_mmio: DE25 Format-6 AppCore MMIO endpoint (64 KiB @ 0x2002_0000)
// for fes.dreamcast-hybrid silicon bring-up.
//
// Wires the exact same Qsys interfaces as fes_appcore_mmio_page_hw.tcl:
//   - avs     : 64 KiB byte-addressed Avalon-MM slave (readLatency=1)
//   - coh     : 64-byte ACE5-Lite streaming command conduit -> fes_de25_coherent_arena
//   - hold_in : synchronized ext_hold -> core_hold (gated by exec_reset)
//   - irq     : tied low (doorbells travel coherently over ACE5-Lite)
//
// Internally integrates:
//   - fes_sh4_sq_dma  (autonomous Tier-B coherent-L3 SQ ring drain & IRQ doorbell)
//   - fes_sh4_bridge  (plane-1a SH-4 bus bridge)
//   - fes_sh7091_tmu  (real SH7091 timers)
//   - fes_sh7091_intc (real SH7091 interrupt controller)
//   - Compact PVR/TA register & Store Queue burst checksum sink
module fes_de25_sh4_hybrid_mmio (
    input  wire        clk,
    input  wire        rst_n,
    input  wire [15:0] avs_address,
    input  wire        avs_read,
    input  wire        avs_write,
    input  wire [31:0] avs_writedata,
    output wire [31:0] avs_readdata,
    output wire        avs_waitrequest,

    input  wire        ext_hold,
    output wire        core_hold,

    output wire        coh_req_valid,
    output wire        coh_req_write,
    output wire        coh_req_doorbell,
    output wire [31:0] coh_req_offset,
    input  wire        coh_req_ready,
    input  wire        coh_rsp_valid,
    input  wire        coh_rsp_fault,
    input  wire [3:0]  coh_buf_addr,
    output wire [31:0] coh_buf_rdata,
    input  wire        coh_buf_we,
    input  wire [31:0] coh_buf_wdata,
    input  wire        coh_aw_handshake_pulse,

    output wire        irq_out
);
    wire reset = ~rst_n;

    assign avs_waitrequest = 1'b0;
    assign irq_out         = 1'b0;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ext_hold_sync;
    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) ext_hold_sync <= 2'b11;
        else        ext_hold_sync <= {ext_hold_sync[0], ext_hold};
    end
    assign core_hold = ext_hold_sync[1];

    // Host MMIO decode: words 0x00..0x3F (byte offsets 0x00..0xFC).
    wire mmio_sel   = (avs_address[15:8] == 8'd0);
    wire mmio_write = avs_write && mmio_sel;
    wire mmio_read  = avs_read  && mmio_sel;

    wire [31:0] mmio_rdata;
    wire        mmio_rvalid;
    reg         mmio_oob_rvalid;

    always @(posedge clk) begin
        if (reset) mmio_oob_rvalid <= 1'b0;
        else       mmio_oob_rvalid <= avs_read && !mmio_sel;
    end
    assign avs_readdata = (mmio_rvalid && !mmio_oob_rvalid) ? mmio_rdata : 32'd0;

    // Downstream fes_sh4_sq_dma <-> fes_sh4_bridge wires.
    wire        bridge_write;
    wire        bridge_read;
    wire [5:0]  bridge_addr;
    wire [31:0] bridge_wdata;
    wire [31:0] bridge_rdata;
    wire        bridge_rvalid;
    wire [31:0] bridge_status;

    // SH-4 bus wires between fes_sh4_bridge and TMU/INTC/PVR sink.
    wire        mem_valid;
    wire        mem_sq;
    wire [3:0]  mem_rmask;
    wire [3:0]  mem_wstrb;
    wire [31:0] mem_addr;
    wire [31:0] mem_wdata;
    wire        mem_rvalid;
    wire [31:0] mem_rdata;
    wire        irq_ack;

    wire unused_ok = &{1'b0, avs_address[1:0], coh_aw_handshake_pulse, mem_addr[1:0]};

    wire [15:0] cpu_above_mask;
    wire [11:0] cpu_event;
    wire [3:0]  timer_irq;

    // TMU & INTC responder wires.
    wire        tmu_selected;
    wire        tmu_rvalid;
    wire [31:0] tmu_rdata;
    wire        intc_selected;
    wire        intc_rvalid;
    wire [31:0] intc_rdata;

    wire pvr_sel = mem_valid && !mem_sq && (mem_addr[28:8] == 21'h005f80);
    wire sq_sel  = mem_valid && mem_sq;

    reg [31:0] pvr_border;
    reg [31:0] ta_word_count;
    reg [31:0] ta_checksum;
    reg        local_rvalid;
    reg [31:0] local_rdata;

    wire bus_read_req  = mem_valid && !mem_sq && (mem_wstrb == 4'h0);
    wire unmapped_read = bus_read_req && !tmu_selected && !intc_selected && !pvr_sel;

    always @(posedge clk) begin
        if (reset) begin
            pvr_border    <= 32'd0;
            ta_word_count <= 32'd0;
            ta_checksum   <= 32'd0;
            local_rvalid  <= 1'b0;
            local_rdata   <= 32'd0;
        end else begin
            local_rvalid <= 1'b0;

            if (sq_sel) begin
                ta_word_count <= ta_word_count + 32'd1;
                ta_checksum   <= {ta_checksum[30:0], ta_checksum[31]} ^ mem_wdata;
            end else if (pvr_sel && mem_wstrb != 4'h0) begin
                case (mem_addr[7:2])
                    6'h10: pvr_border    <= mem_wdata; // 0x40
                    6'h11: ta_word_count <= 32'd0;     // 0x44 (write resets)
                    6'h12: ta_checksum   <= 32'd0;     // 0x48 (write resets)
                    default: ;
                endcase
            end else if (pvr_sel && mem_rmask != 4'h0) begin
                local_rvalid <= 1'b1;
                case (mem_addr[7:2])
                    6'h00:   local_rdata <= 32'h17fd_11db; // PVR_ID
                    6'h01:   local_rdata <= 32'h0000_0011; // PVR_REV
                    6'h10:   local_rdata <= pvr_border;    // 0x40
                    6'h11:   local_rdata <= ta_word_count; // 0x44
                    6'h12:   local_rdata <= ta_checksum;   // 0x48
                    default: local_rdata <= 32'd0;
                endcase
            end else if (unmapped_read) begin
                local_rvalid <= 1'b1;
                local_rdata  <= 32'd0;
            end
        end
    end

    assign mem_rvalid = tmu_rvalid || intc_rvalid || local_rvalid;
    assign mem_rdata  = tmu_rvalid  ? tmu_rdata  :
                        intc_rvalid ? intc_rdata : local_rdata;

    fes_sh4_sq_dma u_sq_dma (
        .clk              (clk),
        .reset            (reset),
        .mmio_write       (mmio_write),
        .mmio_read        (mmio_read),
        .mmio_addr        (avs_address[7:2]),
        .mmio_wdata       (avs_writedata),
        .mmio_rdata       (mmio_rdata),
        .mmio_rvalid      (mmio_rvalid),
        .bridge_write     (bridge_write),
        .bridge_read      (bridge_read),
        .bridge_addr      (bridge_addr),
        .bridge_wdata     (bridge_wdata),
        .bridge_rdata     (bridge_rdata),
        .bridge_rvalid    (bridge_rvalid),
        .bridge_status    (bridge_status),
        .vblank_pulse     (1'b0),
        .ta_done_pulse    (1'b0),
        .coh_req_valid    (coh_req_valid),
        .coh_req_write    (coh_req_write),
        .coh_req_doorbell (coh_req_doorbell),
        .coh_req_offset   (coh_req_offset),
        .coh_req_ready    (coh_req_ready),
        .coh_rsp_valid    (coh_rsp_valid),
        .coh_rsp_fault    (coh_rsp_fault),
        .coh_buf_addr     (coh_buf_addr),
        .coh_buf_rdata    (coh_buf_rdata),
        .coh_buf_we       (coh_buf_we),
        .coh_buf_wdata    (coh_buf_wdata)
    );

    /* verilator lint_off PINCONNECTEMPTY */
    fes_sh4_bridge #(
        .POST_TA_SQ(1'b0)
    ) u_bridge (
        .clk                      (clk),
        .reset                    (reset),
        .manual_reset             (1'b0),
        .peripheral_restart_ready (1'b1),
        .peripheral_restart_pending (),
        .peripheral_restart       (),
        .irq_above_mask           (cpu_above_mask),
        .irq_event                (cpu_event),
        .nmi                      (1'b0),
        .nmi_while_blocked        (1'b0),
        .standby                  (1'b0),
        .standby_ready            (1'b1),
        .sleeping                 (),
        .standby_wake             (),
        .irq_ack                  (irq_ack),
        .nmi_ack                  (),
        .mem_valid                (mem_valid),
        .mem_lock                 (),
        .mem_sq                   (mem_sq),
        .mem_read_line            (),
        .mem_rmask                (mem_rmask),
        .mem_ready                (1'b1),
        .mem_sq_ready             (1'b1),
        .sq_draining              (1'b0),
        .sq_bus_edge              (1'b0),
        .sq_tap_index             (4'd0),
        .sq_tap_data              (),
        .mem_addr                 (mem_addr),
        .mem_io_page              (),
        .mem_wstrb                (mem_wstrb),
        .mem_wdata                (mem_wdata),
        .mem_preview              (),
        .mem_victim               (),
        .mem_rvalid               (mem_rvalid),
        .mem_r_last               (1'b1),
        .mem_double               (1'b0),
        .mem_second               (32'd0),
        .mem_rdata                (mem_rdata),
        .retired                  (),
        .retired_pc               (),
        .fault                    (),
        .fault_pc                 (),
        .bridge_write             (bridge_write),
        .bridge_read              (bridge_read),
        .bridge_addr              (bridge_addr),
        .bridge_wdata             (bridge_wdata),
        .bridge_rdata             (bridge_rdata),
        .bridge_rvalid            (bridge_rvalid),
        .bridge_status            (bridge_status)
    );

    fes_sh7091_tmu u_tmu (
        .clk                (clk),
        .reset              (reset),
        .stopped            (1'b0),
        .bus_standby        (1'b0),
        .peripheral_tick    (1'b1),
        .rtc_tick           (1'b0),
        .tclk               (1'b0),
        .request            (mem_valid && !mem_sq),
        .address            (mem_addr[31:2]),
        .rmask              (mem_rmask),
        .wstrb              (mem_wstrb),
        .wdata              (mem_wdata),
        .selected           (tmu_selected),
        .rvalid             (tmu_rvalid),
        .rdata              (tmu_rdata),
        .timer_irq          (timer_irq),
        .tclk_output_enable (),
        .capture_dma        (),
        .capture_value      (),
        .capture_ack        (1'b0)
    );

    fes_sh7091_intc u_intc (
        .clk                (clk),
        .reset              (reset),
        .bus_tick           (1'b1),
        .standby            (1'b0),
        .nmi                (1'b0),
        .nmi_ack            (1'b0),
        .nmi_request        (),
        .nmi_block_override (),
        .request            (mem_valid && !mem_sq),
        .address            (mem_addr[31:2]),
        .rmask              (mem_rmask),
        .wstrb              (mem_wstrb),
        .wdata              (mem_wdata[15:0]),
        .selected           (intc_selected),
        .rvalid             (intc_rvalid),
        .rdata              (intc_rdata),
        .ext_level          (4'd0),
        .ext_event          (12'd0),
        .timer_irq          (timer_irq),
        .refresh_irq        (2'd0),
        .dma_irq            (5'd0),
        .rtc_irq            (3'd0),
        .sci_irq            (4'd0),
        .scif_irq           (4'd0),
        .gpio_irq           (1'b0),
        .watchdog_irq       (1'b0),
        .cpu_ack            (irq_ack),
        .cpu_above_mask     (cpu_above_mask),
        .cpu_event          (cpu_event),
        .ext_ack            ()
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
