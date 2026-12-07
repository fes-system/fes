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
    output logic ready, out_valid,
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
    function automatic mant_t resize(input logic [48:0] abs_value,
                                    input logic negative, input logic [5:0] shift);
        logic [18:0] window;
        mant_t scaled;
        window = 19'({abs_value,1'b0} >> shift);
        scaled = $signed(window[18:1]) + $signed({17'b0,window[0]});
        return negative ? -scaled : scaled;
    endfunction

    logic e_valid, busy;
    assign ready = !busy && !reset;
    always_ff @(posedge clk) begin
        if (reset) busy <= 0;
        else if (valid) busy <= 1;
        else if (out_valid) busy <= 0;
    end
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
    logic [5:0] dispatch_shift;
    logic [1:0] source_axis, source_vertex;
    logic scan_valid, dispatch_valid;
    logic [48:0] normal_magnitude;
    mant_t norm_mant;
    wire [48:0] edge_or = edge_magnitudes | normal_magnitude;
    wire last_vertex = source_vertex == 2;
    wire last_axis = source_axis == 2;
    always_ff @(posedge clk) begin
        if (reset) begin
            scan_valid <= 0;
            dispatch_valid <= 0;
            source_axis <= 0;
            source_vertex <= 0;
        end else if (e_valid) begin
            scan_valid <= 1;
            source_axis <= 0;
            source_vertex <= 0;
            edge_magnitudes <= 0;
            dispatch <= captured;
        end else if (scan_valid || dispatch_valid) begin
            if (scan_valid) edge_magnitudes <= edge_or;
            if (last_vertex) begin
                source_vertex <= 0;
                if (last_axis) begin
                    source_axis <= 0;
                    scan_valid <= 0;
                    dispatch_valid <= scan_valid;
                    if (scan_valid) dispatch_shift <= shift_for_16(edge_or);
                end else source_axis <= source_axis + 1'b1;
            end else source_vertex <= source_vertex + 1'b1;
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) valid |-> ready);
`endif

    logic [1:0] z_axis, z_vertex, dot_axis, dot_vertex;
    logic z_valid, dot_valid;
    descriptor_t z_desc, dot_desc, norm_desc;
    (* multstyle = "dsp" *) logic signed [34:0] weighted;
    logic signed [17:0] z_u, z_v;
    logic signed [26:0] weight_dot;
    (* multstyle = "dsp" *) logic signed [44:0] u_dot, v_dot;
    wire signed [26:0] reduced = $signed(weighted[34:8]);
    wire unused_fraction = &{1'b0,weighted[7:0]};
    always_ff @(posedge clk) begin
        z_valid <= !reset && dispatch_valid;
        dot_valid <= !reset && z_valid;
        if (dispatch_valid) begin
            weighted <= norm_mant * $signed({1'b0,dispatch.z[source_vertex]});
            z_axis <= source_axis;
            z_vertex <= source_vertex;
            z_desc <= dispatch.desc;
            z_u <= dispatch.u[source_vertex];
            z_v <= dispatch.v[source_vertex];
        end
        if (z_valid) begin
            weight_dot <= reduced;
            u_dot <= reduced * z_u;
            v_dot <= reduced * z_v;
            dot_axis <= z_axis;
            dot_vertex <= z_vertex;
            dot_desc <= z_desc;
        end
    end

    // Accumulate in the original full precision, then share one output normalizer.
    logic sum_valid, norm_start, norm_active;
    logic [1:0] sum_axis, norm_axis, norm_plane;
    sum_t depth_sums[3], u_sums[3], v_sums[3];
    sum_t depth_acc, u_acc, v_acc;
    logic [48:0] depth_or, uv_or;
    mant_t depth_mant[3], u_mant[3], v_mant[3];
    wire [5:0] depth_shift = shift_for_16(depth_or);
    wire [5:0] uv_shift = shift_for_16(uv_or);
    logic [5:0] w_shift_q, uv_shift_q;
    sum_t norm_value;
    always_comb begin
        case (norm_plane)
            0: norm_value = depth_sums[norm_axis];
            1: norm_value = u_sums[norm_axis];
            default: norm_value = v_sums[norm_axis];
        endcase
    end
    // No edge output is needed once the dot lane has handed off its sums.
    // Reuse the same absolute value, barrel shifter and rounding there.
    wire edge_t normal_input = norm_active ? edge_t'(norm_value) : edge_vectors[source_axis][source_vertex];
    assign normal_magnitude = magnitude(normal_input);
    assign norm_mant = resize(normal_magnitude, normal_input[48],
                              norm_active ? (norm_plane == 0 ? w_shift_q : uv_shift_q) : dispatch_shift);
    wire sum_t depth_next = sum_t'(weight_dot) + (dot_vertex == 0 ? '0 : depth_acc);
    wire sum_t u_next = sum_t'(u_dot) + (dot_vertex == 0 ? '0 : u_acc);
    wire sum_t v_next = sum_t'(v_dot) + (dot_vertex == 0 ? '0 : v_acc);
    always_ff @(posedge clk) begin
        sum_valid <= !reset && dot_valid && dot_vertex == 2;
        norm_start <= !reset && sum_valid && sum_axis == 2;
        out_valid <= !reset && norm_active && norm_plane == 2 && norm_axis == 2;
        if (dot_valid) begin
            depth_acc <= depth_next;
            u_acc <= u_next;
            v_acc <= v_next;
            if (dot_vertex == 2) begin
                sum_axis <= dot_axis;
                depth_sums[dot_axis] <= depth_next;
                u_sums[dot_axis] <= u_next;
                v_sums[dot_axis] <= v_next;
                norm_desc <= dot_desc;
            end
        end
        if (sum_valid) begin
            depth_or <= (sum_axis == 0 ? '0 : depth_or) | magnitude(edge_t'(depth_sums[sum_axis]));
            uv_or <= (sum_axis == 0 ? '0 : uv_or) |
                     magnitude(edge_t'(u_sums[sum_axis])) | magnitude(edge_t'(v_sums[sum_axis]));
        end
        if (reset) norm_active <= 0;
        else if (norm_start) begin
            norm_active <= 1;
            norm_axis <= 0;
            norm_plane <= 0;
            w_shift_q <= depth_shift;
            uv_shift_q <= uv_shift;
            {out_tag,out_size,out_bias} <= norm_desc;
            w_exponent <= $signed({2'b0,depth_shift});
            uv_exponent <= $signed({2'b0,uv_shift});
        end else if (norm_active) begin
            case (norm_plane)
                0: depth_mant[norm_axis] <= norm_mant;
                1: u_mant[norm_axis] <= norm_mant;
                2: v_mant[norm_axis] <= norm_mant;
                default: ;
            endcase
            if (norm_axis == 2) begin
                norm_axis <= 0;
                if (norm_plane == 2) norm_active <= 0;
                else norm_plane <= norm_plane + 1'b1;
            end else norm_axis <= norm_axis + 1'b1;
        end
    end
    assign {ww,wx,wy} = {depth_mant[0],depth_mant[1],depth_mant[2]};
    assign {uu,ux,uy} = {u_mant[0],u_mant[1],u_mant[2]};
    assign {vv,vx,vy} = {v_mant[0],v_mant[1],v_mant[2]};
endmodule
