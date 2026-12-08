// All ports are in the mixer/DSP clock domain. The dry producer never waits.
// A frame publishes only when the DSP can acquire it on that clock edge.
// Host MMIO targets the last committed epoch, never the active writer.
// The owner adapter blocks host access while the DSP reads or publishes.
module mixs_epoch_ram (
    input logic clk, reset,
    input logic begin_frame, prefetch, accumulate, finish_frame,
    input logic [3:0] send_lane,
    input logic signed [19:0] send,
    input logic dsp_ready, retain_for_dsp, dsp_release, dsp_read,
    input logic host_read, host_write,
    input logic [3:0] host_lane,
    input logic signed [25:0] host_wdata,
    output logic signed [25:0] host_rdata,
    input logic [3:0] dsp_lane,
    output logic dsp_accept, wet_overrun,
    output logic signed [31:0] dsp_value
);
    logic writer_bank, reader_bank, reader_owned;
    logic [15:0] valid_lanes [2];
    logic mixer_valid_q, dsp_valid_q, host_valid_q;
    logic signed [25:0] words_q [2];
    wire signed [25:0] old_sum = mixer_valid_q ? words_q[writer_bank] : 26'sd0;
    wire signed [25:0] new_sum = old_sum + {{6{send[19]}}, send};
    assign dsp_value = dsp_valid_q ? 32'($signed(words_q[reader_bank])) : 32'sd0;
    assign host_rdata = host_valid_q ? words_q[reader_bank] : 26'sd0;
    assign dsp_accept = !reset && finish_frame && dsp_ready && (!reader_owned || dsp_release);

    for (genvar bank=0;bank<2;++bank) begin : lane_bank
        (* ramstyle = "M20K, no_rw_check" *) logic signed [25:0] words [16];
        wire mixer_rd = prefetch && writer_bank == 1'(bank);
        wire reader_rd = dsp_read && reader_owned && reader_bank == 1'(bank);
        wire host_rd = host_read && reader_bank == 1'(bank);
        wire mixer_wr = accumulate && writer_bank == 1'(bank);
        wire host_wr = host_write && reader_bank == 1'(bank);
        always_ff @(posedge clk) begin
            if (mixer_rd || reader_rd || host_rd)
                words_q[bank] <= words[mixer_rd ? send_lane : host_rd ? host_lane : dsp_lane];
            if (mixer_wr || host_wr)
                words[mixer_wr ? send_lane : host_lane] <= mixer_wr ? new_sum : host_wdata;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            writer_bank <= 0;
            reader_bank <= 1;
            reader_owned <= 0;
            valid_lanes[0] <= 0;
            valid_lanes[1] <= 0;
            mixer_valid_q <= 0;
            dsp_valid_q <= 0;
            host_valid_q <= 0;
            wet_overrun <= 0;
        end else begin
            if (begin_frame) valid_lanes[writer_bank] <= 0;
            if (prefetch) mixer_valid_q <= valid_lanes[writer_bank][send_lane];
            if (accumulate) valid_lanes[writer_bank][send_lane] <= 1;
            if (dsp_read && reader_owned) dsp_valid_q <= valid_lanes[reader_bank][dsp_lane];
            if (host_read) host_valid_q <= valid_lanes[reader_bank][host_lane];
            if (host_write) valid_lanes[reader_bank][host_lane] <= 1;
            if (dsp_release) reader_owned <= 0;
            if (dsp_accept) begin
                reader_bank <= writer_bank;
                writer_bank <= !writer_bank;
                reader_owned <= retain_for_dsp;
                dsp_valid_q <= 0;
            end
            if (finish_frame && !dsp_accept) wet_overrun <= 1;
        end
    end
endmodule
