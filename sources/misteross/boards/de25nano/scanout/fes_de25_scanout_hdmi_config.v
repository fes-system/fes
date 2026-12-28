// SPDX-License-Identifier: GPL-2.0-or-later
// Sets up the board's ADV7513 HDMI transmitter over I2C.
//
// After reset it writes every row of the table below, in order, and raises
// READY. A write that the transmitter does not acknowledge is sent again until
// it is. An interrupt from the transmitter, such as a TV being plugged in,
// lowers READY and starts the table again: the chip forgets most registers
// when it loses the TV. An interrupt during the writes waits for their end.
//
// Its clears are built in logic: Quartus otherwise drives register clears from
// state bits in both polarities, which signoff refuses (LNT-30023).
(* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *)
module fes_de25_scanout_hdmi_config #(
    parameter [10:0] QUARTER = 11'd1250       // 50 MHz cycles in a quarter SCL period: 10 kHz
) (
    input  wire iCLK, iRST_N,
    input  wire HDMI_TX_INT,                  // synchronized, low to interrupt
    input  wire I2C_SDAT_IN,                  // synchronized
    output wire I2C_SCLK,
    inout  wire I2C_SDAT,                     // open drain
    output wire READY
);
    localparam [7:0] DEVICE = 8'h72;
    localparam [5:0] LAST = 6'd32;

    // Register and value. The interrupt flags are cleared first: a TV that
    // arrives later raises them again, and so gets the whole table.
    reg [5:0] row;
    reg [15:0] setting;
    always @* case (row)
        6'd0:  setting = 16'h96f6;  // Clear the interrupt flags
        6'd1:  setting = 16'h9803;  // Fixed value the chip needs
        6'd2:  setting = 16'h0100;  // Audio clock N = 6144, for 48 kHz
        6'd3:  setting = 16'h0218;
        6'd4:  setting = 16'h0300;
        6'd5:  setting = 16'h0b2e;  // Audio clock input
        6'd6:  setting = 16'h0cbc;  // Four I2S inputs
        6'd7:  setting = 16'h1472;  // Audio word length
        6'd8:  setting = 16'h1520;  // 48 kHz audio, RGB 4:4:4 with separate syncs
        6'd9:  setting = 16'h1630;  // Eight bits a colour
        6'd10: setting = 16'h1846;  // No colour conversion
        6'd11: setting = 16'h4080;  // Send general control packets
        6'd12: setting = 16'h4110;  // Power up
        6'd13: setting = 16'h49a8;  // No dither
        6'd14: setting = 16'h5510;  // Picture description: RGB
        6'd15: setting = 16'h5608;  // Picture description: same aspect as the raster
        6'd16: setting = 16'h7307;  // Audio description: eight channels
        6'd17: setting = 16'h761f;  // Audio description: speaker places
        6'd18: setting = 16'h9803;  // Fixed values the chip needs, up to row 27
        6'd19: setting = 16'h9902;
        6'd20: setting = 16'h9ae0;
        6'd21: setting = 16'h9c30;
        6'd22: setting = 16'h9d61;
        6'd23: setting = 16'ha2a4;
        6'd24: setting = 16'ha3a4;
        6'd25: setting = 16'ha504;
        6'd26: setting = 16'hab40;
        6'd27: setting = 16'haf16;  // HDMI rather than DVI
        6'd28: setting = 16'hba60;  // No pixel clock delay
        6'd29: setting = 16'hd1ff;
        6'd30: setting = 16'hde10;
        6'd31: setting = 16'he460;
        default: setting = 16'hfa7d;
    endcase

    // A write takes 29 slots of four quarters: START, three bytes of eight
    // bits and an acknowledge, STOP. SCL is high for the middle two quarters.
    // SDA changes a quarter after SCL falls and is read halfway through the high.
    reg [10:0] divider;
    reg [1:0] quarter;
    reg [4:0] slot;
    reg [26:0] shift;
    reg scl, sda;
    // The signoff review names every register the two input synchronizers feed.
    // Here those are nacked and done. OFF keeps Quartus from counting them as
    // part of those synchronizers, which end before the logic here.
    (* preserve, dont_merge, altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION OFF" *) reg nacked;
    (* preserve, dont_merge, altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION OFF" *) reg done;
    wire tick = divider == QUARTER - 11'd1;
    wire start_slot = slot == 5'd0;
    wire stop_slot = slot == 5'd28;
    wire ack_slot = slot == 5'd9 || slot == 5'd18 || slot == 5'd27;
    wire written = tick && quarter == 2'd3 && stop_slot && !nacked;

    assign I2C_SCLK = scl;
    assign I2C_SDAT = sda ? 1'bz : 1'b0;
    assign READY = done;

    always @(posedge iCLK or negedge iRST_N)
        if (!iRST_N) done <= 1'b0;
        else done <= done ? HDMI_TX_INT : written && row == LAST;

    always @(posedge iCLK or negedge iRST_N)
        if (!iRST_N) nacked <= 1'b0;
        else if (tick && quarter == 2'd2) begin
            if (start_slot) nacked <= 1'b0;
            else if (ack_slot) nacked <= nacked || I2C_SDAT_IN;
        end

    always @(posedge iCLK or negedge iRST_N) begin
        if (!iRST_N) begin
            scl <= 1'b1; sda <= 1'b1; shift <= 27'd0;
            row <= 6'd0; slot <= 5'd0; quarter <= 2'd0; divider <= 11'd0;
        end else if (!done) begin
            divider <= tick ? 11'd0 : divider + 11'd1;
            if (tick) begin
                quarter <= quarter + 2'd1;
                case (quarter)
                    2'd0: begin
                        // The ones leave SDA to the transmitter's acknowledge.
                        // Zeros follow the last one, so STOP starts with SDA low.
                        sda <= start_slot || shift[26];
                        shift <= start_slot ? {DEVICE, 1'b1, setting[15:8], 1'b1, setting[7:0], 1'b1}
                                            : {shift[25:0], 1'b0};
                    end
                    2'd1: scl <= 1'b1;
                    2'd2: if (start_slot || stop_slot) sda <= stop_slot;
                    2'd3:
                        if (!stop_slot) begin scl <= 1'b0; slot <= slot + 5'd1; end
                        else begin
                            slot <= 5'd0;
                            if (written) row <= row == LAST ? 6'd0 : row + 6'd1;
                        end
                endcase
            end
        end
    end
endmodule
