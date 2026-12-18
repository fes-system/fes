// Board-facing handoff for a Dreamcast CPU HDMI capture profile.
// Both sides of the granted window writer run in the Dreamcast fabric clock.
module fes_dreamcast_frame_capture_window (
    input  logic clk, reset_n, hold, grant_valid,
    input  logic [31:0] grant_base,
    input  logic fault_clear,
    output logic window_idle,
    output logic [2:0] fault_port,
    output logic fault_no_grant, fault_outside,

    input  logic frame_start, fb_enable, scanout_239_enable,
    input  logic [1:0] fb_depth,
    input  logic [29:0] fb_size,
    input  logic [23:0] fb_address,
    output logic scanout_latch, capture_busy, capture_drop, capture_fault,
    output logic memory_read,
    output logic [22:4] memory_address,
    output logic [7:0] memory_beats_after_first,
    input  logic memory_ready, memory_fault,
    input  logic [127:0] memory_pixels,

    output logic win_write, win_read,
    output logic [31:0] win_address,
    output logic [7:0] win_burstcount,
    output logic [127:0] win_writedata,
    output logic [15:0] win_byteenable,
    input  logic win_waitrequest, win_writeresponsevalid,
    input  logic [1:0] win_response
);
    logic avm_write;
    logic [27:0] avm_address;
    // The host grants one aligned 256 MiB window. The exporter generates only
    // fixed offsets within its three 2 MiB slots, starting at 10 MiB.
    logic [19:0] base_page;
    wire grant_in_range = grant_base[11:0] == 0 && grant_base <= 32'hf0000000;
    wire grant_matches = grant_valid && grant_in_range && grant_base[31:12] == base_page;
    wire stop_capture = hold || !grant_valid || !grant_in_range ||
                        (!window_idle && !grant_matches);

    always_ff @(posedge clk) begin
        if (!reset_n) begin
            base_page <= 0;
            fault_no_grant <= 0;
            fault_outside <= 0;
        end else begin
            if (window_idle && !stop_capture)
                base_page <= grant_base[31:12];
            if (fault_clear) begin
                fault_no_grant <= 0;
                fault_outside <= 0;
            end
            if ((!hold || !window_idle) && !grant_valid)
                fault_no_grant <= 1;
            if (grant_valid && ((!hold && !grant_in_range) ||
                (!window_idle && !grant_matches)))
                fault_outside <= 1;
        end
    end

    // Hold drains an offered burst, including its response. The window
    // controller keeps the grant installed until window_idle acknowledges it.
    assign win_write = avm_write && grant_matches;
    assign win_read = 0;
    assign win_address = {base_page, 12'd0} + {avm_address, 4'd0};
    assign fault_port = fault_no_grant || fault_outside ? 3'b001 : 3'b000;

    fes_dreamcast_frame_export capture (
        .clk, .reset(!reset_n), .hold(stop_capture), .window_idle,
        .frame_start, .fb_enable, .scanout_239_enable,
        .fb_depth, .fb_size, .fb_address, .scanout_latch, .capture_busy, .capture_drop, .capture_fault,
        .memory_read, .memory_address, .memory_beats_after_first, .memory_ready, .memory_fault, .memory_pixels,
        .avm_write, .avm_address, .avm_burstcount(win_burstcount), .avm_writedata(win_writedata),
        .avm_byteenable(win_byteenable), .avm_waitrequest(win_waitrequest || !grant_matches),
        .write_response_valid(win_writeresponsevalid), .write_response_error(win_response != 2'b00)
    );
endmodule
