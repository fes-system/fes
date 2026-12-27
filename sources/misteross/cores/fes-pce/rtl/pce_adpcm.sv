// SPDX-License-Identifier: GPL-2.0-or-later
// PC Engine CD ADPCM RAM, host port and 4-bit differential decoder.
// The RAM has independent synchronous read and write ports. Resetting the
// decoder never erases sample data. See CD.md for the register model.
module pce_adpcm (
    input  logic clk, reset, ce,
    input  logic sel, we,
    input  logic [3:0] addr,
    input  logic [7:0] wdata,
    output logic [7:0] rdata,
    input  logic dma_push,
    input  logic [7:0] dma_data,
    output logic dma_ready,
    output logic half_irq, end_irq,
    output logic signed [15:0] audio
);
    logic [7:0] ram [0:65535];
    logic [15:0] latch_addr, wr_ptr, rd_ptr, next_rd;
    logic [16:0] length;
    logic [7:0] control, read_buf, fetched;
    logic [5:0] wr_wait, rd_wait;
    logic [3:0] speed, prescale;
    logic [24:0] fraction;
    logic playing, low_nibble, final_sample;
    logic [3:0] saved_low;
    logic signed [11:0] predictor;
    logic [5:0] step_index;

    wire port_read = sel && !we && addr == 4'ha;
    wire port_write = sel && we && addr == 4'ha;
    wire set_control = sel && we && addr == 4'hd;
    wire soft_reset = set_control && wdata[7];
    assign dma_ready = wr_wait == 0 && !control[7] &&
                       !port_write && !port_read && !set_control;
    wire push = (port_write && !control[7]) || dma_push;
    wire fetch = port_read && !control[7];

    // Accumulate at 32 kHz. A period lasts (16 - speed) ticks.
    localparam logic [24:0] MASTER = 25'd21477270;
    wire tick = ce && fraction >= MASTER - 25'd32000;
    wire sample_tick = tick && prescale == 0;
    wire decode = playing && sample_tick && !set_control && !fetch;
    wire pop = fetch || (decode && low_nibble);
    wire load_rd = set_control && wdata[3] && !control[3];
    wire load_wr = set_control && wdata[1] && !control[1];

    // A read of $180A returns the last completed fetch. Issue the next
    // synchronous RAM read early so a burst can still retire a byte/clock.
    always_comb begin
        next_rd = rd_ptr;
        if (pop)
            next_rd = rd_ptr + 16'd1;
        if (load_rd)
            next_rd = latch_addr - {15'b0, !wdata[2]};
        if (reset || soft_reset)
            next_rd = 0;
    end
    always_ff @(posedge clk) begin
        if (!reset && push)
            ram[wr_ptr] <= dma_push ? dma_data : wdata;
        fetched <= ram[next_rd];
        rd_ptr <= next_rd;
    end

    // OKI step size = floor(16 * 1.1^index). Only integer shifts enter
    // the predictor. Rounding each term separately matters at small steps.
    function automatic logic [11:0] step_size(input logic [5:0] index);
        case (index)
            6'd0: step_size = 12'd16;
            6'd1: step_size = 12'd17;
            6'd2: step_size = 12'd19;
            6'd3: step_size = 12'd21;
            6'd4: step_size = 12'd23;
            6'd5: step_size = 12'd25;
            6'd6: step_size = 12'd28;
            6'd7: step_size = 12'd31;
            6'd8: step_size = 12'd34;
            6'd9: step_size = 12'd37;
            6'd10: step_size = 12'd41;
            6'd11: step_size = 12'd45;
            6'd12: step_size = 12'd50;
            6'd13: step_size = 12'd55;
            6'd14: step_size = 12'd60;
            6'd15: step_size = 12'd66;
            6'd16: step_size = 12'd73;
            6'd17: step_size = 12'd80;
            6'd18: step_size = 12'd88;
            6'd19: step_size = 12'd97;
            6'd20: step_size = 12'd107;
            6'd21: step_size = 12'd118;
            6'd22: step_size = 12'd130;
            6'd23: step_size = 12'd143;
            6'd24: step_size = 12'd157;
            6'd25: step_size = 12'd173;
            6'd26: step_size = 12'd190;
            6'd27: step_size = 12'd209;
            6'd28: step_size = 12'd230;
            6'd29: step_size = 12'd253;
            6'd30: step_size = 12'd279;
            6'd31: step_size = 12'd307;
            6'd32: step_size = 12'd337;
            6'd33: step_size = 12'd371;
            6'd34: step_size = 12'd408;
            6'd35: step_size = 12'd449;
            6'd36: step_size = 12'd494;
            6'd37: step_size = 12'd544;
            6'd38: step_size = 12'd598;
            6'd39: step_size = 12'd658;
            6'd40: step_size = 12'd724;
            6'd41: step_size = 12'd796;
            6'd42: step_size = 12'd876;
            6'd43: step_size = 12'd963;
            6'd44: step_size = 12'd1060;
            6'd45: step_size = 12'd1166;
            6'd46: step_size = 12'd1282;
            6'd47: step_size = 12'd1411;
            6'd48: step_size = 12'd1552;
            default: step_size = 12'd1552;
        endcase
    endfunction

    wire [3:0] code = low_nibble ? saved_low : fetched[7:4];
    wire [11:0] step = step_size(step_index);
    wire [11:0] delta = (step >> 3) + (code[0] ? step >> 2 : 12'd0)
                      + (code[1] ? step >> 1 : 12'd0) + (code[2] ? step : 12'd0);
    wire signed [13:0] diff = $signed({2'b00, delta});
    wire signed [13:0] decoded = {{2{predictor[11]}}, predictor} +
                                 (code[3] ? -diff : diff);
    wire [5:0] raised_index = step_index + {3'b0, code[1:0], 1'b0} + 6'd2;
    assign half_irq = playing && length <= 17'd32768 && !end_irq;
    assign audio = (playing || final_sample) ? {predictor, 4'b0} : 16'sd0;

    always_comb begin
        case (addr)
            4'ha: rdata = read_buf;
            4'hc: rdata = {|rd_wait, 3'b000, playing, |wr_wait, 1'b0, !playing};
            4'hd: rdata = control;
            default: rdata = 8'hff;
        endcase
    end

    always_ff @(posedge clk) begin
        if (reset || soft_reset) begin
            wr_ptr <= 0;
            latch_addr <= 0;
            length <= 0;
            control <= reset ? 8'h00 : 8'h80;
            wr_wait <= 0;
            rd_wait <= 0;
            if (reset) begin
                read_buf <= 0;
                speed <= 0;
            end
            playing <= 0;
            end_irq <= 0;
            fraction <= 0;
            prescale <= 0;
            low_nibble <= 0;
            saved_low <= 0;
            predictor <= 0;
            step_index <= 0;
            final_sample <= 0;
        end else begin
            if (sel && we) begin
                case (addr)
                    4'h8: latch_addr[7:0] <= wdata;
                    4'h9: latch_addr[15:8] <= wdata;
                    4'he: speed <= wdata[3:0];
                    default: ;
                endcase
            end

            if (ce) begin
                if (wr_wait != 0) wr_wait <= wr_wait - 1'b1;
                if (rd_wait != 0) rd_wait <= rd_wait - 1'b1;
                fraction <= fraction + 25'd32000 - (tick ? MASTER : 25'd0);
                if (tick)
                    prescale <= sample_tick ? ~speed : prescale - 1'b1;
                if (sample_tick)
                    final_sample <= 0;
            end
            if (push) begin
                wr_wait <= 6'd33;
                wr_ptr <= wr_ptr + 16'd1;
                end_irq <= 0;
            end
            if (fetch) begin
                rd_wait <= 6'd57;
                read_buf <= fetched;
            end

            // Concurrent DMA and playback leave the byte count unchanged.
            if (push && !pop && length < 17'd65536)
                length <= length + 1'b1;
            if (pop && !push && length != 0)
                length <= length - 1'b1;

            if (decode) begin
                if (!low_nibble) saved_low <= fetched[3:0];
                low_nibble <= !low_nibble;
                if (decoded > 14'sd2047)
                    predictor <= 12'sh7ff;
                else if (decoded < -14'sd2048)
                    predictor <= 12'sh800;
                else
                    predictor <= decoded[11:0];
                if (code[2])
                    step_index <= raised_index > 48 ? 6'd48 : raised_index;
                else if (step_index != 0)
                    step_index <= step_index - 1'b1;

                if (low_nibble && !push && length == 1) begin
                    end_irq <= 1;
                    if (control[6]) begin
                        playing <= 0;
                        control[5] <= 0;
                        final_sample <= 1;
                    end
                end
            end

            if (set_control) begin
                control <= wdata;
                playing <= wdata[5];
                if (load_wr)
                    wr_ptr <= latch_addr - {15'b0, !wdata[0]};
                if (wdata[4]) begin
                    length <= {latch_addr == 0, latch_addr};
                    end_irq <= 0;
                end
                if (!wdata[5] || !playing) begin
                    end_irq <= 0;
                    low_nibble <= 0;
                    step_index <= 0;
                    predictor <= 0;
                    fraction <= 0;
                    prescale <= ~speed;
                    final_sample <= 0;
                end
            end
        end
    end
endmodule
