// One projected P8 pixel per advancing clock. The rasterizer passes a token
// for every scan step, including uncovered lanes that flush a partial beat.
// Freeze all stages together on a cache miss or output backpressure.
module fes_sst1_p8 (
    input logic clk, reset, invalidate, advance, push, sample,
    input logic [43:0] divisor, s, t,
    input logic [16:0] base,
    input logic [23:0] shade, palette_rgb,
    input logic palette_write,
    input logic [7:0] palette_index,
    input fes_sst1_pkg::pixel_t pixel,
    output logic busy, miss, valid, request,
    output logic [16:0] address,
    input logic accepted, response,
    input logic [255:0] data,
    output fes_sst1_pkg::pixel_t result,
    output logic [23:0] texel, rgb
);
    logic [12:0] pending;
    logic [8:0] needed;
    assign busy = |pending;
    assign valid = pending[12];
    wire step = advance && !miss;
    // The pixel and shade are only needed at the output. A circular delay
    // uses two shallow memories instead of shifting wide buses each clock.
    logic [3:0] ptr;
    (* ramstyle = "MLAB" *) fes_sst1_pkg::pixel_t pixels [16];
    (* ramstyle = "MLAB" *) logic [23:0] shades [16];
    assign result = pixels[ptr-4'd13];
    wire [23:0] local_colour = shades[ptr-4'd13];
    always_ff @(posedge clk) begin
        if (reset) begin
            pending <= 0;
            needed <= 0;
            ptr <= 0;
        end else if (step) begin
            pending <= {pending[11:0],push};
            needed <= {needed[7:0],push && sample};
            pixels[ptr] <= pixel;
            shades[ptr] <= shade;
            ptr <= ptr + 1'b1;
        end
    end

    // Clamped 256-square textures need only 8.4 bits. For positive W,
    // floor(plane * 65536 / W) saturates at either edge before filtering.
    // Two restoring steps per stage, sharing W across both axes.
    logic [43:0] den [7];
    always_ff @(posedge clk) if (step) begin
        den[0] <= divisor;
        for (int j=1; j<7; j++) den[j] <= den[j-1];
    end
    logic [7:0] coord [2][2];
    logic [3:0] frac [2][5];
    for (genvar n=0; n<2; n++) begin : g_project
        wire [43:0] value = n == 0 ? s : t;
        logic [43:0] rem [7];
        logic [11:0] quotient [7];
        always_ff @(posedge clk) if (step) begin
            rem[0] <= value;
            quotient[0] <= 0;
        end
        for (genvar j=0; j<6; j++) begin : g_digit
            wire [45:0] trial = {rem[j],2'b0};
            wire [45:0] twice = {1'b0,den[j],1'b0};
            wire [45:0] once = {2'b0,den[j]};
            wire [45:0] half_step = trial >= twice ? trial-twice : trial;
            always_ff @(posedge clk) if (step) begin
                rem[j+1] <= 44'(half_step >= once ? half_step-once : half_step);
                quotient[j+1] <= {quotient[j][9:0],trial >= twice,half_step >= once};
            end
        end
        wire [11:0] q = quotient[6];
        always_ff @(posedge clk) if (step) begin
            coord[n][0] <= q < 8 ? 0 : q[11:4] - {7'b0,!q[3]};
            coord[n][1] <= q >= 4088 ? 255 : q[11:4] + {7'b0,q[3]};
            frac[n][0] <= q[3:0] ^ 4'd8;
            for (int j=1; j<5; j++) frac[n][j] <= frac[n][j-1];
        end
    end

    // The aligned row pitch is eight beats. Adjacent rows use distinct
    // sets, and adjacent columns either share a beat or use distinct sets.
    // One fill updates every read port. A miss retries the same four taps.
    (* ramstyle = "M20K, no_rw_check" *) logic [272:0] cache [512];
    logic [511:0] present;
    logic [8:0] slot [4];
    logic [4:0] lane [4];
    logic [16:0] tag [4];
    logic [3:0] missing;
    logic waiting, refill;
    wire [1:0] first = missing[0] ? 0 : missing[1] ? 1 : missing[2] ? 2 : 3;
    assign miss = needed[8] && (refill || |missing);
    assign request = miss && !waiting && !refill;
    assign address = tag[first];
    always_ff @(posedge clk) begin
        // Ignore the mixed-port read during a fill. Read the held
        // addresses again before using any of the four outputs.
        refill <= !reset && waiting && response;
        if (reset || invalidate) begin
            waiting <= 0;
            present <= 0;
        end else if (accepted) waiting <= 1;
        else if (waiting && response) begin
            waiting <= 0;
            present[slot[first]] <= 1;
            cache[slot[first]] <= {address,data};
        end
    end
    logic [255:0] defined_entries;
    (* ramstyle = "M20K" *) logic [23:0] palette [256];
    always_ff @(posedge clk) begin
        if (reset) defined_entries <= 0;
        else if (palette_write) begin
            palette[palette_index] <= palette_rgb;
            defined_entries[palette_index] <= 1;
        end
    end
    logic [2:0][7:0] tap [4];
    for (genvar i=0; i<4; i++) begin : g_read
        wire [7:0] x = coord[0][i%2];
        wire [7:0] y = coord[1][i/2];
        wire [8:0] set_index = {y[5:0],x[7:5]};
        logic [272:0] line;
        always_ff @(posedge clk) line <= cache[step ? set_index : slot[i]];
        assign missing[i] = !present[slot[i]] || line[272:256] != tag[i];
        logic [7:0] index;
        logic [23:0] entry;
        logic known;
        always_ff @(posedge clk) if (step) begin
            slot[i] <= set_index;
            lane[i] <= x[4:0];
            tag[i] <= base + {6'b0,y,x[7:5]};
            index <= line[8*lane[i] +: 8];
            entry <= palette[index];
            known <= defined_entries[index];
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
        assign texel[8*c +: 8] = component;
        assign rgb[8*c +: 8] = 8'((16'(component)*(16'(local_colour[8*c +: 8])+1'b1)) >> 8);
    end
endmodule
