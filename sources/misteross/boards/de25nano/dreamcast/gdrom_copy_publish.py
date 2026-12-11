"""Derive the exact private DE25 GD-ROM copy-on-publish source."""

from hashlib import sha256

KEY = "gdrom_copy_publish"
OUTPUT_KEY = "gdrom_copy_publish_rtl_sha256"
RECORD_KEYS = frozenset((KEY, OUTPUT_KEY))
POLICY = "de25-three-slot-copy-publish-v1"
SNAPSHOT_STORAGE = "de25-explicit-18x32-m20k-v1"
RAW_SHA256 = "4d949a5e9df070656c0eaabaa6b987cef0d7c76533a6fe7e6fd42d73c49960a7"
OUTPUT_SHA256 = "f3d0aab9f50c48f0931154086e89c5cb2d6071f30e38e3afe871688cb8346a66"
RTL = "fes_dreamcast_gdrom.sv"
SOURCES = ("gdrom_copy_publish.py",)
MACRO = "set_global_assignment -name VERILOG_MACRO FES_DE25_GDROM_COPY_PUBLISH=1"


def derive(exact):
    if sha256(exact).hexdigest() != RAW_SHA256:
        raise ValueError("raw GD-ROM source differs from reviewed input")
    s=exact.decode()
    def rep(a, b):
        nonlocal s
        if s.count(a) != 1:
            raise ValueError("ambiguous GD-ROM copy-on-publish derivation anchor")
        s = s.replace(a, b)
    def wrap(a):
        rep(a,'`ifndef FES_DE25_GDROM_SNAPSHOT_M20K\n'+a+'`endif\n')
    wrap('    logic [24:0] last_address;\n')
    rep('    logic [31:0] scan_tick, scan_seq;\n    logic [5:0][31:0] completed;','''    logic [31:0] scan_seq;
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
    logic [31:0] scan_tick;
    logic [5:0][31:0] completed;
`endif''')
    for a in ("            completed <= '0;\n", "            last_address <= 0;\n            scan_tick <= 0;\n",
              '                completed <= {retired_raster[2:1], write_stalls, ticks,\n                              raster_start[retired_slot], retired_raster[0]};\n',
              '                scan_tick <= ticks;\n',
              '                last_address <= {scanout_field, scanout_address};\n',
              '            if (trace_render[0])\n                ta_raster <= {ta_counts[ta_pending_param[2]], ta_kick,\n                              {6\'b0, ta_pending_param, ta_pending_region},\n                              {7\'b0, fb_pending_sof}, ta_pending_request, frame_seq + 32\'d1};\n'):
        wrap(a)
    rep('    logic [7:0][31:0] ta_raster;\n`ifndef FES_DE25_GDROM_SNAPSHOT_M20K','`ifndef FES_DE25_GDROM_SNAPSHOT_M20K\n    logic [7:0][31:0] ta_raster;')
    rep("            {ta_kick, ta_raster, ta_reset_previous, ta_reset_count} <= '0;",'''            {ta_kick, ta_reset_previous, ta_reset_count} <= '0;
`ifndef FES_DE25_GDROM_SNAPSHOT_M20K
            ta_raster <= '0;
`endif''')
    a=s.index('    // Both profiles publish together.')
    b=s.index('    always_comb begin\n        profile_word',a)
    s=s[:a]+'''    // Three 16-word banks groups retain their producer's most recent payload
    // and separately the published version. The host selector freezes
    // pointers to pre-edge values, even if a producer updates on that edge.
    // The fourth group snapshots the live TA request counter on publication.
    logic profile_present, profile_response, profile_response_data_valid;
    logic [1:0] request_published_slot;
    wire [1:0] request_write_slot = request_published_slot == 2 ? 2'd0 : request_published_slot + 2'd1;
    wire profile_publish = !reset && select_trace && host_writedata[7:0] == 8'h90;
    logic [4:0] profile_word, profile_response_word;
    logic [2:0] profile_live_valid, profile_published_valid;
    logic [2:0][1:0] profile_live_slot, profile_published_slot, profile_write_slot;
    wire [2:0] profile_update = {trace_render[0], scanout_latch, trace_render[1]} &
                                 {3{!reset && running}};
    wire [17:0][31:0] profile_input = {
        ta_requests,
        ta_counts[ta_pending_param[2]], ta_kick,
        {6'b0, ta_pending_param, ta_pending_region}, {7'b0, fb_pending_sof},
        ta_pending_request, frame_seq + 32'd1,
        {7'b0, scanout_field, scanout_address}, ticks, scan_seq + 32'd1,
        retired_raster[2:1], write_stalls, ticks, raster_start[retired_slot], retired_raster[0]
    };
    logic [17:0][31:0] profile_output;
    wire [31:0] profile_data = profile_response_data_valid ? profile_output[profile_response_word] : 32'd0;
    for (genvar group = 0; group < 3; group++) begin : gen_profile_group
        // Never write the continuously sampled read slot, even on a publish
        // or reset edge. Never write the previous live slot either, because
        // the host may publish it at the very same edge.
        assign profile_write_slot[group] =
            profile_live_slot[group] != 0 && profile_published_slot[group] != 0 ? 2'd0 :
            profile_live_slot[group] != 1 && profile_published_slot[group] != 1 ? 2'd1 : 2'd2;
        always_ff @(posedge clk) begin
            if (reset) begin
                profile_live_slot[group] <= 0;
                profile_published_slot[group] <= 0;
                profile_published_valid[group] <= 0;
            end else begin
                if (profile_update[group])
                    profile_live_slot[group] <= profile_write_slot[group];
                if (profile_publish) begin
                    profile_published_slot[group] <= profile_live_slot[group];
                    profile_published_valid[group] <= profile_live_valid[group];
                end
            end
            if (reset || !running)
                profile_live_valid[group] <= 0;
            else if (profile_update[group])
                profile_live_valid[group] <= 1;
        end
`ifdef VERILATOR
        assert property (@(posedge clk) profile_update[group] |->
            (profile_write_slot[group] != profile_published_slot[group] &&
             profile_write_slot[group] != profile_live_slot[group]));
`endif
    end
'''+s[b:]
    a=s.index('            profile_slot <= 0;')
    b=s.index('`else\n        if (reset) ta_snapshot',a)
    s=s[:a]+'''            request_published_slot <= 0;
            profile_response <= 0;
            profile_response_word <= 0;
            profile_response_data_valid <= 0;
        end else begin
            if (profile_publish) begin
                profile_present <= 1;
                request_published_slot <= request_write_slot;
            end
            profile_response <= profile_read;
            if (profile_read) begin
                profile_response_word <= profile_word;
                profile_response_data_valid <= profile_word < 5'd6 ? profile_published_valid[0] :
                                               profile_word < 5'd9 ? profile_published_valid[1] :
                                               profile_word < 5'd17 ? profile_published_valid[2] : 1'b1;
            end
        end
    end
    for (genvar bank = 0; bank < 18; bank++) begin : gen_profile_history
        if (bank == 17) begin : requests
            fes_dreamcast_profile_m20k snapshot(
                .clk, .write_enable(profile_publish), .write_slot({2'b0, request_write_slot}),
                .write_data(profile_input[bank]), .read_slot({2'b0, request_published_slot}),
                .read_data(profile_output[bank]));
        end else begin : producer
            localparam int GROUP = bank < 6 ? 0 : bank < 9 ? 1 : 2;
            fes_dreamcast_profile_m20k snapshot(
                .clk, .write_enable(profile_update[GROUP]), .write_slot({2'b0, profile_write_slot[GROUP]}),
                .write_data(profile_input[bank]), .read_slot({2'b0, profile_published_slot[GROUP]}),
                .read_data(profile_output[bank]));
        end
    end
'''+s[b:]
    # Keep exact instance names consumed by old receipt parser, parameter-select upfront.
    a=s.index('        if (bank == 17) begin : requests')
    b=s.index('`else\n        if (reset) ta_snapshot',a)
    s=s[:a]+'''        localparam int GROUP = bank < 6 ? 0 : bank < 9 ? 1 : 2;
        wire write_enable = bank == 17 ? profile_publish : profile_update[GROUP];
        wire [1:0] write_slot = bank == 17 ? request_write_slot : profile_write_slot[GROUP];
        wire [1:0] read_slot = bank == 17 ? request_published_slot : profile_published_slot[GROUP];
        fes_dreamcast_profile_m20k snapshot(
            .clk, .write_enable, .write_slot({2'b0, write_slot}),
            .write_data(profile_input[bank]), .read_slot({2'b0, read_slot}),
            .read_data(profile_output[bank]));
'''+s[b:]
    rep('profile_response ? profile_output[profile_response_group] :','profile_response ? profile_data :')
    rep('                host_other_readdata <= profile_output[profile_response_group];','                host_other_readdata <= profile_data;')
    s=s.replace('Three 16-word banks groups','Three groups of 16-word banks')
    output = s.encode()
    if sha256(output).hexdigest() != OUTPUT_SHA256:
        raise ValueError("generated GD-ROM copy-on-publish source differs from reviewed output")
    return output
