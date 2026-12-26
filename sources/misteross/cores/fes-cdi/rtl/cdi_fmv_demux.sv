// SPDX-License-Identifier: GPL-3.0-or-later
// The ISO 11172-1 system layer for the MPEG-1 decoder: packs and packets in,
// a byte at a time; out, the payload of the one stream chosen (stream_id),
// each packet's presentation time stamp with its first byte, and each pack's
// system clock reference.
//
// The syntax (2.4.3): a start code 00 00 01 and its code. hBA begins a pack:
// eight bytes, the SCR in the 33 bits marked. hB9 ends the stream. Any other
// code begins a packet (hBB the system header among them): a 16-bit length
// and that many bytes, read whole without looking for start codes. In a
// packet of the stream chosen: stuffing bytes hFF, the STD buffer field
// (01xxxxxx, two bytes), then a PTS (0010xxxx, five bytes), a PTS and DTS
// (0011xxxx, ten), or h0F; the rest is payload.
//
// CHOICE: a packet cut short of its header gives nothing, its PTS included;
// a PTS goes with the packet's first payload byte or not at all. The stream
// chosen is the one when the packet starts.
module cdi_fmv_demux (
    input  logic        clk,
    input  logic        reset,               // or a flush: forget everything
    input  logic [7:0]  stream_id,
    input  logic        in_valid,
    output logic        in_ready,
    input  logic [7:0]  in_data,
    // The chosen stream's payload.
    output logic        out_valid,
    input  logic        out_ready,
    output logic [7:0]  out_data,
    output logic        out_pts_valid,       // with this byte: its packet's PTS
    output logic [32:0] out_pts,
    // Packs.
    output logic        pack,                // one clock: a pack header read
    output logic [32:0] scr,
    output logic        ended,               // the end code has come
    output logic        end_code             // one clock: an end code read
);
    typedef enum logic [3:0] {SCAN, CODE, PACKH, LEN1, LEN2, SKIP, HEAD, STD2, HEAD2, PTS, PAY} st_t;
    st_t st;
    logic [1:0]  zeros;                      // 00 bytes seen in a row, up to two
    logic [7:0]  code;                       // the packet's
    logic [15:0] left;                       // bytes of the packet still to come
    logic [3:0]  k;                          // bytes of a field read
    logic [3:0]  need;                       // the time stamp field's length
    logic [39:0] field;
    logic        have_pts, first;
    logic [32:0] pts;

    // Out: one payload byte is held until taken.
    logic        hold;
    assign out_valid = hold;
    assign in_ready = !hold || out_ready;

    /* verilator lint_off UNUSEDSIGNAL */
    function automatic logic [32:0] stamp(input logic [39:0] f);
        // 4 bits, 3 of the stamp, marker; 15 bits, marker; 15 bits, marker.
        return {f[35:33], f[31:17], f[15:1]};
    endfunction
    /* verilator lint_on UNUSEDSIGNAL */

    always_ff @(posedge clk) begin
        pack <= 1'b0; end_code <= 1'b0;
        if (hold && out_ready) begin hold <= 1'b0; out_pts_valid <= 1'b0; end
        if (in_valid && in_ready) begin
            unique case (st)
                SCAN: begin
                    if (in_data == 8'h01 && zeros == 2'd2) st <= CODE;
                    zeros <= in_data == 8'h00 ? (zeros == 2'd2 ? 2'd2 : zeros + 2'd1) : 2'd0;
                end
                CODE: begin
                    code <= in_data; zeros <= '0; k <= '0;
                    if (in_data == 8'hB9) begin ended <= 1'b1; end_code <= 1'b1; st <= SCAN; end
                    else if (in_data == 8'hBA) st <= PACKH;
                    else st <= LEN1;
                end
                PACKH: begin
                    field <= {field[31:0], in_data};
                    k <= k + 4'd1;
                    if (k == 4'd4) begin
                        scr <= stamp({field[31:0], in_data});
                        pack <= 1'b1;
                    end
                    if (k == 4'd7) st <= SCAN;
                end
                LEN1: begin left[15:8] <= in_data; st <= LEN2; end
                LEN2: begin
                    left <= {left[15:8], in_data};
                    have_pts <= 1'b0; first <= 1'b1;
                    if ({left[15:8], in_data} == 16'd0) st <= SCAN;
                    else st <= code == stream_id ? HEAD : SKIP;
                end
                SKIP: begin
                    left <= left - 16'd1;
                    if (left == 16'd1) st <= SCAN;
                end
                // The packet's header, a byte at a time.
                // The packet's header, a byte at a time: stuffing, then the STD
                // buffer field if there, then the time stamps or h0F.
                HEAD, HEAD2: begin
                    left <= left - 16'd1;
                    if (st == HEAD && in_data == 8'hFF) ;                     // stuffing
                    else if (st == HEAD && in_data[7:6] == 2'b01) st <= STD2; // the STD buffer field's first byte
                    else if (in_data[7:5] == 3'b001) begin                    // a PTS (and DTS)
                        field <= {32'd0, in_data}; k <= 4'd1;
                        need <= in_data[4] ? 4'd10 : 4'd5;
                        st <= PTS;
                    end else st <= PAY;                                       // h0F
                    if (left == 16'd1) st <= SCAN;
                end
                STD2: begin
                    left <= left - 16'd1;
                    st <= left == 16'd1 ? SCAN : HEAD2;
                end
                PTS: begin
                    left <= left - 16'd1;
                    if (k < 4'd5) field <= {field[31:0], in_data};
                    k <= k + 4'd1;
                    if (k + 4'd1 == need) begin
                        pts <= stamp(k < 4'd5 ? {field[31:0], in_data} : field);
                        have_pts <= 1'b1;
                        st <= PAY;
                    end
                    if (left == 16'd1) st <= SCAN;
                end
                PAY: begin
                    left <= left - 16'd1;
                    hold <= 1'b1; out_data <= in_data;
                    out_pts_valid <= first && have_pts; out_pts <= pts;
                    first <= 1'b0;
                    if (left == 16'd1) st <= SCAN;
                end
                default: st <= SCAN;
            endcase
        end
        if (reset) begin
            st <= SCAN; zeros <= '0; hold <= 1'b0; out_pts_valid <= 1'b0; ended <= 1'b0; end_code <= 1'b0; scr <= '0;
        end
    end
endmodule
