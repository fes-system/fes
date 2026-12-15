// SPDX-License-Identifier: GPL-3.0-or-later
// The M48T08 TIMEKEEPER: 8K bytes of non-volatile RAM whose last eight are
// a clock and calendar. SGS-Thomson M48T08/M48T18 data sheet.
//
// `second` is one clk-wide pulse each second; the part's own 32,768 Hz
// crystal is not here. A read's data and `ack` come the clock after `cs`.
//
// Registers, table 11: h1FF8 control (W, R, sign, calibration), h1FF9
// seconds with ST, h1FFA minutes, h1FFB hours, h1FFC day of the week with
// FT, h1FFD date, h1FFE month, h1FFF year, in BCD.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - A time register written while W is 0 holds the value until the next
//     update replaces it.
//   - ST, FT, the sign and the calibration are taken when written, with W
//     or without. FT and the calibration do nothing here.
//   - The counters wrap as a calendar does whatever is loaded into them;
//     a value outside its range counts up to the next wrap.
//   - Reset does not change the RAM, the time or the control bits. The
//     contents at power-up are the simulator's or the FPGA's initial
//     values: zeros, the oscillator running. The part is shipped stopped.
module cdi_m48t08 (
    input  logic        clk,
    input  logic        second,
    input  logic        cs,
    input  logic        we,
    input  logic [12:0] addr,
    input  logic [7:0]  wdata,
    output logic        ack,
    output logic [7:0]  rdata
);
    logic [7:0] ram [0:8191];
    logic [7:0] ram_q;
    initial for (int n = 0; n < 8192; ++n) ram[n] = 8'd0;

    // 1: seconds ... 7: year, as the addresses' low three bits.
    logic [7:0] count [1:7];               // the clock itself
    logic [7:0] shown [1:7];               // what the registers show
    logic       w_bit, r_bit, sign, stop, ft;
    logic [4:0] calibration;
    initial begin
        for (int n = 1; n < 8; ++n) begin
            count[n] = n >= 4 && n <= 6 ? 8'h01 : 8'h00;
            shown[n] = n >= 4 && n <= 6 ? 8'h01 : 8'h00;
        end
        {w_bit, r_bit, sign, stop, ft} = 5'd0;
        calibration = 5'd0;
    end

    function automatic logic [7:0] bcd_next(input logic [7:0] v);
        return v[3:0] == 4'd9 ? {v[7:4] + 4'd1, 4'd0} : v + 8'd1;
    endfunction

    function automatic logic [7:0] month_days(input logic [7:0] month, input logic tens_odd, input logic [1:0] units);
        // A year is a leap year when it divides by four: 00 is 2000. In BCD
        // that is units 0, 4 or 8 after an even ten, 2 or 6 after an odd one.
        logic leap;
        leap = !units[0] && units[1] == tens_odd;
        case (month)
            8'h02: return leap ? 8'h29 : 8'h28;
            8'h04, 8'h06, 8'h09, 8'h11: return 8'h30;
            default: return 8'h31;
        endcase
    endfunction

    wire is_clock = addr[12:3] == 10'h3ff;
    logic       clock_q;
    logic [2:0] reg_q;
    always_comb begin
        if (!clock_q) rdata = ram_q;
        else case (reg_q)
            3'd0: rdata = {w_bit, r_bit, sign, calibration};
            3'd1: rdata = {stop, shown[1][6:0]};
            3'd4: rdata = {1'b0, ft, 3'd0, shown[4][2:0]};
            default: rdata = shown[reg_q];
        endcase
    end

    always_ff @(posedge clk) begin
        ack <= cs && !ack;
        ram_q <= ram[addr];
        clock_q <= is_clock;
        reg_q <= addr[2:0];
        if (cs && !ack && we && !is_clock) ram[addr] <= wdata;

        if (second && !stop) begin
            // CHOICE: a calendar's wraps, whatever was loaded.
            count[1] <= bcd_next(count[1]);
            if (count[1] == 8'h59) begin
                count[1] <= 8'h00;
                count[2] <= bcd_next(count[2]);
                if (count[2] == 8'h59) begin
                    count[2] <= 8'h00;
                    count[3] <= bcd_next(count[3]);
                    if (count[3] == 8'h23) begin
                        count[3] <= 8'h00;
                        count[4] <= count[4] == 8'h07 ? 8'h01 : count[4] + 8'd1;
                        count[5] <= bcd_next(count[5]);
                        if (count[5] == month_days(count[6], count[7][4], count[7][1:0])) begin
                            count[5] <= 8'h01;
                            count[6] <= bcd_next(count[6]);
                            if (count[6] == 8'h12) begin
                                count[6] <= 8'h01;
                                count[7] <= count[7] == 8'h99 ? 8'h00 : bcd_next(count[7]);
                            end
                        end
                    end
                end
            end
        end
        // All the registers follow the clock together unless R or W holds them.
        if (!r_bit && !w_bit) for (int n = 1; n < 8; ++n) shown[n] <= count[n];

        if (cs && !ack && we && is_clock) begin
            case (addr[2:0])
                3'd0: begin
                    {w_bit, r_bit, sign, calibration} <= wdata;
                    // W falling loads the clock from the registers.
                    if (w_bit && !wdata[7]) for (int n = 1; n < 8; ++n) count[n] <= shown[n];
                end
                3'd1: begin
                    stop <= wdata[7];      // CHOICE: taken with W or without
                    shown[1] <= {1'b0, wdata[6:0]};
                end
                3'd2: shown[2] <= {1'b0, wdata[6:0]};
                3'd3: shown[3] <= {2'b00, wdata[5:0]};
                3'd4: begin
                    ft <= wdata[6];
                    shown[4] <= {5'd0, wdata[2:0]};
                end
                3'd5: shown[5] <= {2'b00, wdata[5:0]};
                3'd6: shown[6] <= {3'b000, wdata[4:0]};
                3'd7: shown[7] <= wdata;
            endcase
        end
    end

    // verilator lint_off UNUSED
    wire unused = &{1'b0, ft, sign, calibration};
    // verilator lint_on UNUSED
endmodule
