// SPDX-License-Identifier: GPL-3.0-or-later
// One channel's ICA/DCA controller of the MCD212: it fetches the long-word
// instructions of the image control area in the vertical retrace and of the
// dynamic control area after each active line, follows the ones that steer
// the fetching, and hands every instruction out. MCD212 data sheet section
// 5.4, tables 5-11 and 5-12. cdi_mcd212 holds the registers the
// instructions load and shares the DRAM with it.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - The ICA ends at `retrace_end` if no instruction has stopped it. The
//     instruction being fetched then is still carried out.
//   - The DCA's address counter is loaded from the DCP register when a field
//     starts, before the ICA runs. "Reload DCP" moves it at once, so in the
//     DCA the line after a "reload DCP and stop" is fetched from the new
//     pointer.
//   - A line's instructions are counted from the first one fetched; the
//     automatic stop comes after the 8th or the 16th.
module cdi_mcd212_control (
    input  logic        clk,
    input  logic        reset,

    input  logic        field,             // one clk: a field starts
    input  logic        ica,               // with `field`: the ICA runs in this one
    input  logic [21:1] ica_at,
    input  logic        retrace_end,       // one clk: the first active line starts
    input  logic        line,              // one clk: an active line has ended and the DCA runs
    input  logic        wide,              // sixteen instructions a line, not eight
    input  logic [21:0] dcp,               // the DCP register

    output logic        fetch_req,         // one word of the DRAM, held until fetch_ack
    output logic [21:1] fetch_addr,
    input  logic        fetch_ack,
    input  logic [15:0] fetch_data,

    output logic        valid,             // one clk: `instr` was fetched and carried out
    output logic [31:0] instr,
    output logic        in_dca
);
    typedef enum logic [1:0] {IDLE, HIGH, LOW} state_t;
    state_t      state;
    logic [21:1] pc;
    logic [21:0] line_at;                  // where the next line's DCA starts
    logic [15:0] high;
    logic [4:0]  count;
    logic        ending;

    assign fetch_req = state != IDLE;
    assign fetch_addr = state == LOW ? pc + 21'd1 : pc;

    wire [31:0] word = {high, fetch_data};
    wire [3:0]  op = word[31:28];
    wire [21:0] pointer = {word[21:2], 2'b00};
    wire        last = count == (wide ? 5'd15 : 5'd7);

    always_ff @(posedge clk) begin
        valid <= 1'b0;
        if (retrace_end && state != IDLE && !in_dca) ending <= 1'b1;

        if (state == HIGH && fetch_ack) begin
            high <= fetch_data;
            state <= LOW;
        end
        if (state == LOW && fetch_ack) begin
            valid <= 1'b1;
            instr <= word;
            pc <= pc + 21'd2;
            count <= count + 5'd1;
            state <= HIGH;
            if (!in_dca) begin
                if (op == 4'd2 || op == 4'd3) line_at <= pointer;
                if (op == 4'd4) pc <= word[21:1];
                // CHOICE: the retrace's end stops the ICA.
                if (op == 4'd0 || op == 4'd3 || op == 4'd5 || ending || retrace_end) state <= IDLE;
            end else begin
                if (op == 4'd3) line_at <= pointer;
                if (op == 4'd0 || op == 4'd3 || op == 4'd5 || last) state <= IDLE;
            end
        end

        if (field) begin
            // CHOICE: the register is the first line's pointer unless the ICA reloads it.
            line_at <= dcp;
            ending <= 1'b0;
            if (ica) begin
                pc <= ica_at;
                in_dca <= 1'b0;
                state <= HIGH;
            end else state <= IDLE;
        end else if (line) begin
            pc <= line_at[21:1];
            line_at <= line_at + 22'd64;
            count <= 5'd0;
            in_dca <= 1'b1;
            state <= HIGH;
        end

        if (reset) begin
            state <= IDLE;
            valid <= 1'b0;
            in_dca <= 1'b0;
            ending <= 1'b0;
        end
    end
endmodule
