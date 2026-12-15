// AICA EXTS0/1 feed the DSP unattenuated. Their independent EFSDL/EFPAN
// routes also contribute to the direct bus before mono, MVOL and clipping.
// Run one multiplier during the first slot's scan and configuration cycles.
module fes_aica_cdda (
    input  logic clk, reset, start,
    input  logic [31:0] samples,
    input  logic write, channel,
    input  logic [1:0] lanes,
    input  logic [3:0] level,
    input  logic [4:0] pan,
    output logic [1:0][15:0] exts,
    output logic valid,
    output logic signed [16:0] left, right
);
    typedef enum logic [1:0] {IDLE, GAIN, PAN, ADD} state_t;
    state_t state;
    logic [1:0][8:0] routes, controls;
    logic lane;
    logic signed [15:0] near_q, scaled;

    function automatic logic signed [16:0] gain(input logic [3:0] value);
        case (value)
            0: return 0;      1: return 256;    2: return 362;     3: return 512;
            4: return 724;    5: return 1024;   6: return 1448;    7: return 2048;
            8: return 2896;   9: return 4096;  10: return 5792;   11: return 8192;
           12: return 11585; 13: return 16384; 14: return 23170;  15: return 32768;
            default: return 0;
        endcase
    endfunction

    wire [8:0] route = controls[lane];
    wire signed [15:0] source = state == GAIN ? $signed(exts[lane]) : scaled;
    wire signed [16:0] factor = gain(state == GAIN ? route[8:5] : ~route[3:0]);
    (* multstyle = "dsp" *) wire signed [32:0] product = source * factor;
    wire signed [15:0] l = route[4] ? near_q : scaled;
    wire signed [15:0] r = route[4] ? scaled : near_q;

    always_ff @(posedge clk) begin
        if (reset) begin
            routes <= 0;
            exts <= 0;
            state <= IDLE;
            valid <= 0;
        end else begin
            if (write) begin
                if (lanes[0]) routes[channel][4:0] <= pan;
                if (lanes[1]) routes[channel][8:5] <= level;
            end
            valid <= 0;
            case (state)
                IDLE: if (start) begin
                    controls <= routes;
                    exts <= samples;
                    lane <= 0;
                    left <= 0;
                    right <= 0;
                    state <= GAIN;
                end
                GAIN, PAN: begin
                    // Truncate after each Q15 multiply, including negatives.
                    scaled <= 16'(product >>> 15);
                    near_q <= scaled;
                    state <= state == GAIN ? PAN : ADD;
                end
                ADD: begin
                    left <= left + 17'(l);
                    right <= right + 17'(r);
                    valid <= lane;
                    lane <= 1;
                    state <= lane ? IDLE : GAIN;
                end
            endcase
        end
    end
endmodule
