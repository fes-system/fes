// SPDX-License-Identifier: GPL-2.0-or-later
// Shared MOS6581/MOS8580 combined-waveform lookup for the sequenced SID voices: one
// two-edge registered read of the selected die's four pinned reSID sample tables. The
// pulse/triangle table is indexed with the requesting voice's ring XOR.
// Table data and provenance: c64_sid_combined_waves.vh, c64_sid_8580_waves.vh and c64_sid.COPYING.
// mem2reg keeps the sparse tables in logic, bypassing the pinned Intel legacy
// BRAM mapper that would otherwise infer asynchronous M10K reads.
module c64_sid_wave_tables (
    input wire clk,
    input wire sid_8580,
    input wire [11:0] phase_index,
    input wire ring_xor,
    output reg [47:0] lookup_tables
);
    `include "c64_sid_combined_waves.vh"
    `include "c64_sid_8580_waves.vh"
    (* ram_style = "logic", mem2reg *) reg [11:0] mos6581_triangle_saw_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos6581_pulse_triangle_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos6581_pulse_saw_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos6581_pulse_triangle_saw_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos8580_triangle_saw_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos8580_pulse_triangle_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos8580_pulse_saw_words[0:4095];
    (* ram_style = "logic", mem2reg *) reg [11:0] mos8580_pulse_triangle_saw_words[0:4095];
    integer table_index;
    initial for(table_index=0;table_index<4096;table_index=table_index+1) begin
        mos6581_triangle_saw_words[table_index]=combined_triangle_saw(12'(table_index));
        mos6581_pulse_triangle_words[table_index]=combined_pulse_triangle(12'(table_index));
        mos6581_pulse_saw_words[table_index]=combined_pulse_saw(12'(table_index));
        mos6581_pulse_triangle_saw_words[table_index]=combined_pulse_triangle_saw(12'(table_index));
        mos8580_triangle_saw_words[table_index]=mos8580_combined_triangle_saw(12'(table_index));
        mos8580_pulse_triangle_words[table_index]=mos8580_combined_pulse_triangle(12'(table_index));
        mos8580_pulse_saw_words[table_index]=mos8580_combined_pulse_saw(12'(table_index));
        mos8580_pulse_triangle_saw_words[table_index]=mos8580_combined_pulse_triangle_saw(12'(table_index));
    end
    // The index is registered first so the table cone starts at a register;
    // the requesting voice finishes two edges after its request.
    reg [11:0] index_q=0;reg ring_q=0;
    always @(posedge clk) begin
        index_q<=phase_index;ring_q<=ring_xor;
        lookup_tables<=sid_8580 ?
            {mos8580_triangle_saw_words[index_q],
             mos8580_pulse_triangle_words[index_q ^ {ring_q,11'b0}],
             mos8580_pulse_saw_words[index_q],
             mos8580_pulse_triangle_saw_words[index_q]} :
            {mos6581_triangle_saw_words[index_q],
             mos6581_pulse_triangle_words[index_q ^ {ring_q,11'b0}],
             mos6581_pulse_saw_words[index_q],
             mos6581_pulse_triangle_saw_words[index_q]};
    end
endmodule
