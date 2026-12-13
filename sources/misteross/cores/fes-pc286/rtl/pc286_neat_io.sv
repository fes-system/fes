// SPDX-License-Identifier: MIT
// C&T CS8221 data book (Oct 1987), 82C211 normal mode, figs 1.6, 1.8.
// A 24 MHz CLK2IN drives the CPU and BCLK = CLK2IN/2. Count BCLK
// enables, never fabric edges. SYSCLK is the free-running BCLK/2.
module pc286_neat_io (
    input wire clk, reset, cpu_tick, sysclk,
    input wire io_valid, io_write, inta_valid,
    input wire [15:0] io_port, io_wdata,
    input wire io_word,
    output wire io_done, inta_done,
    output wire [15:0] io_rdata,
    output logic [15:0] port,
    output logic cycle_write, cycle_word, cycle_inta,
    output wire [15:0] cycle_wdata,
    output wire cs, strobe, cycle_access, vga_valid,
    input wire vga_done,
    input wire [15:0] cycle_rdata,
    output wire ram_wait,
    output wire [1:0] rom_waits
);
    // Only the wait-state fields of RA2 and RB7 are implemented. The
    // normal-mode clock select and one BCLK I/O command delay are fixed.
    logic [7:0] index;
    logic [3:0] at_waits; // {16-bit waits, 8-bit waits minus 2}
    logic [2:0] local_waits;
    assign ram_wait = local_waits[2];
    assign rom_waits = local_waits[1:0];

    logic busy, split, second, vga_accepted;
    logic [15:0] data;
    logic [7:0] first_byte, vga_byte;
    logic [3:0] elapsed;
    wire vga = !cycle_inta && port >= 16'h03b0 && port <= 16'h03df;
    wire [2:0] waits = cycle_word ? {1'b0, at_waits[3:2]} :
                                   3'd2 + {1'b0, at_waits[1:0]};
    // Ts has already selected a non-local cycle. Align AT-Ts to the
    // next rising SYSCLK. AT-Ts and each AT-Tc last two BCLKs.
    // The delay shifts the leading edge, not the READY edge.
    wire aligned = elapsed != 0 || sysclk;
    wire terminal = elapsed == 4'd3 + {waits, 1'b0};
    assign cs = busy && !vga;
    wire command = busy && elapsed >= 3;
    assign strobe = command && !vga;
    assign vga_valid = command && vga && !vga_accepted;
    // A slow VGA port can extend the command by whole AT-Tc states.
    wire finish = command && terminal && cpu_tick && !sysclk &&
                  (!vga || vga_accepted || vga_done);
    assign cycle_access = finish && !vga;
    assign io_done = finish && !cycle_inta && !split;
    assign inta_done = finish && cycle_inta;
    assign cycle_wdata = second ? {8'd0, data[15:8]} : data;
    wire [7:0] cfg_byte = index == 8'h62 ? {2'd0, at_waits, 2'd0} :
                          index == 8'h6b ? {2'd0, ram_wait, 3'd0, rom_waits} : 8'hff;
    wire [7:0] read_byte = port == 16'h23 ? cfg_byte :
                           vga && vga_accepted ? vga_byte : cycle_rdata[7:0];
    assign io_rdata = cycle_word ? cycle_rdata :
                      second ? {read_byte, first_byte} : {8'hff, read_byte};

    always_ff @(posedge clk) begin
        if (reset) begin
            busy <= 0;
            port <= 0;
            cycle_inta <= 0;
            cycle_write <= 0;
            cycle_word <= 0;
            elapsed <= 0;
            split <= 0;
            second <= 0;
            data <= 0;
            first_byte <= 0;
            vga_accepted <= 0;
            vga_byte <= 0;
            index <= 0;
            at_waits <= 4'hf;
            local_waits <= 3'h7;
        end else if (!busy) begin
            if (io_valid || inta_valid) begin
                busy <= 1;
                port <= inta_valid ? 0 : io_port;
                cycle_inta <= inta_valid;
                cycle_write <= io_write && !inta_valid;
                cycle_word <= !inta_valid && io_word && io_port == 16'h1f0;
                split <= !inta_valid && io_word && io_port != 16'h1f0;
                second <= 0;
                data <= io_wdata;
                elapsed <= 0;
            end
        end else begin
            if (vga_valid && vga_done) begin
                vga_accepted <= 1;
                vga_byte <= cycle_rdata[7:0];
            end
            if (cpu_tick && aligned && !terminal) elapsed <= elapsed + 1'd1;
            if (finish) begin
                if (cycle_write && port == 16'h22) index <= cycle_wdata[7:0];
                if (cycle_write && port == 16'h23) begin
                    if (index == 8'h62) at_waits <= cycle_wdata[5:2];
                    if (index == 8'h6b) local_waits <= {cycle_wdata[5], cycle_wdata[1:0]};
                end
                vga_accepted <= 0;
                busy <= split;
                if (split) begin
                    // Bus conversion. Keep the CPU waiting while the high
                    // byte gets its own command at the adjacent address.
                    port <= port + 1'd1;
                    second <= 1;
                    split <= 0;
                    first_byte <= read_byte;
                    elapsed <= 0;
                end
            end
        end
    end
endmodule
