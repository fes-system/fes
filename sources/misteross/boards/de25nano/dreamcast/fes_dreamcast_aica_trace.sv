// Passive capture around the latest acknowledged AICA reset write. The two
// clocks are phase-related PLL outputs and transfers between them are timed.
module fes_dreamcast_aica_trace (
    input  logic clk, cpu_clk, reset, trigger, capture_live,
    input  logic [15:0] token,
    input  logic [31:0] retired_pc, fault_pc,
    input  logic [3:0] fault,
    input  logic [27:0] bus_flags,
    input  logic [31:0] bus_address, bus_rdata,
    input  logic [28:0] g2_address,
    input  logic [31:0] g2_wdata,
    input  logic [7:0] index,
    output logic [31:0] data, status, identity
);
    logic [31:0] cpu_retired_pc, cpu_fault_pc, sampled_pc, sampled_fault_pc;
    logic [3:0] cpu_fault, sampled_fault;
    always_ff @(posedge cpu_clk) begin
        cpu_retired_pc <= retired_pc;
        cpu_fault_pc <= fault_pc;
        cpu_fault <= fault;
    end
    always_ff @(posedge clk) begin
        sampled_pc <= cpu_retired_pc;
        sampled_fault_pc <= cpu_fault_pc;
        sampled_fault <= cpu_fault;
    end

    // Slot zero is the trigger. Slots 1–11 record the first bus transitions.
    // Slots 12–15 preserve later snapshots even when no bus signal changes.
    logic [255:0] samples [16];
    logic [255:0] saved_sample, live_sample;
    logic [31:0] elapsed;
    logic [15:0] triggers, trigger_token;
    logic [3:0] event_count;
    logic [2:0] timed_count;
    logic [28:0] previous_g2;
    logic [31:0] previous_address;
    logic [27:0] previous_flags;
    logic active, saved_valid;
    wire [31:0] address = bus_flags[0] || bus_flags[2] ? bus_address : 32'b0;
    wire [28:0] g2 = bus_flags[3] ? g2_address : 29'b0;
    wire [31:0] next_elapsed = elapsed + 1'b1;
    wire bus_changed = {address, g2, bus_flags} != {previous_address, previous_g2, previous_flags};
    wire timed = next_elapsed == 32'd32 || next_elapsed == 32'd1024 ||
                 next_elapsed == 32'd32768 || next_elapsed == 32'd1048576;
    wire capture_timed = active && timed && timed_count < 3'd4;
    wire capture_event = active && bus_changed && event_count < 4'd12;
    wire [3:0] slot = trigger ? 4'd0 : capture_timed ? {2'b11, timed_count[1:0]} : event_count;
    wire [223:0] sample = {bus_flags[3] ? g2_wdata : 32'b0, 3'b0, g2,
                          bus_flags[2] ? bus_rdata : 32'b0, sampled_fault, bus_flags,
                          address, sampled_fault_pc, sampled_pc};

    assign status = {triggers, 8'b0, event_count, timed_count, active};
    assign identity = {16'ha1ca, trigger_token};
    wire [255:0] selected = index[7] ? live_sample : saved_sample;
    assign data = index[7] || saved_valid ? selected[32 * index[2:0] +: 32] : 32'b0;

    always_ff @(posedge clk) begin
        if (trigger || capture_timed || capture_event)
            samples[slot] <= {trigger ? 32'b0 : next_elapsed, sample};
        saved_sample <= samples[index[6:3]];
        saved_valid <= index[6:3] < event_count ||
                       (index[6:5] == 2'b11 && {1'b0, index[4:3]} < timed_count);
        if (capture_live)
            live_sample <= {elapsed, sample};
        {previous_address, previous_g2, previous_flags} <= {address, g2, bus_flags};
        if (reset) begin
            elapsed <= 0;
            triggers <= 0;
            trigger_token <= 0;
            event_count <= 0;
            timed_count <= 0;
            active <= 0;
        end else if (trigger) begin
            elapsed <= 0;
            triggers <= triggers + 1'b1;
            trigger_token <= token;
            event_count <= 1;
            timed_count <= 0;
            active <= 1;
        end else if (active) begin
            if (!(&elapsed))
                elapsed <= next_elapsed;
            if (capture_timed)
                timed_count <= timed_count + 1'b1;
            else if (capture_event)
                event_count <= event_count + 1'b1;
        end
    end
endmodule
