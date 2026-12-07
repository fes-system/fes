// Evaluate perspective planes at the midpoint of an opaque span. Send W, U*W and V*W and
// their one-screen-pixel derivatives to the division-free LOD metric.
module fes_holly_mip_planes (
    input logic clk, reset, valid,
    input logic [4:0] span_dx,
    input logic signed [2:0][46:0] edge_start, edge_dx, edge_dy,
    input logic [2:0][23:0] z,
    input logic signed [2:0][17:0] u, v,
    input logic [2:0] tag, size,
    input logic [3:0] bias,
    output logic out_valid,
    output logic [2:0] out_tag, out_size,
    output logic [3:0] out_bias,
    output logic signed [7:0] w_exponent, uv_exponent,
    output logic signed [17:0] ww, wx, wy, uu, ux, uy, vv, vx, vy
);
    typedef logic signed [48:0] edge_t;
    typedef logic signed [46:0] sum_t;
    typedef logic signed [17:0] mant_t;
    typedef struct packed {
        logic [2:0] tag, size;
        logic [3:0] bias;
    } descriptor_t;
    typedef struct packed {
        logic signed [2:0][17:0] u, v;
        logic [2:0][15:0] z;
        descriptor_t desc;
    } inputs_t;

    function automatic logic [48:0] magnitude(input edge_t value);
        return $unsigned(value[48] ? -value : value);
    endfunction
    function automatic logic [5:0] shift_for_16(input logic [48:0] values);
        logic [5:0] shift;
        shift = 0;
        for (int i=16;i<49;i++) if (values[i]) shift = 6'(i-15);
        return shift;
    endfunction
    function automatic mant_t resize(input edge_t value, input logic [5:0] shift);
        logic [48:0] abs_value;
        logic [18:0] window;
        mant_t scaled;
        abs_value = magnitude(value);
        if (shift == 0) scaled = mant_t'(abs_value);
        else begin
            window = 19'(abs_value >> (shift-1'b1));
            scaled = mant_t'(window[18:1]) + mant_t'(window[0]);
        end
        return value[48] ? -scaled : scaled;
    endfunction

    logic e_valid;
    inputs_t captured, dispatch;
    edge_t edge_vectors[3][3];
    for (genvar n=0;n<3;n++) begin : midpoint
        (* multstyle = "dsp" *) logic signed [33:0] inner_offset;
        logic signed [47:0] doubled_start;
        always_ff @(posedge clk) if (valid) begin
            inner_offset <= $signed(edge_dx[n][26:0]) * $signed({1'b0,span_dx});
            doubled_start <= $signed({edge_start[n],1'b0});
            edge_vectors[1][n] <= edge_t'($signed(edge_dx[n])) <<< 1;
            edge_vectors[2][n] <= edge_t'($signed(edge_dy[n])) <<< 1;
        end
        assign edge_vectors[0][n] = edge_t'(doubled_start) + edge_t'(inner_offset);
    end
    always_ff @(posedge clk) begin
        e_valid <= !reset && valid;
        if (valid) begin
            captured.u <= u;
            captured.v <= v;
            for (int n=0;n<3;n++) captured.z[n] <= z[n][23:8];
            captured.desc <= {tag,size,bias};
        end
    end

    logic [48:0] edge_magnitudes;
    logic [5:0] common_edge_shift;
    logic [5:0] dispatch_shift;
    logic [1:0] source_axis;
    logic dispatch_valid;
    always_comb begin
        edge_magnitudes = 0;
        for (int axis=0;axis<3;axis++) for (int n=0;n<3;n++)
            edge_magnitudes |= magnitude(edge_vectors[axis][n]);
    end
    assign common_edge_shift = shift_for_16(edge_magnitudes);
    always_ff @(posedge clk) begin
        if (reset) begin
            dispatch_valid <= 0;
            source_axis <= 0;
        end else if (e_valid) begin
            dispatch_valid <= 1;
            source_axis <= 0;
        end else if (dispatch_valid) begin
            if (source_axis == 2) dispatch_valid <= 0;
            else source_axis <= source_axis + 1'b1;
        end
        if (e_valid) begin
            dispatch <= captured;
            dispatch_shift <= common_edge_shift;
        end
    end
`ifdef VERILATOR
    // The setup walker spaces span starts far enough apart for three
    // products with the shared normalizers.
    assert property (@(posedge clk) disable iff (reset)
        valid |-> !e_valid && (!dispatch_valid || source_axis == 2));
`endif

    logic [1:0] z_axis, dot_axis;
    logic z_valid, dot_valid;
    descriptor_t z_desc, dot_desc, norm_desc;
    (* multstyle = "dsp" *) logic signed [34:0] weighted[3];
    logic signed [2:0][17:0] z_u, z_v;
    logic signed [26:0] weight_dot[3];
    (* multstyle = "dsp" *) logic signed [44:0] u_dot[3], v_dot[3];
    for (genvar n=0;n<3;n++) begin : product
        always_ff @(posedge clk) if (dispatch_valid)
            weighted[n] <= resize(edge_vectors[source_axis][n],dispatch_shift) * $signed({1'b0,dispatch.z[n]});
        wire signed [26:0] reduced = $signed(weighted[n][34:8]);
        always_ff @(posedge clk) if (z_valid) begin
            weight_dot[n] <= reduced;
            u_dot[n] <= reduced * $signed(z_u[n]);
            v_dot[n] <= reduced * $signed(z_v[n]);
        end
    end
    always_ff @(posedge clk) begin
        z_valid <= !reset && dispatch_valid;
        dot_valid <= !reset && z_valid;
        if (dispatch_valid) begin
            z_axis <= source_axis;
            z_desc <= dispatch.desc;
            z_u <= dispatch.u;
            z_v <= dispatch.v;
        end
        if (z_valid) begin
            dot_axis <= z_axis;
            dot_desc <= z_desc;
        end
    end

    logic normalize_valid;
    sum_t depth_sums[3], u_sums[3], v_sums[3];
    logic [48:0] depth_mag, uv_mag;
    mant_t depth_mant[3], u_mant[3], v_mant[3];
    wire [5:0] depth_shift = shift_for_16(depth_mag);
    wire [5:0] uv_shift = shift_for_16(uv_mag);
    always_ff @(posedge clk) begin
        normalize_valid <= !reset && dot_valid && dot_axis == 2;
        if (dot_valid) begin
            depth_sums[dot_axis] <= sum_t'(weight_dot[0]) + sum_t'(weight_dot[1]) + sum_t'(weight_dot[2]);
            u_sums[dot_axis] <= sum_t'(u_dot[0]) + sum_t'(u_dot[1]) + sum_t'(u_dot[2]);
            v_sums[dot_axis] <= sum_t'(v_dot[0]) + sum_t'(v_dot[1]) + sum_t'(v_dot[2]);
            norm_desc <= dot_desc;
        end
        out_valid <= !reset && normalize_valid;
        if (normalize_valid) begin
            {out_tag,out_size,out_bias} <= norm_desc;
            w_exponent <= $signed({2'b0,depth_shift});
            uv_exponent <= $signed({2'b0,uv_shift});
            for (int axis=0;axis<3;axis++) begin
                depth_mant[axis] <= resize(edge_t'(depth_sums[axis]),depth_shift);
                u_mant[axis] <= resize(edge_t'(u_sums[axis]),uv_shift);
                v_mant[axis] <= resize(edge_t'(v_sums[axis]),uv_shift);
            end
        end
    end
    always_comb begin
        depth_mag = 0;
        uv_mag = 0;
        for (int axis=0;axis<3;axis++) begin
            depth_mag |= magnitude(edge_t'(depth_sums[axis]));
            uv_mag |= magnitude(edge_t'(u_sums[axis])) | magnitude(edge_t'(v_sums[axis]));
        end
    end
    assign {ww,wx,wy} = {depth_mant[0],depth_mant[1],depth_mant[2]};
    assign {uu,ux,uy} = {u_mant[0],u_mant[1],u_mant[2]};
    assign {vv,vx,vy} = {v_mant[0],v_mant[1],v_mant[2]};
endmodule
