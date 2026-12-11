// One time-shared 8x8 multiplier for tile-local ordinary intensity shading.
// Operates before RGB565 packing/dither and does not change destination alpha.
module fes_holly_shadow_scale (
    input  logic clk, reset,
    input  logic in_valid,
    output logic in_ready,
    input  logic [9:0] in_address,
    input  logic [31:0] in_argb,
    input  logic [7:0] in_scale,
    input  logic in_shade,
    output logic out_valid,
    input  logic out_ready,
    output logic [9:0] out_address,
    output logic [31:0] out_argb
);
    typedef enum logic [2:0] {IDLE, BLUE, GREEN, RED, DONE} state_t;
    state_t state;
    logic [7:0] scale, channel;
    (* multstyle = "dsp" *) wire [15:0] product = channel * scale;
    wire [7:0] rounded = 8'((product + 16'd128) >> 8);

    assign out_valid = !reset && state == DONE;
    assign in_ready = !reset && (state == IDLE || (state == DONE && out_ready));
    always_comb case (state)
        BLUE: channel = out_argb[7:0];
        GREEN: channel = out_argb[15:8];
        default: channel = out_argb[23:16];
    endcase

    always_ff @(posedge clk) begin
        if (reset) state <= IDLE;
        else if (in_valid && in_ready) begin
            scale <= in_scale;
            out_address <= in_address;
            out_argb <= in_argb;
            state <= in_shade ? BLUE : DONE;
        end else case (state)
            BLUE: begin out_argb[7:0] <= rounded; state <= GREEN; end
            GREEN: begin out_argb[15:8] <= rounded; state <= RED; end
            RED: begin out_argb[23:16] <= rounded; state <= DONE; end
            DONE: if (out_ready) state <= IDLE;
            default: ;
        endcase
    end

`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        out_valid && !out_ready |=> out_valid && $stable({out_address,out_argb}));
`endif
endmodule
