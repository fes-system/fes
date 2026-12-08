module observed_aica_dsp (
    input  logic clk, reset,
    input logic host_valid,host_write,
    input logic [14:0] host_address,
    input logic [1:0] host_mask,
    input logic [15:0] host_data,
    output logic req_ready,reply,fault,program_enabled,
    output logic [15:0] host_rdata,
    input  logic cfg_we,
    input  logic [2:0] cfg_bank,
    input  logic [8:0] cfg_addr,
    input  logic [31:0] cfg_data,
    output logic [31:0] cfg_rdata,
    input  logic sample_valid,
    output logic sample_ready, sample_done, unsupported,
    input logic begin_frame, prefetch, accumulate,
    input logic [3:0] send_lane,
    input logic signed [19:0] send,
    output logic wet_overrun,
    input  logic [1:0][15:0] exts,
    output logic [15:0][15:0] efreg,
    output logic [16:0] mdec,
    output logic [6:0] observe_pc,
    output logic wave_valid, wave_write,
    output logic [20:1] wave_addr,
    output logic [15:0] wave_wdata,
    input  logic wave_ready,
    input  logic [15:0] wave_rdata
);
    wire dsp_accept, mix_read, core_ready, sw_busy, sw_we;
    wire [2:0] sw_bank;
    wire [8:0] sw_addr;
    wire [31:0] sw_data;
    assign sample_ready=core_ready && !sw_busy;
    aica_dsp_regs regs(.clk,.reset,.host_valid,.host_write,.host_address,.host_mask,.host_data,
        .req_ready,.reply,.fault,.program_enabled,.rdata(host_rdata),.dsp_ready(core_ready),.dsp_unsupported(unsupported),.busy(sw_busy),
        .cfg_we(sw_we),.cfg_bank(sw_bank),.cfg_addr(sw_addr),.cfg_data(sw_data),.cfg_rdata);
    wire [3:0] mix_lane;
    wire signed [31:0] mix_value;
    mixs_epoch_ram lanes (.clk, .reset, .begin_frame, .prefetch, .accumulate,
        .finish_frame(sample_valid), .send_lane, .send, .dsp_ready(sample_ready),
        .dsp_release(sample_done || unsupported), .dsp_read(mix_read),
        .dsp_lane(mix_lane), .dsp_accept, .wet_overrun, .dsp_value(mix_value));
    banked_dsp dsp (.clk, .reset,
        .cfg_we(sw_busy ? sw_we : cfg_we), .cfg_bank(sw_busy ? sw_bank : cfg_bank),
        .cfg_addr(sw_busy ? sw_addr : cfg_addr), .cfg_data(sw_busy ? sw_data : cfg_data),
        .cfg_rdata, .sample_valid(dsp_accept), .sample_ready(core_ready), .sample_done, .unsupported,
        .mix_read, .mix_lane, .mix_value, .exts, .efreg, .mdec, .observe_pc,
        .wave_valid, .wave_write, .wave_addr, .wave_wdata, .wave_ready, .wave_rdata);
endmodule
