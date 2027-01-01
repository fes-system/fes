// One projected P8 pixel per advancing clock. The rasterizer passes a token
// for every scan step, including uncovered lanes that flush a partial beat.
// Registered queues separate projection, filtering and beat packing.
module fes_sst1_p8 (
    input logic clk, reset, invalidate, advance, push, sample,
    input logic [43:0] divisor, s, t,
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
    localparam int ATTR = $bits(fes_sst1_pkg::pixel_t) + 24;
    logic [6:0] pending, needed;
    logic [2:0] ptr;
    (* ramstyle = "MLAB, no_rw_check" *) logic [ATTR-1:0] attributes [8];
    wire [ATTR-1:0] projected = attributes[ptr-3'd7];
    logic [1:0][11:0] uv, position;
    logic [ATTR-1:0] metadata;
    logic queued, textured, miss, output_ready;
    wire step = output_ready && !miss;
    // Projection and filtering have independent enables. Neither the
    // cache tag comparison nor the AXI credits drive the divider stages.
    fes_sst1_slice #(.WIDTH(ATTR+25)) coordinates (
        .clk, .reset, .in_valid(pending[6]), .in_ready(ready),
        .in_data({projected,uv,needed[6]}), .out_valid(queued),
        .out_ready(step), .out_data({metadata,position,textured})
    );
    always_ff @(posedge clk) begin
        if (reset) begin
            pending <= 0;
            needed <= 0;
            ptr <= 0;
        end else if (ready) begin
            pending <= {pending[5:0],push};
            needed <= {needed[5:0],push && sample};
            attributes[ptr] <= {pixel,shade};
            ptr <= ptr + 1'b1;
        end
    end
    logic [5:0] active;
    logic [1:0] lookup;
    logic [2:0] head;
    (* ramstyle = "MLAB, no_rw_check" *) logic [ATTR-1:0] colours [8];
    logic [23:0] local_colour, filtered_rgb, modulated;
    fes_sst1_pkg::pixel_t target;
    assign {target,local_colour} = colours[head-3'd6];
    always_ff @(posedge clk) begin
        if (reset) begin
            active <= 0;
            lookup <= 0;
            head <= 0;
        end else if (step) begin
            active <= {active[4:0],queued};
            lookup <= {lookup[0],queued && textured};
            colours[head] <= metadata;
            head <= head + 1'b1;
        end
    end
    fes_sst1_slice #(.WIDTH(ATTR+24)) output_pixels (
        .clk, .reset, .in_valid(active[5] && !miss), .in_ready(output_ready),
        .in_data({target,filtered_rgb,modulated}), .out_valid(valid),
        .out_ready(advance), .out_data({result,texel,rgb})
    );
    assign busy = |pending || queued || |active || valid;

    // Clamped 256-square textures need only 8.4 bits. For positive W,
    // floor(plane * 65536 / W) saturates at either edge before filtering.
    // Two restoring steps per stage, sharing W across both axes.
    logic [43:0] den [7];
    always_ff @(posedge clk) if (ready) begin
        den[0] <= divisor;
        for (int j=1; j<7; j++) den[j] <= den[j-1];
    end
    logic [7:0] coord [2][2];
    logic [3:0] frac [2][5];
    for (genvar n=0; n<2; n++) begin : g_project
        wire [43:0] value = n == 0 ? s : t;
        logic [43:0] rem [7];
        logic [11:0] quotient [7];
        always_ff @(posedge clk) if (ready) begin
            rem[0] <= value;
            quotient[0] <= 0;
        end
        for (genvar j=0; j<6; j++) begin : g_digit
            wire [45:0] trial = {rem[j],2'b0};
            wire [45:0] twice = {1'b0,den[j],1'b0};
            wire [45:0] once = {2'b0,den[j]};
            wire [46:0] high = {1'b0,trial} - {1'b0,twice};
            wire [45:0] half_step = high[46] ? trial : high[45:0];
            wire [46:0] low = {1'b0,half_step} - {1'b0,once};
            // synthesis translate_off
            always_ff @(posedge clk) if (!reset && needed[j])
                assert (low[46] || low[45:44] == 0);
            // synthesis translate_on
            always_ff @(posedge clk) if (ready) begin
                rem[j+1] <= low[46] ? half_step[43:0] : low[43:0];
                quotient[j+1] <= {quotient[j][9:0],!high[46],!low[46]};
            end
        end
        assign uv[n] = quotient[6];
        // The filter mode, like base, is stable until the draw drains.
        // For point sampling select the centre of floor(S/W) or floor(T/W).
        // Both taps then use the same bank and the second weight is zero.
        wire [11:0] q = {position[n][11:4],bilinear ? position[n][3:0] : 4'd8};
        always_ff @(posedge clk) if (step) begin
            coord[n][0] <= q < 8 ? 8'd0 : 8'(q[11:4] - {7'b0,!q[3]});
            // At a texel centre the second tap has zero weight. Reuse
            // the first coordinate, including on a line boundary.
            coord[n][1] <= q >= 4088 ? 8'd255 : q[11:4] + {7'b0,q[3] && |q[2:0]};
            frac[n][0] <= q[3:0] ^ 4'd8;
            for (int j=1; j<5; j++) frac[n][j] <= frac[n][j-1];
        end
    end

    // Each 32-byte tile contains eight P8 texels on four rows.
    // All four parity banks fill together. An offset of up to 224
    // columns from the texture base can move just one of two X
    // neighbours into the next physical row. Include that carry in
    // both the lookup and the permutation back to bilinear order.
    function automatic logic row_phase(input logic [3:0] origin, input logic [2:0] column);
        return 1'((origin + {1'b0,column}) >> 3);
    endfunction
    logic [31:0] rows;
    // Two 32 KiB ways. Update validity and replacement only at fill.
    // The 10-bit index covers all but the top seven bits of the tile number.
    typedef struct packed {logic [31:0] replace, valid1, valid0;} mask_t;
    (* ramstyle = "MLAB, no_rw_check" *) mask_t present [32];
    mask_t masks [4];
    logic [9:0] slot [4];
    logic [6:0] tag [4];
    logic [3:0] missing;
    logic [7:0] indices [4];
    logic waiting, refill;
    wire [1:0] first = missing[0] ? 0 : missing[1] ? 1 : missing[2] ? 2 : 3;
    assign miss = lookup[1] && (refill || |missing);
    assign request = miss && !waiting && !refill;
    assign address = {tag[first],slot[first]};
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
    logic [2:0][7:0] tap [4];
    for (genvar i=0; i<4; i++) begin : g_read
        wire [7:0] x = coord[0][coord[0][0][0] ^ i[0]];
        wire phase = row_phase(base[3:0],x[7:5]);
        wire [7:0] y = coord[1][coord[1][0][0] ^ i[1] ^ phase];
        wire [21:0] location = fes_sst1_pkg::tile({base,5'b0} + {6'd0,y,x});
        wire [9:0] read_slot = step ? location[14:5] : slot[i];
        always_ff @(posedge clk) masks[i] <= present[read_slot[9:5]];
        logic used;
        logic [2:0] lane;
        logic [70:0] line [2];
        logic [7:0] value [2];
        wire [63:0] piece;
        for (genvar j=0; j<8; j++) begin : g_bytes
            localparam int L = (j/4)*16 + (i/2)*8 + (j%4)*2 + i%2;
            assign piece[8*j +: 8] = data[8*L +: 8];
        end
        for (genvar n=0; n<2; n++) begin : g_way
            (* ramstyle = "M20K, no_rw_check" *) logic [70:0] cache [1024];
            always_ff @(posedge clk) begin
                if (waiting && response && victim == n[0])
                    cache[fill_slot] <= {address[16:10],piece};
                line[n] <= cache[read_slot];
            end
            assign value[n] = line[n][8*lane +: 8];
        end
        wire [4:0] bit_index = slot[i][4:0];
        wire hit0 = masks[i].valid0[bit_index] && line[0][70:64] == tag[i];
        wire hit1 = masks[i].valid1[bit_index] && line[1][70:64] == tag[i];
        assign missing[i] = used && (!rows[slot[i][9:5]] || !(hit0 || hit1));
        // synthesis translate_off
        always_ff @(posedge clk) if (!reset && !refill && lookup[1] && used && rows[slot[i][9:5]])
            assert (!(hit0 && hit1));
        // synthesis translate_on
        logic [1:0] bank, source;
        always_ff @(posedge clk) if (step) begin
            used <= location[0] == i[0] && location[3] == i[1];
            slot[i] <= location[14:5];
            lane <= {location[4],location[2:1]};
            tag[i] <= location[21:15];
            indices[i] <= hit1 ? value[1] : value[0];
            bank <= {coord[1][i/2][0] ^ row_phase(base[3:0],coord[0][i%2][7:5]),coord[0][i%2][0]};
            source <= bank;
        end
        // One synchronous read port per neighbour. Palette writes occur
        // only between triangles, so read-during-write data is unused.
        (* ramstyle = "M20K, no_rw_check" *) logic [23:0] palette [256];
        wire [7:0] index = indices[source];
        logic [23:0] entry;
        logic known;
        always_ff @(posedge clk) begin
            if (palette_write) palette[palette_index] <= palette_rgb;
            if (step) begin
                entry <= palette[index];
                known <= defined_entries[index];
            end
        end
        assign tap[i] = known ? entry : 0;
    end
    for (genvar c=0; c<3; c++) begin : g_channel
        logic [11:0] top, bottom;
        wire [3:0] fx = frac[0][3];
        wire [3:0] fy = frac[1][4];
        wire [7:0] filtered = 8'((top*(16'd16-{12'b0,fy}) + bottom*fy) >> 8);
        logic [7:0] component;
        always_ff @(posedge clk) if (step) begin
            top <= tap[0][c]*(12'd16-{8'b0,fx}) + tap[1][c]*fx;
            bottom <= tap[2][c]*(12'd16-{8'b0,fx}) + tap[3][c]*fx;
            component <= filtered;
        end
        assign filtered_rgb[8*c +: 8] = component;
        assign modulated[8*c +: 8] = 8'((16'(component)*(16'(local_colour[8*c +: 8])+1'b1)) >> 8);
    end
endmodule
