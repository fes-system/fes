// Optional, single-shot DE25 diagnostic source. Each ROM word is one
// unmodified BAR offset and dword. The card provides all flow control.
module fes_sst1_player #(
    parameter int DEPTH = 8192,
    parameter string ROM_FILE = "replay_init.hex"
) (
    input  logic clk, reset,
    input  logic [13:0] length,
    output logic host_valid,
    input  logic host_ready,
    output logic [23:0] host_addr,
    output logic [31:0] host_data,
    input  logic busy, failed,
    output logic done
);
    localparam int INDEX_BITS = DEPTH > 1 ? $clog2(DEPTH) : 1;
    // Quartus sizes the initialization file to the entire address space.
    // Use that physical depth even for odd captures. Only length words play.
    (* ramstyle = "M20K" *) logic [55:0] rom [1 << INDEX_BITS];
    if (DEPTH < 1 || DEPTH > 8192) begin : g_invalid_depth
        initial $fatal(1, "invalid SST-1 ROM depth");
    end
    if (ROM_FILE != "") begin : g_static
        initial $readmemh(ROM_FILE,rom);
    end
`ifdef VERILATOR
    // The testbench shares one build across captures and ordinary host runs.
    else begin : g_runtime
        initial begin
            string file_name;
            if ($value$plusargs("sst1_rom=%s",file_name)) $readmemh(file_name,rom);
        end
    end
`endif

    logic fetch;
    logic [INDEX_BITS-1:0] index;
    fes_sst1_sequencer #(.INDEX_BITS(INDEX_BITS)) sequencer (
        .clk, .reset, .length, .busy, .failed, .fetch, .index, .host_valid, .host_ready, .done
    );
    always_ff @(posedge clk) if (fetch) {host_addr,host_data} <= rom[index];
endmodule
