// Drop-in hybrid AppCore bridge replacing the FPGA SH-4 CPU core (fes_sh4).
// Exposes the plane-1a MMIO register contract defined in fes_sh4_bridge.h so an
// ARM Cortex-A76 AppCore running SH-4 code drives Holly, AICA, Maple, G1, G2,
// SH7091 peripherals, and Store Queue TA bursts over the exact fes_sh7091 bus.
module fes_sh4_bridge #(
    parameter logic [31:0] RESET_PC = 32'ha000_0000,
    parameter logic [15:0] RESET_CCR = 16'b0,
    parameter bit STOP_ON_RESET_EXCEPTION = 0,
    parameter bit ONE_HOT_STAGE = 0,
    parameter bit POST_TA_SQ = 0,
    parameter bit STREAM_WRAM_REFILL = 0
) (
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic [6:0]  trace_gapk_cpu_base,
    output logic        trace_gapk_irq_take, trace_gapk_sleep_exit,
`endif
    input  logic        clk,
    input  logic        reset, manual_reset,
    input  logic        peripheral_restart_ready,
    output logic        peripheral_restart_pending, peripheral_restart,
    input  logic [15:0] irq_above_mask,
    input  logic [11:0] irq_event,
    input  logic        nmi,
    input  logic        nmi_while_blocked,
    input  logic        standby, standby_ready,
    output logic        sleeping, standby_wake,
    output logic        irq_ack, nmi_ack,
    output logic        mem_valid,
    output logic        mem_lock,
    output logic        mem_sq, mem_read_line,
    output logic [3:0]  mem_rmask,
    input  logic        mem_ready, mem_dcache_ready, mem_sq_ready,
    input  logic        sq_draining, sq_bus_edge,
    input  logic [3:0]  sq_tap_index,
    output logic [31:0] sq_tap_data,
    output logic [31:0] mem_addr,
    output logic        mem_io_page,
    output logic [3:0]  mem_wstrb,
    output logic [31:0] mem_wdata,
    output logic [14:0] mem_preview,
    output logic [223:0] mem_victim,
    input  logic        mem_rvalid, mem_r_last, mem_double,
    input  logic [31:0] mem_second,
    input  logic [31:0] mem_rdata,
    output logic        retired,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [31:0] mvc_pc,
    output logic [1:0]  mvc_gate,
    output logic [3:0]  soul_cpu_sample,
    output logic [2:0]  soul_cpu_detail,
`endif
    output logic [31:0] retired_pc,
    output logic [3:0]  fault,
    output logic [31:0] fault_pc,
    // Host-side AppCore MMIO bridge (LWH2F word-addressed 0x00..0xFC).
    input  logic        bridge_write,
    input  logic        bridge_read,
    input  logic [5:0]  bridge_addr,
    input  logic [31:0] bridge_wdata,
    output logic [31:0] bridge_rdata,
    output logic        bridge_rvalid,
    output logic [31:0] bridge_status
);
    // Register map (byte offsets -> 6-bit word offset):
    //   0x00 (6'h00): ADDR      - Guest/physical address
    //   0x04 (6'h01): WDATA     - Write payload
    //   0x08 (6'h02): CTRL      - bit0=GO, bit1=WRITE, bits[3:2]=SIZE (0=B,1=W,2=L)
    //   0x0C (6'h03): RDATA     - Read payload (right-aligned & masked)
    //   0x10 (6'h04): STATUS    - bit0=BUSY, bit1=ERR, bit2=IRQ_PENDING,
    //                             bits[15:12]=highest_irq_level, bits[27:16]=irq_event
    //   0x14 (6'h05): CYCLE_LO  - Free-running clk cycle counter [31:0]
    //   0x18 (6'h06): CYCLE_HI  - Free-running clk cycle counter [63:32]
    //   0x1C (6'h07): SQ_FLUSH  - Write launches 32 B Store Queue burst from sq_buf[0..7]
    //   0x20..0x3C (6'h08..6'h0F): sq_buf[0..7]
    //   0x40 (6'h10): IRQ_ACK   - Write bit0=1 pulses irq_ack for 1 cycle

    localparam logic [5:0] REG_ADDR     = 6'h00;
    localparam logic [5:0] REG_WDATA    = 6'h01;
    localparam logic [5:0] REG_CTRL     = 6'h02;
    localparam logic [5:0] REG_RDATA    = 6'h03;
    localparam logic [5:0] REG_STATUS   = 6'h04;
    localparam logic [5:0] REG_CYCLE_LO = 6'h05;
    localparam logic [5:0] REG_CYCLE_HI = 6'h06;
    localparam logic [5:0] REG_SQ_FLUSH = 6'h07;
    localparam logic [5:0] REG_IRQ_ACK  = 6'h10;

    typedef enum logic [1:0] {IDLE, BUS_SEND, BUS_WAIT, SQ_SEND} state_t;
    state_t state;

    logic [31:0] bus_addr, bus_wdata, rdata_reg;
    logic [1:0]  bus_size;
    logic        bus_is_write;
    logic [63:0] cycle_counter;
    logic [31:0] sq_buf [0:7];
    logic [28:5] sq_line;
    logic [2:0]  sq_word;
    logic        irq_ack_reg;
    logic        err_reg;

    wire unused_ok = &{1'b0,
        RESET_PC[0], RESET_CCR[0], STOP_ON_RESET_EXCEPTION, ONE_HOT_STAGE, STREAM_WRAM_REFILL,
        manual_reset, peripheral_restart_ready, nmi, nmi_while_blocked,
        standby, standby_ready, mem_dcache_ready, sq_bus_edge, sq_tap_index[3], mem_r_last, mem_double, mem_second,
        irq_above_mask[15]};

    // Unused fes_sh4 outputs tied off cleanly.
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign trace_gapk_cpu_base = 7'b0;
    assign trace_gapk_irq_take = 1'b0;
    assign trace_gapk_sleep_exit = 1'b0;
`endif
`ifdef FES_DC_LEAN_TELEMETRY
    assign mvc_pc = 32'b0;
    assign mvc_gate = 2'b0;
    assign soul_cpu_sample = 4'b0;
    assign soul_cpu_detail = 3'b0;
`endif
    assign peripheral_restart_pending = 1'b0;
    assign peripheral_restart = 1'b0;
    assign sleeping = 1'b0;
    assign standby_wake = 1'b0;
    assign nmi_ack = 1'b0;
    assign irq_ack = irq_ack_reg;
    assign mem_lock = 1'b0;
    assign mem_read_line = 1'b0;
    assign mem_preview = 15'b0;
    assign mem_victim = 224'b0;
    assign retired = 1'b0;
    assign retired_pc = 32'b0;
    assign fault = 4'b0;
    assign fault_pc = 32'b0;

    // Encode winner priority 0..15 from thermometer mask irq_above_mask[14:0],
    // where bit k means winner.level > k.
    logic [3:0] highest_irq_level;
    always_comb begin
        highest_irq_level = 4'd0;
        for (int i = 0; i < 15; i++) begin
            if (irq_above_mask[i])
                highest_irq_level = i[3:0] + 4'd1;
        end
    end

    wire irq_pending = |irq_above_mask[14:0];
    wire busy = (state != IDLE) || sq_draining;
    wire [31:0] status_word = {
        4'b0,
        irq_event,
        highest_irq_level,
        9'b0,
        irq_pending,
        err_reg,
        busy
    };
    assign bridge_status = status_word;

    // Combinational byte-lane mask and write data for single transactions.
    logic [3:0]  single_mask;
    logic [31:0] single_wdata;
    always_comb begin
        unique case (bus_size)
            2'd0: begin
                single_mask = 4'b0001 << bus_addr[1:0];
                single_wdata = {4{bus_wdata[7:0]}};
            end
            2'd1: begin
                single_mask = bus_addr[1] ? 4'b1100 : 4'b0011;
                single_wdata = {2{bus_wdata[15:0]}};
            end
            default: begin
                single_mask = 4'b1111;
                single_wdata = bus_wdata;
            end
        endcase
    end

    // Right-align read payload according to bus_size and bus_addr[1:0].
    logic [31:0] aligned_rdata;
    always_comb begin
        unique case (bus_size)
            2'd0: aligned_rdata = (mem_rdata >> {bus_addr[1:0], 3'b000}) & 32'h0000_00ff;
            2'd1: aligned_rdata = (mem_rdata >> {bus_addr[1], 4'b0000}) & 32'h0000_ffff;
            default: aligned_rdata = mem_rdata;
        endcase
    end

    wire ta_sq_target = POST_TA_SQ && (sq_line[28:23] == 6'h20 || sq_line[28:23] == 6'h24);

    // Combinational tap read keeps bus_mux autonomous POST feeding valid in IDLE.
    assign sq_tap_data = sq_buf[sq_tap_index[2:0]];

    assign mem_valid = !reset && (state == BUS_SEND || state == SQ_SEND);
    assign mem_sq = (state == SQ_SEND);
    assign mem_addr = (state == SQ_SEND) ? {3'b0, sq_line, sq_word, 2'b00} : bus_addr;
    assign mem_rmask = (state == BUS_SEND && !bus_is_write) ? single_mask : 4'b0;
    assign mem_wstrb = (state == SQ_SEND) ? 4'hf :
                       (state == BUS_SEND && bus_is_write) ? single_mask : 4'b0;
    assign mem_wdata = (state == SQ_SEND) ? sq_buf[sq_word] : single_wdata;

    // Must match fes_sh7091.sv's Verilator assertion on cpu_io_page.
    assign mem_io_page = (&mem_addr[31:24]) && (~|mem_addr[17:12]);

    // Combinational register read mux registered on bridge_read.
    logic [31:0] read_mux;
    always_comb begin
        if (bridge_addr >= 6'h08 && bridge_addr <= 6'h0f) begin
            read_mux = sq_buf[bridge_addr[2:0]];
        end else begin
            unique case (bridge_addr)
                REG_ADDR:     read_mux = bus_addr;
                REG_WDATA:    read_mux = bus_wdata;
                REG_CTRL:     read_mux = {28'b0, bus_size, bus_is_write, busy};
                REG_RDATA:    read_mux = rdata_reg;
                REG_STATUS:   read_mux = status_word;
                REG_CYCLE_LO: read_mux = cycle_counter[31:0];
                REG_CYCLE_HI: read_mux = cycle_counter[63:32];
                default:      read_mux = 32'b0;
            endcase
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            bus_addr <= 32'b0;
            bus_wdata <= 32'b0;
            bus_size <= 2'd2;
            bus_is_write <= 1'b0;
            rdata_reg <= 32'b0;
            cycle_counter <= 64'b0;
            sq_line <= 24'b0;
            sq_word <= 3'd0;
            irq_ack_reg <= 1'b0;
            err_reg <= 1'b0;
            bridge_rdata <= 32'b0;
            bridge_rvalid <= 1'b0;
            for (int i = 0; i < 8; i++)
                sq_buf[i] <= 32'b0;
        end else begin
            cycle_counter <= cycle_counter + 64'd1;
            irq_ack_reg <= 1'b0;
            bridge_rvalid <= bridge_read;
            if (bridge_read)
                bridge_rdata <= read_mux;

            if (bridge_write) begin
                if (bridge_addr >= 6'h08 && bridge_addr <= 6'h0f) begin
                    if (state != SQ_SEND && !sq_draining)
                        sq_buf[bridge_addr[2:0]] <= bridge_wdata;
                end else begin
                    unique case (bridge_addr)
                        REG_ADDR:  if (!busy) bus_addr <= bridge_wdata;
                        REG_WDATA: if (!busy) bus_wdata <= bridge_wdata;
                        REG_CTRL: begin
                            if (bridge_wdata[0] && !busy) begin
                                bus_is_write <= bridge_wdata[1];
                                bus_size <= bridge_wdata[3:2];
                                err_reg <= 1'b0;
                                state <= BUS_SEND;
                            end
                        end
                        REG_SQ_FLUSH: begin
                            if (!busy) begin
                                sq_line <= bus_addr[28:5];
                                sq_word <= 3'd0;
                                err_reg <= 1'b0;
                                state <= SQ_SEND;
                            end
                        end
                        REG_IRQ_ACK: begin
                            if (bridge_wdata[0])
                                irq_ack_reg <= 1'b1;
                        end
                        default: ;
                    endcase
                end
            end

            unique case (state)
                IDLE: ;
                BUS_SEND: if (mem_ready) begin
                    if (bus_is_write)
                        state <= IDLE;
                    else
                        state <= BUS_WAIT;
                end
                BUS_WAIT: if (mem_rvalid) begin
                    rdata_reg <= aligned_rdata;
                    state <= IDLE;
                end
                SQ_SEND: begin
                    if (ta_sq_target) begin
                        if (mem_ready)
                            state <= IDLE;
                    end else if (mem_sq_ready) begin
                        if (sq_word == 3'd7)
                            state <= IDLE;
                        else
                            sq_word <= sq_word + 3'd1;
                    end
                end
            endcase
        end
    end
endmodule
