// SPDX-License-Identifier: GPL-2.0-or-later
// reSID source-oracle replay; see ../rtl/c64_sid.COPYING and the core README.
module oscillator_sim_top (
 input wire clk,reset,phi,we,
 input wire [2:0] addr,
 input wire [7:0] din,
 output wire [11:0] waveform,pulse,pw,
 output wire [7:0] osc,control,
 output wire [23:0] phase,
 output wire [22:0] lfsr,
 output wire [15:0] freq,reset_count,
 output wire [17:0] fade_count,
 output wire [1:0] shift_pipe
);
 c64_sid_oscillator dut(.clk(clk),.sid_8580(1'b0),.reset(reset),.phi(phi),.we(we),.stage(1'b0),.lookup_request(),.lookup_index(),.lookup_ring_xor(),.lookup_tables(48'd0),.addr(addr),.din(din),.sync_clear(1'b0),.source_msb(phi ? dut.phase_advanced[23] : dut.q.phase[23]),.source_write_msb(we && addr==4 && !dut.q.control[3] && din[3] ? 1'b0 : (phi ? dut.phase_feedback[23] : dut.q.phase[23])),.phase_now(),.phase_advanced(),.phase_feedback(),.msb_rising(),.sync_enabled(),.waveform(waveform),.clocked_waveform(),.osc(osc));
 assign phase=dut.q.phase;
 assign freq=dut.q.freq;
 assign pw=dut.q.pw;
 assign control=dut.q.control;
 assign lfsr=dut.q.lfsr;
 assign shift_pipe=dut.q.shift_pipe;
 assign reset_count=dut.q.reset_count;
 assign fade_count=dut.q.fade_count;
 assign pulse=dut.q.pulse;
endmodule
