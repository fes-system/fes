// AICA's battery-domain counter counts seconds since 1950-01-01.
// By default, FPGA configuration models an empty battery. System reset only locks writes.
module fes_aica_rtc #(
    parameter logic [31:0] POWER_ON_SECONDS = 0
) (
    input logic clk, reset, rtc_tick,
    input logic valid, write,
    input logic [28:2] address,
    input logic [3:0] mask,
    input logic [31:0] wdata,
    output logic selected,
    output logic [31:0] rdata
);
    localparam logic [28:2] HIGH = 27'h01c4000,
                            LOW  = HIGH + 1, CONTROL = LOW + 1;
    logic [31:0] seconds = POWER_ON_SECONDS;
    logic [14:0] divider = 0;
    logic unlocked;
    logic set_time;

    assign selected = address inside {HIGH, LOW, CONTROL};
    assign set_time = !reset && valid && write && unlocked &&
                      address inside {HIGH, LOW} && |mask[1:0];
    assign rdata = address == HIGH ? {16'd0, seconds[31:16]} :
                   address == LOW ? {16'd0, seconds[15:0]} : 32'd0;

    always_ff @(posedge clk) begin
        if (reset)
            unlocked <= 0;
        else if (valid && write && address == CONTROL && mask[0])
            unlocked <= wdata[0];
        else if (set_time && address == HIGH)
            unlocked <= 0;

        if (set_time) begin
            divider <= 0;
            for (int lane = 0; lane < 2; lane++) begin
                if (mask[lane]) begin
                    if (address == HIGH)
                        seconds[16+8*lane+:8] <= wdata[8*lane+:8];
                    else
                        seconds[8*lane+:8] <= wdata[8*lane+:8];
                end
            end
        end else if (rtc_tick) begin
            divider <= divider + 1'b1;
            if (&divider)
                seconds <= seconds + 1'b1;
        end
    end
endmodule
