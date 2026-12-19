// SPDX-License-Identifier: MIT
// NS16550A-compatible COM1 UART (3F8h-3FFh, IRQ 4) for fes.pc386.
//
// Logic-only 16-byte RX and TX FIFOs (zero M10K blocks). An internal
// 115,200 Hz baud base is derived exactly from the 1 MHz us_tick
// (1,000,000 * 72 / 625 = 115,200 Hz). External serial/modem pins are
// provided for future host bridges and testbenches; internal loopback
// (MCR[4]) routes TX output and modem control outputs back to RX and MSR.
module pc386_uart #(
    parameter integer US_N = 1,
    parameter integer US_D = 100
) (
    input  wire       clk,
    input  wire       reset,
    input  wire       access,
    input  wire       write,
    input  wire [2:0] address,
    input  wire [7:0] wdata,
    output reg  [7:0] rdata,
    output wire       irq,
    // External serial/modem side
    input  wire       rx_valid,
    input  wire [7:0] rx_byte,
    input  wire       cts_in, dsr_in, ri_in, dcd_in,
    output reg        tx_valid,
    output reg  [7:0] tx_byte,
    output wire       dtr_out,
    output wire       rts_out
);
    // ---- Time base: 1 MHz -> exact 115,200 Hz (72/625) ---------------------
    wire us_tick;
    pc386_rate #(.N(US_N), .D(US_D)) us_rate (.clk(clk), .reset(reset), .tick(us_tick));

    reg [9:0] baud_acc;
    wire [10:0] baud_sum = {1'b0, baud_acc} + 11'd72;
    wire baud_base_tick = us_tick && (baud_sum >= 11'd625);

    reg [7:0] dll, dlm;
    reg [15:0] baud_cnt;
    wire bit_tick = baud_base_tick && (baud_cnt == 16'd0);

    // ---- Registers ----------------------------------------------------------
    reg [3:0] ier;
    reg [7:0] lcr;
    reg [4:0] mcr;
    reg [7:0] scr;
    reg       fcr_en;
    reg [1:0] fcr_trig;

    reg       lsr_oe;
    reg       rx_head_err_acked;
    reg       thre_ip;

    reg       dcts, ddsr, teri, ddcd;
    reg       prev_cts, prev_dsr, prev_ri, prev_dcd;

    // 16-entry FIFOs, mapped to flip-flops by Yosys memory_map (zero M10K blocks).
    // Omit ramstyle so memory_map flattens the reset loop and write ports cleanly.
    reg [10:0] rx_fifo [0:15];
    reg [7:0]  tx_fifo [0:15];
    reg [3:0] rx_rptr, rx_wptr;
    reg [4:0] rx_count, rx_err_count;
    reg [3:0] tx_rptr, tx_wptr;
    reg [4:0] tx_count;

    reg       tx_active;
    reg       tx_loop_latched;
    reg [3:0] tx_bits_left;
    reg [7:0] tx_shift_data;

    reg [5:0] rx_to_cnt;
    reg       rx_timeout;

    // ---- Register access strobes --------------------------------------------
    wire rd_rbr = access && !write && (address == 3'd0) && !lcr[7];
    wire wr_thr = access &&  write && (address == 3'd0) && !lcr[7];
    wire wr_dll = access &&  write && (address == 3'd0) &&  lcr[7];
    wire wr_ier = access &&  write && (address == 3'd1) && !lcr[7];
    wire wr_dlm = access &&  write && (address == 3'd1) &&  lcr[7];
    wire rd_iir = access && !write && (address == 3'd2);
    wire wr_fcr = access &&  write && (address == 3'd2);
    wire wr_lcr = access &&  write && (address == 3'd3);
    wire wr_mcr = access &&  write && (address == 3'd4);
    wire rd_lsr = access && !write && (address == 3'd5);
    wire rd_msr = access && !write && (address == 3'd6);
    wire wr_scr = access &&  write && (address == 3'd7);

    wire fcr_toggle = wr_fcr && (wdata[0] != fcr_en);
    wire rx_clr = fcr_toggle || (wr_fcr && wdata[0] && wdata[1]);
    wire tx_clr = fcr_toggle || (wr_fcr && wdata[0] && wdata[2]);

    // ---- Word format --------------------------------------------------------
    reg [7:0] word_mask;
    always @* begin
        case (lcr[1:0])
            2'd0: word_mask = 8'h1f;
            2'd1: word_mask = 8'h3f;
            2'd2: word_mask = 8'h7f;
            2'd3: word_mask = 8'hff;
        endcase
    end
    wire [3:0] frame_bits = 4'd6 + {2'b00, lcr[1:0]} + {3'b000, lcr[3]} + (lcr[2] ? 4'd2 : 4'd1);

    // ---- Modem lines (loopback maps MCR[1,0,2,3] -> CTS, DSR, RI, DCD) ------
    assign dtr_out = mcr[4] ? 1'b0 : mcr[0];
    assign rts_out = mcr[4] ? 1'b0 : mcr[1];

    wire eff_cts = mcr[4] ? mcr[1] : cts_in;
    wire eff_dsr = mcr[4] ? mcr[0] : dsr_in;
    wire eff_ri  = mcr[4] ? mcr[2] : ri_in;
    wire eff_dcd = mcr[4] ? mcr[3] : dcd_in;

    wire cts_edge = eff_cts != prev_cts;
    wire dsr_edge = eff_dsr != prev_dsr;
    wire ri_edge  = prev_ri && !eff_ri;
    wire dcd_edge = eff_dcd != prev_dcd;

    // ---- RX/TX status, LSR, MSR, IIR ----------------------------------------
    wire [4:0] rx_trigger = !fcr_en ? 5'd1 :
                            (fcr_trig == 2'd0) ? 5'd1 :
                            (fcr_trig == 2'd1) ? 5'd4 :
                            (fcr_trig == 2'd2) ? 5'd8 : 5'd14;

    wire [10:0] head_entry = rx_fifo[rx_rptr];
    wire head_has_err = (rx_count != 5'd0) && (|head_entry[10:8]);
    wire lsr_pe = (rx_count != 5'd0) && !rx_head_err_acked && head_entry[8];
    wire lsr_fe = (rx_count != 5'd0) && !rx_head_err_acked && head_entry[9];
    wire lsr_bi = (rx_count != 5'd0) && !rx_head_err_acked && head_entry[10];
    wire lsr_rxfe = fcr_en && (rx_err_count > ((head_has_err && rx_head_err_acked) ? 5'd1 : 5'd0));
    wire lsr_thre = (tx_count == 5'd0);
    wire lsr_temt = (tx_count == 5'd0) && !tx_active;
    wire [7:0] lsr = {lsr_rxfe, lsr_temt, lsr_thre, lsr_bi, lsr_fe, lsr_pe, lsr_oe, (rx_count != 5'd0)};
    wire [7:0] msr = {eff_dcd, eff_ri, eff_dsr, eff_cts, ddcd, teri, ddsr, dcts};

    wire int_rls  = ier[2] && (lsr_oe || lsr_pe || lsr_fe || lsr_bi);
    wire int_rda  = ier[0] && (rx_count >= rx_trigger);
    wire int_cti  = ier[0] && fcr_en && rx_timeout;
    wire int_thre = ier[1] && thre_ip;
    wire int_ms   = ier[3] && (ddcd || teri || ddsr || dcts);

    wire [3:0] iid = int_rls  ? 4'h6 :
                     int_rda  ? 4'h4 :
                     int_cti  ? 4'hc :
                     int_thre ? 4'h2 :
                     int_ms   ? 4'h0 : 4'h1;
    wire [7:0] iir = {fcr_en, fcr_en, 2'b00, iid};

    assign irq = mcr[3] && (iid != 4'h1);

    always @* begin
        case (address)
            3'd0: rdata = lcr[7] ? dll : ((rx_count != 5'd0) ? head_entry[7:0] : 8'h00);
            3'd1: rdata = lcr[7] ? dlm : {4'b0000, ier};
            3'd2: rdata = iir;
            3'd3: rdata = lcr;
            3'd4: rdata = {3'b000, mcr};
            3'd5: rdata = lsr;
            3'd6: rdata = msr;
            3'd7: rdata = scr;
        endcase
    end

    // ---- Combinational push/pop helpers -------------------------------------
    wire break_pulse  = wr_lcr && wdata[6] && !lcr[6] && mcr[4];
    wire tx_done      = tx_active && bit_tick && (tx_bits_left <= 4'd1);
    wire tx_done_loop = tx_done && tx_loop_latched;
    wire ext_rx_push  = !mcr[4] && rx_valid;

    wire rx_pop  = rd_rbr && (rx_count != 5'd0) && !rx_clr;
    wire rx_push = (break_pulse || tx_done_loop || ext_rx_push) && !rx_clr;
    wire [10:0] rx_push_entry = break_pulse  ? {1'b1, 1'b0, 1'b0, 8'h00} :
                                tx_done_loop ? {3'b000, tx_shift_data} :
                                               {3'b000, rx_byte & word_mask};
    wire rx_push_has_err = |rx_push_entry[10:8];
    wire [4:0] rx_after_pop = rx_count - {4'd0, rx_pop};
    wire [4:0] rx_err_after_pop = rx_err_count - {4'd0, rx_pop && head_has_err};

    wire tx_pop = !tx_active && (tx_count != 5'd0) && !tx_clr;
    wire [4:0] tx_after_pop = tx_count - {4'd0, tx_pop};
    wire tx_push_fit = fcr_en ? (tx_after_pop < 5'd16) : (tx_after_pop == 5'd0);
    wire tx_push = wr_thr && !tx_clr;

    wire [7:0] dll_next = wr_dll ? wdata : dll;
    wire [7:0] dlm_next = wr_dlm ? wdata : dlm;
    wire [15:0] div_next = {dlm_next, dll_next};
    wire [15:0] div_cur  = {dlm, dll};
    wire [15:0] div_next_reload = (div_next == 16'd0) ? 16'hffff : (div_next - 16'd1);
    wire [15:0] div_cur_reload  = (div_cur  == 16'd0) ? 16'hffff : (div_cur  - 16'd1);

    // ---- Sequential state ---------------------------------------------------
    integer i;
    always @(posedge clk) begin
        tx_valid <= 1'b0;
        if (reset) begin
            baud_acc <= 10'd0;
            dll <= 8'h0c;
            dlm <= 8'h00;
            baud_cnt <= 16'd11;
            ier <= 4'd0;
            lcr <= 8'd0;
            mcr <= 5'd0;
            scr <= 8'd0;
            fcr_en <= 1'b0;
            fcr_trig <= 2'd0;
            lsr_oe <= 1'b0;
            rx_head_err_acked <= 1'b0;
            thre_ip <= 1'b0;
            dcts <= 1'b0;
            ddsr <= 1'b0;
            teri <= 1'b0;
            ddcd <= 1'b0;
            prev_cts <= 1'b0;
            prev_dsr <= 1'b0;
            prev_ri  <= 1'b0;
            prev_dcd <= 1'b0;
            rx_rptr <= 4'd0;
            rx_wptr <= 4'd0;
            rx_count <= 5'd0;
            rx_err_count <= 5'd0;
            tx_rptr <= 4'd0;
            tx_wptr <= 4'd0;
            tx_count <= 5'd0;
            tx_active <= 1'b0;
            tx_loop_latched <= 1'b0;
            tx_bits_left <= 4'd0;
            tx_shift_data <= 8'd0;
            tx_byte <= 8'd0;
            rx_to_cnt <= 6'd0;
            rx_timeout <= 1'b0;
            for (i = 0; i < 16; i = i + 1) begin
                rx_fifo[i] <= 11'd0;
                tx_fifo[i] <= 8'd0;
            end
        end else begin
            // Baud base accumulator and divisor counter
            if (us_tick)
                baud_acc <= (baud_sum >= 11'd625) ? (baud_sum[9:0] - 10'd625) : baud_sum[9:0];

            if (wr_dll) dll <= wdata;
            if (wr_dlm) dlm <= wdata;

            if (wr_dll || wr_dlm)
                baud_cnt <= div_next_reload;
            else if (baud_base_tick)
                baud_cnt <= (baud_cnt == 16'd0) ? div_cur_reload : (baud_cnt - 16'd1);

            // Standard registers
            if (wr_ier) ier <= wdata[3:0];
            if (wr_lcr) lcr <= wdata;
            if (wr_mcr) mcr <= wdata[4:0];
            if (wr_scr) scr <= wdata;

            if (wr_fcr) begin
                fcr_en <= wdata[0];
                if (wdata[0]) fcr_trig <= wdata[7:6];
            end

            // Modem status delta tracking
            prev_cts <= eff_cts;
            prev_dsr <= eff_dsr;
            prev_ri  <= eff_ri;
            prev_dcd <= eff_dcd;

            if (rd_msr) begin
                dcts <= cts_edge;
                ddsr <= dsr_edge;
                teri <= ri_edge;
                ddcd <= dcd_edge;
            end else begin
                if (cts_edge) dcts <= 1'b1;
                if (dsr_edge) ddsr <= 1'b1;
                if (ri_edge)  teri <= 1'b1;
                if (dcd_edge) ddcd <= 1'b1;
            end

            // Line status overrun / head error acknowledge default updates
            if (rd_lsr) begin
                lsr_oe <= 1'b0;
                rx_head_err_acked <= (rx_count != 5'd0) && !rx_clr;
            end

            // ---- RX FIFO and Character Timeout -------------------------------
            if (rx_clr) begin
                rx_rptr <= 4'd0;
                rx_wptr <= 4'd0;
                rx_count <= 5'd0;
                rx_err_count <= 5'd0;
                rx_head_err_acked <= 1'b0;
                rx_to_cnt <= 6'd0;
                rx_timeout <= 1'b0;
            end else begin
                if (fcr_en) begin
                    if (rx_pop) begin
                        rx_rptr <= rx_rptr + 4'd1;
                        rx_head_err_acked <= 1'b0;
                    end
                    if (rx_push) begin
                        if (rx_after_pop < 5'd16) begin
                            rx_fifo[rx_wptr] <= rx_push_entry;
                            rx_wptr <= rx_wptr + 4'd1;
                            rx_count <= rx_after_pop + 5'd1;
                            rx_err_count <= rx_err_after_pop + {4'd0, rx_push_has_err};
                        end else begin
                            lsr_oe <= 1'b1;
                            rx_count <= rx_after_pop;
                            rx_err_count <= rx_err_after_pop;
                        end
                    end else begin
                        rx_count <= rx_after_pop;
                        rx_err_count <= rx_err_after_pop;
                    end
                end else begin
                    // Non-FIFO (16450) mode: 1-byte buffer at rx_rptr
                    if (rx_push) begin
                        if (rx_count != 5'd0 && !rx_pop) lsr_oe <= 1'b1;
                        rx_fifo[rx_rptr] <= rx_push_entry;
                        rx_count <= 5'd1;
                        rx_err_count <= {4'd0, rx_push_has_err};
                        rx_head_err_acked <= 1'b0;
                    end else if (rx_pop) begin
                        rx_count <= 5'd0;
                        rx_err_count <= 5'd0;
                        rx_head_err_acked <= 1'b0;
                    end
                end

                // RX Character Timeout (4 character times without push or pop)
                if (!fcr_en || rx_pop || rx_push || (rx_count == 5'd0)) begin
                    rx_to_cnt <= 6'd0;
                    rx_timeout <= 1'b0;
                end else if (bit_tick) begin
                    if (rx_to_cnt + 6'd1 >= {frame_bits, 2'b00})
                        rx_timeout <= 1'b1;
                    else
                        rx_to_cnt <= rx_to_cnt + 6'd1;
                end
            end

            // ---- TX FIFO and shifter -----------------------------------------
            if (tx_clr) begin
                tx_rptr <= 4'd0;
                tx_wptr <= 4'd0;
                tx_count <= 5'd0;
                if (tx_count != 5'd0) thre_ip <= 1'b1;
                else if (wr_ier && wdata[1] && !ier[1]) thre_ip <= 1'b1;
                else if (rd_iir && (iid == 4'h2)) thre_ip <= 1'b0;
            end else begin
                if (tx_pop) begin
                    tx_shift_data <= tx_fifo[tx_rptr] & word_mask;
                    tx_active <= 1'b1;
                    tx_loop_latched <= mcr[4];
                    tx_bits_left <= frame_bits;
                    tx_rptr <= tx_rptr + 4'd1;
                end

                if (tx_push) begin
                    if (fcr_en) begin
                        if (tx_push_fit) begin
                            tx_fifo[tx_wptr] <= wdata;
                            tx_wptr <= tx_wptr + 4'd1;
                            tx_count <= tx_after_pop + 5'd1;
                        end else begin
                            tx_count <= tx_after_pop;
                        end
                    end else begin
                        // Non-FIFO (16450) mode: overwrite holding byte if occupied,
                        // accounting for a simultaneous pop advancing tx_rptr.
                        tx_fifo[tx_pop ? (tx_rptr + 4'd1) : tx_rptr] <= wdata;
                        tx_wptr <= tx_pop ? (tx_rptr + 4'd2) : (tx_rptr + 4'd1);
                        tx_count <= 5'd1;
                    end
                end else begin
                    tx_count <= tx_after_pop;
                end

                // THRE interrupt pending flag
                if (tx_push) begin
                    thre_ip <= 1'b0;
                end else if (tx_pop && (tx_after_pop == 5'd0)) begin
                    thre_ip <= 1'b1;
                end else if (wr_ier && wdata[1] && !ier[1] && (tx_count == 5'd0)) begin
                    thre_ip <= 1'b1;
                end else if (rd_iir && (iid == 4'h2)) begin
                    thre_ip <= 1'b0;
                end
            end

            // Shifter tick (runs independently of tx_clr once loaded)
            if (tx_active && bit_tick) begin
                if (tx_bits_left <= 4'd1) begin
                    tx_active <= 1'b0;
                    if (!tx_loop_latched) begin
                        tx_valid <= 1'b1;
                        tx_byte <= tx_shift_data;
                    end
                end else begin
                    tx_bits_left <= tx_bits_left - 4'd1;
                end
            end
        end
    end
endmodule
