// One projected P8, ARGB1555 or AP88 pixel per advancing clock. The rasterizer passes a token
// for every scan step, including uncovered lanes that flush a partial beat.
// Registered queues separate projection, filtering and beat packing.
module fes_sst1_p8 (
    input logic clk, reset, invalidate, advance, push, sample,
    input logic [47:0] divisor, s, t,
    input logic [1:0] negative,
    input logic [3:0] level,
    input logic [7:0] fog,
    input logic argb1555, ap88, s_wider, clamp_s, clamp_t,
    input logic [1:0] aspect,
    input logic [3:0] min_level,
    input logic [21:0] mip_base,
    output logic [7:0] coverage, opacity,
    output logic outstanding,
    input logic [16:0] base,
    input logic bilinear,
    input logic [23:0] shade, palette_rgb,
    input logic palette_write,
    input logic [7:0] palette_index,
    input fes_sst1_pkg::pixel_t pixel,
    output logic busy, ready, valid, request,
    output logic [16:0] address,
    input logic accepted, response,
    input logic [255:0] data,
    output fes_sst1_pkg::pixel_t result,
    output logic [23:0] texel, rgb
);
    wire wide = argb1555 || ap88;
    localparam int ATTR = $bits(fes_sst1_pkg::pixel_t) + 32;
    logic [8:0] pending, needed;
    logic [3:0] ptr;
    (* ramstyle = "MLAB, no_rw_check" *) logic [ATTR+5:0] attributes [16];
    wire [ATTR+5:0] projected = attributes[ptr-4'd9];
    logic [1:0][16:0] uv, position;
    logic [ATTR-1:0] metadata;
    logic [3:0] mip;
    logic [1:0] signs;
    logic queued, textured, miss, output_ready;
    wire step = output_ready && !miss;
    fes_sst1_slice #(.WIDTH(ATTR+41)) coordinates (
        .clk, .reset, .in_valid(pending[8]), .in_ready(ready),
        .in_data({projected,uv,needed[8]}), .out_valid(queued),
        .out_ready(step), .out_data({metadata,mip,signs,position,textured})
    );
    always_ff @(posedge clk) begin
        if (reset) begin
            pending <= 0;
            needed <= 0;
            ptr <= 0;
        end else if (ready) begin
            pending <= {pending[7:0],push};
            needed <= {needed[7:0],push && sample};
            attributes[ptr] <= {pixel,shade,fog,level,negative};
            ptr <= ptr + 1'b1;
        end
    end
    logic [6:0] active;
    logic [2:0] lookup;
    logic [2:0] head;
    (* ramstyle = "MLAB, no_rw_check" *) logic [ATTR-1:0] colours [8];
    logic [23:0] local_colour, filtered_rgb, modulated;
    fes_sst1_pkg::pixel_t target;
    logic [7:0] local_fog, filtered_alpha;
    assign {target,local_colour,local_fog} = colours[head-3'd7];
    always_ff @(posedge clk) begin
        if (reset) begin
            active <= 0;
            lookup <= 0;
            head <= 0;
        end else if (step) begin
            active <= {active[5:0],queued};
            lookup <= {lookup[1:0],queued && textured};
            colours[head] <= metadata;
            head <= head + 1'b1;
        end
    end
    fes_sst1_slice #(.WIDTH(ATTR+32)) output_pixels (
        .clk, .reset, .in_valid(active[6] && !miss), .in_ready(output_ready),
        .in_data({target,filtered_rgb,modulated,local_fog,filtered_alpha}), .out_valid(valid),
        .out_ready(advance), .out_data({result,texel,rgb,coverage,opacity})
    );
    assign busy = |pending || queued || |active || valid;

    // Append two radix-four stages for signed wrapping coordinates.
    // The fractional remainder determines floor division for negative S/T.
    logic [47:0] den [9];
    always_ff @(posedge clk) if (ready) begin
        den[0] <= divisor;
        for (int j=1; j<9; j++) den[j] <= den[j-1];
    end
    wire [3:0] major = 8-mip;
    wire [3:0] minor = major > {2'b0,aspect} ? major-{2'b0,aspect} : 0;
    wire [3:0] width_log = wide ? (s_wider ? major : minor) : 4'd8;
    wire [3:0] height_log = wide ? (s_wider ? minor : major) : 4'd8;
    logic [3:0] stride;
    logic [21:0] origin;
    wire [16:0] offset = (fes_sst1_pkg::mip_offset(mip) -
                           fes_sst1_pkg::mip_offset(min_level)) >> aspect;
    always_ff @(posedge clk) if (step) begin
        stride <= width_log;
        origin <= wide ? mip_base + {4'd0,offset,1'b0} : {base,5'b0};
    end
    logic [7:0] coord [2][2];
    logic [3:0] frac [2][6];
    for (genvar n=0; n<2; n++) begin : g_project
        wire [47:0] value = n == 0 ? s : t;
        logic [47:0] rem [9];
        logic [15:0] quotient [9];
        always_ff @(posedge clk) if (ready) begin
            rem[0] <= value;
            quotient[0] <= 0;
        end
        for (genvar j=0; j<8; j++) begin : g_digit
            wire [49:0] trial = {rem[j],2'b0};
            wire [49:0] twice = {1'b0,den[j],1'b0};
            wire [49:0] once = {2'b0,den[j]};
            wire [50:0] high = {1'b0,trial} - {1'b0,twice};
            wire [49:0] half_step = high[50] ? trial : high[49:0];
            wire [50:0] low = {1'b0,half_step} - {1'b0,once};
            // synthesis translate_off
            always_ff @(posedge clk) if (!reset && needed[j])
                assert (low[50] || low[49:48] == 0);
            // synthesis translate_on
            always_ff @(posedge clk) if (ready) begin
                rem[j+1] <= low[50] ? half_step[47:0] : low[47:0];
                quotient[j+1] <= {quotient[j][13:0],!high[50],!low[50]};
            end
        end
        assign uv[n] = {quotient[8],|rem[8]};
        wire signed [17:0] magnitude = {2'd0,position[n][16:1]};
        wire signed [17:0] q = signs[n] ? -magnitude - $signed({17'd0,position[n][0]}) : magnitude;
        wire signed [17:0] adjusted = q - (bilinear ? 18'sd8 : 18'sd0);
        wire [7:0] mask = (8'd1 << (n == 0 ? width_log : height_log)) - 1'b1;
        wire clamp_axis = n == 0 ? clamp_s : clamp_t;
        for (genvar k=0;k<2;k++) begin : g_coord
            wire signed [13:0] index = adjusted[17:4] + 14'(k[0] && |adjusted[3:0] && bilinear);
            always_ff @(posedge clk) if (step)
                coord[n][k] <= clamp_axis && index < 0 ? 0 :
                    clamp_axis && index > $signed({6'd0,mask}) ? mask : index[7:0] & mask;
        end
        always_ff @(posedge clk) if (step) begin
            frac[n][0] <= bilinear ? adjusted[3:0] : 0;
            for (int j=1; j<6; j++) frac[n][j] <= frac[n][j-1];
        end
    end

    // A word consumes two adjacent bytes. Partition on column parity and
    // row parity. When row parity lives outside the beat, XOR in byte
    // bit 2 so each physical fill still writes four equal 64-bit pieces.
    // The tag records this permutation, including P8 (layout zero).
    logic [3:0] layout_id;
    always_ff @(posedge clk) if (step) layout_id <= wide ? stride : 0;
    logic [21:0] location [4];
    logic [1:0] bank [4];
    for (genvar i=0;i<4;i++) begin : g_address
        wire [21:0] x = {14'b0,coord[0][i%2]};
        wire [21:0] y = {14'b0,coord[1][i/2]};
        wire [21:0] logical_addr = origin + (((y << stride) + x) << wide);
        always_ff @(posedge clk) if (step) location[i] <= fes_sst1_pkg::tile(logical_addr);
        wire row_bit = logical_addr[5'(stride)+5'd1];
        always_ff @(posedge clk) if (step) bank[i] <= wide ? {row_bit ^ (stride >= 2 && stride <= 6 && logical_addr[2]),logical_addr[1]} :
                                {logical_addr[8],logical_addr[0]};
    end

    logic [31:0] rows;
    // Two 32 KiB ways. Update validity and replacement only at fill.
    // The 10-bit index covers all but the top seven bits of the tile number.
    typedef struct packed {logic [31:0] replace, valid1, valid0;} mask_t;
    (* ramstyle = "MLAB, no_rw_check" *) mask_t present [32];
    mask_t masks [4];
    logic [9:0] slot [4];
    logic [10:0] tag [4];
    logic [3:0] missing;
    logic [15:0] indices [4];
    logic waiting, refill;
    wire [1:0] first = missing[0] ? 0 : missing[1] ? 1 : missing[2] ? 2 : 3;
    assign miss = lookup[2] && (refill || |missing);
    assign request = miss && !waiting && !refill;
    assign address = {tag[first][6:0],slot[first]};
    assign outstanding = waiting;
    wire [3:0] fill_mode = tag[first][10:7];
    wire [9:0] fill_slot = slot[first];
    wire [4:0] row = fill_slot[9:5];
    // Reuse the held lookup for the fill. Reading present[row] during
    // its update would need a separate old-data port in logic.
    wire mask_t previous = rows[row] ? masks[first] : '0;
    wire [4:0] member = fill_slot[4:0];
    wire [31:0] update_bit = 32'd1 << member;
    wire victim = previous.valid0[member] && (!previous.valid1[member] || previous.replace[member]);
    always_ff @(posedge clk) begin
        // Ignore the mixed-port read during a fill. Read the held
        // addresses again before using any of the four outputs.
        refill <= !reset && waiting && response;
        if (reset || invalidate) begin
            waiting <= 0;
            rows <= 0;
        end else if (accepted) waiting <= 1;
        else if (waiting && response) begin
            waiting <= 0;
            rows[row] <= 1;
        end
        if (waiting && response) begin
            present[row].valid0 <= previous.valid0 | (victim ? 32'd0 : update_bit);
            present[row].valid1 <= previous.valid1 | (victim ? update_bit : 32'd0);
            present[row].replace <= victim ? previous.replace & ~update_bit : previous.replace | update_bit;
        end
    end
    logic [255:0] defined_entries;
    always_ff @(posedge clk) begin
        if (reset) defined_entries <= 0;
        else if (palette_write) defined_entries[palette_index] <= 1;
    end
    logic [3:0][7:0] tap [4];
    for (genvar i=0; i<4; i++) begin : g_read
        logic [21:0] pick;
        logic selected, used;
        always_comb begin
            pick = 0;
            selected = 0;
            for (int k=0;k<4;k++) if (bank[k] == i[1:0]) begin
                pick = location[k];
                selected = 1;
            end
        end
        // synthesis translate_off
        always_ff @(posedge clk) if (!reset && step && lookup[1])
            for (int k=0;k<4;k++) if (bank[k] == i[1:0]) assert (pick == location[k]);
        // synthesis translate_on
        wire [9:0] read_slot = step ? pick[14:5] : slot[i];
        always_ff @(posedge clk) masks[i] <= present[read_slot[9:5]];
        logic [2:0] lane;
        logic [74:0] line [2];
        logic [15:0] value [2];
        wire [63:0] piece;
        wire invert = fill_mode >= 2 && fill_mode <= 6 && address[5'(fill_mode)-5'd2];
        for (genvar j=0; j<8; j++) begin : g_bytes
            localparam int L = (j/4)*16 + (i/2)*8 + (j%4)*2 + i%2;
            wire [4:0] word_lane = fill_mode <= 6 ? {j[2:1],i[1]^invert,i[0],j[0]} :
                                   fill_mode == 8 ? {i[1],j[2:1],i[0],j[0]} :
                                   {j[2],i[1],j[1],i[0],j[0]};
            assign piece[8*j +: 8] = fill_mode == 0 ? data[8*L +: 8] : data[8*word_lane +: 8];
        end
        for (genvar n=0; n<2; n++) begin : g_way
            (* ramstyle = "M20K, no_rw_check" *) logic [74:0] cache [1024];
            always_ff @(posedge clk) begin
                if (waiting && response && victim == n[0])
                    cache[fill_slot] <= {tag[first],piece};
                line[n] <= cache[read_slot];
            end
            assign value[n] = 16'(line[n] >> {lane,3'b0});
        end
        wire [4:0] bit_index = slot[i][4:0];
        wire hit0 = masks[i].valid0[bit_index] && line[0][74:64] == tag[i];
        wire hit1 = masks[i].valid1[bit_index] && line[1][74:64] == tag[i];
        assign missing[i] = used && (!rows[slot[i][9:5]] || !(hit0 || hit1));
        // synthesis translate_off
        always_ff @(posedge clk) if (!reset && !refill && lookup[2] && used && rows[slot[i][9:5]])
            assert (!(hit0 && hit1));
        // synthesis translate_on
        logic [1:0] order, source;
        always_ff @(posedge clk) if (step) begin
            used <= selected;
            slot[i] <= pick[14:5];
            lane <= !wide ? {pick[4],pick[2:1]} :
                    layout_id <= 6 ? {pick[4:3],1'b0} :
                    layout_id == 8 ? {pick[3:2],1'b0} : {pick[4],pick[2],1'b0};
            tag[i] <= {layout_id,pick[21:15]};
            indices[i] <= hit1 ? value[1] : value[0];
            order <= bank[i];
            source <= order;
        end
        // One synchronous read port per neighbour. Palette writes occur
        // only between triangles, so read-during-write data is unused.
        (* ramstyle = "M20K, no_rw_check" *) logic [23:0] palette [256];
        wire [7:0] index = indices[source][7:0];
        logic [15:0] word_q;
        logic [23:0] entry;
        logic known;
        always_ff @(posedge clk) begin
            if (palette_write) palette[palette_index] <= palette_rgb;
            if (step) begin
                word_q <= indices[source];
                entry <= palette[index];
                known <= defined_entries[index];
            end
        end
        assign tap[i] = argb1555 ? {{8{word_q[15]}},word_q[14:10],word_q[14:12],
            word_q[9:5],word_q[9:7],word_q[4:0],word_q[4:2]} :
            {word_q[15:8],known ? entry : 24'd0};
    end
    for (genvar c=0; c<4; c++) begin : g_channel
        logic [11:0] top, bottom;
        wire [3:0] fx = frac[0][4];
        wire [3:0] fy = frac[1][5];
        wire [7:0] filtered = 8'((top*(16'd16-{12'b0,fy}) + bottom*fy) >> 8);
        logic [7:0] component;
        always_ff @(posedge clk) if (step) begin
            top <= (tap[0][c]*(12'd16-{8'b0,fx}) + tap[1][c]*fx) & (wide ? 12'hff0 : 12'hfff);
            bottom <= (tap[2][c]*(12'd16-{8'b0,fx}) + tap[3][c]*fx) & (wide ? 12'hff0 : 12'hfff);
            component <= filtered;
        end
        if (c == 3) begin : g_alpha
            assign filtered_alpha = component;
        end
        else begin : g_rgb
        assign filtered_rgb[8*c +: 8] = component;
        assign modulated[8*c +: 8] = 8'((16'(component)*(16'(local_colour[8*c +: 8])+1'b1)) >> 8);
        end
    end
endmodule
