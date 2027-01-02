// SPDX-License-Identifier: GPL-2.0-or-later
// Byte-level 100 MHz PC/XT memory client over the DE25 PR slot's 128-bit
// HPS DDR window (win_*). Mirrors cores/fes-pcxt/rtl/pcxt_memory.sv semantics:
//   - Clears BIOS warm-boot word 0040:0072 before admitting firmware/CPU work.
//   - Maps 1 MiB guest RAM/ROM at DDR window offsets 0x000000..0x0FFFFF and
//     the 360 KiB floppy image at 0x100000..0x159FFF.
//   - Keeps at most one Avalon-MM read/write in flight and never drops a
//     command mid-waitrequest or mid-response on reset/cold_reset.
// Zero inline register initializers so PR partition synthesis stays clean.
module pcxt_pr_window_memory (
    input  wire         clk,
    input  wire         cold_reset,
    input  wire         reset,
    input  wire         win_grant_valid,
    output wire         initialized,
    output wire         window_idle,
    input  wire         memory_valid,
    output wire         memory_ready,
    input  wire [19:0]  address,
    input  wire [7:0]   wdata,
    input  wire         write_cycle,
    output reg          memory_done,
    output reg  [7:0]   memory_rdata,
    input  wire         firmware_valid,
    output wire         firmware_ready,
    input  wire [15:0]  firmware_address,
    input  wire [7:0]   firmware_data,
    output reg          firmware_done,
    input  wire         disk_load_valid,
    output wire         disk_load_ready,
    input  wire [18:0]  disk_load_address,
    input  wire [7:0]   disk_load_data,
    output reg          disk_load_done,
    input  wire         media_read_valid,
    input  wire         media_read_reset_safe,
    input  wire [18:0]  media_read_addr,
    output reg          media_read_ready,
    output reg  [7:0]   media_read_data,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid
);
    localparam [18:0] DISK_BYTES = 19'h5a000;

    localparam [1:0] S_IDLE     = 2'd0;
    localparam [1:0] S_ISSUE    = 2'd1;
    localparam [1:0] S_WAIT_RSP = 2'd2;

    localparam [2:0] OWNER_MEMORY   = 3'd0;
    localparam [2:0] OWNER_FIRMWARE = 3'd1;
    localparam [2:0] OWNER_LOAD     = 3'd2;
    localparam [2:0] OWNER_MEDIA    = 3'd3;
    localparam [2:0] OWNER_WARM     = 3'd4;
    localparam [2:0] OWNER_NOPHY    = 3'd5;

    reg [1:0] state;
    reg [2:0] owner;
    reg [3:0] held_lane;
    reg       held_write;
    reg       held_media_reset_safe;
    reg       discard;
    reg       warm_flag_cleared;
    reg       cold_pending;
    reg       nophy_is_media;
    reg       memory_seen, firmware_seen, disk_load_seen, media_seen;
    reg       prefer_media, prefer_load;

    wire busy = (state != S_IDLE) || cold_pending;
    assign initialized = win_grant_valid && warm_flag_cleared && !cold_reset && !cold_pending;
    assign window_idle = (state == S_IDLE);

    wire waiting_media  = (!reset || media_read_reset_safe) && media_read_valid && !media_seen;
    wire waiting_memory = !reset && memory_valid && !memory_seen;
    wire waiting_load   = disk_load_valid && !disk_load_seen && disk_load_address < DISK_BYTES && !media_read_valid;

    assign memory_ready = initialized && !reset && !busy && !memory_seen && warm_flag_cleared &&
                          (!waiting_media || !prefer_media) &&
                          (waiting_media || !waiting_load || !prefer_load);
    assign firmware_ready = initialized && reset && !busy && !firmware_seen && warm_flag_cleared;
    assign disk_load_ready = initialized && !busy && !disk_load_seen && warm_flag_cleared &&
                             disk_load_address < DISK_BYTES && !(reset && firmware_valid && !firmware_seen) &&
                             !media_read_valid && (!waiting_memory || prefer_load);

    wire mem_physical   = (address[19:16] < 4'ha) || (address[19:16] == 4'hf && !write_cycle);
    wire media_physical = (media_read_addr < DISK_BYTES);

    always @(posedge clk) begin
        memory_done      <= 1'b0;
        firmware_done    <= 1'b0;
        disk_load_done   <= 1'b0;
        media_read_ready <= 1'b0;

        if (cold_reset) begin
            if (state == S_IDLE) begin
                owner                 <= OWNER_MEMORY;
                held_lane             <= 4'd0;
                held_write            <= 1'b0;
                held_media_reset_safe <= 1'b0;
                discard               <= 1'b0;
                warm_flag_cleared     <= 1'b0;
                cold_pending          <= 1'b0;
                nophy_is_media        <= 1'b0;
                memory_seen           <= 1'b0;
                firmware_seen         <= 1'b0;
                disk_load_seen        <= 1'b0;
                media_seen            <= 1'b0;
                prefer_media          <= 1'b0;
                prefer_load           <= 1'b0;
                memory_rdata          <= 8'hff;
                media_read_data       <= 8'hff;
                win_address           <= 28'd0;
                win_burstcount        <= 8'd0;
                win_read              <= 1'b0;
                win_write             <= 1'b0;
                win_writedata         <= 128'd0;
                win_byteenable        <= 16'd0;
            end else begin
                // Finish the active Avalon beat before re-entering reset cleanly.
                cold_pending <= 1'b1;
                discard      <= 1'b1;
            end
        end else if (cold_pending && state == S_IDLE) begin
            owner                 <= OWNER_MEMORY;
            held_lane             <= 4'd0;
            held_write            <= 1'b0;
            held_media_reset_safe <= 1'b0;
            discard               <= 1'b0;
            warm_flag_cleared     <= 1'b0;
            cold_pending          <= 1'b0;
            nophy_is_media        <= 1'b0;
            memory_seen           <= 1'b0;
            firmware_seen         <= 1'b0;
            disk_load_seen        <= 1'b0;
            media_seen            <= 1'b0;
            prefer_media          <= 1'b0;
            prefer_load           <= 1'b0;
            memory_rdata          <= 8'hff;
            media_read_data       <= 8'hff;
            win_address           <= 28'd0;
            win_burstcount        <= 8'd0;
            win_read              <= 1'b0;
            win_write             <= 1'b0;
            win_writedata         <= 128'd0;
            win_byteenable        <= 16'd0;
        end else begin
            if (!memory_valid || reset) memory_seen <= 1'b0;
            if (!firmware_valid) firmware_seen <= 1'b0;
            if (!disk_load_valid) disk_load_seen <= 1'b0;
            if (!media_read_valid || (reset && !media_read_reset_safe)) media_seen <= 1'b0;
            if (reset && state != S_IDLE &&
                (owner == OWNER_MEMORY || (owner == OWNER_MEDIA && !held_media_reset_safe) ||
                 (owner == OWNER_NOPHY && !held_media_reset_safe))) begin
                discard <= 1'b1;
            end
        end

        case (state)
            S_IDLE: begin
                win_read       <= 1'b0;
                win_write      <= 1'b0;
                win_burstcount <= 8'd0;
                if (!cold_reset && !cold_pending) begin
                    if (win_grant_valid && !warm_flag_cleared) begin
                        state          <= S_ISSUE;
                        owner          <= OWNER_WARM;
                        discard        <= 1'b0;
                        held_write     <= 1'b1;
                        win_address    <= 28'h0000470;
                        win_burstcount <= 8'd1;
                        win_write      <= 1'b1;
                        win_writedata  <= 128'd0;
                        win_byteenable <= 16'h000c;
                    end else if (firmware_valid && firmware_ready) begin
                        state          <= S_ISSUE;
                        owner          <= OWNER_FIRMWARE;
                        discard        <= 1'b0;
                        firmware_seen  <= 1'b1;
                        held_lane      <= firmware_address[3:0];
                        held_write     <= 1'b1;
                        win_address    <= {12'h00f, firmware_address[15:4], 4'd0};
                        win_burstcount <= 8'd1;
                        win_write      <= 1'b1;
                        win_writedata  <= {16{firmware_data}};
                        win_byteenable <= 16'h0001 << firmware_address[3:0];
                    end else if (disk_load_valid && disk_load_ready) begin
                        state          <= S_ISSUE;
                        owner          <= OWNER_LOAD;
                        discard        <= 1'b0;
                        prefer_load    <= 1'b0;
                        disk_load_seen <= 1'b1;
                        held_lane      <= disk_load_address[3:0];
                        held_write     <= 1'b1;
                        win_address    <= {9'h002, disk_load_address[18:4], 4'd0};
                        win_burstcount <= 8'd1;
                        win_write      <= 1'b1;
                        win_writedata  <= {16{disk_load_data}};
                        win_byteenable <= 16'h0001 << disk_load_address[3:0];
                    end else if (memory_valid && memory_ready) begin
                        discard      <= 1'b0;
                        prefer_media <= 1'b1;
                        prefer_load  <= 1'b1;
                        memory_seen  <= 1'b1;
                        if (mem_physical) begin
                            state          <= S_ISSUE;
                            owner          <= OWNER_MEMORY;
                            held_lane      <= address[3:0];
                            held_write     <= write_cycle;
                            win_address    <= {8'h00, address[19:4], 4'd0};
                            win_burstcount <= 8'd1;
                            win_read       <= !write_cycle;
                            win_write      <= write_cycle;
                            win_writedata  <= {16{wdata}};
                            win_byteenable <= write_cycle ? (16'h0001 << address[3:0]) : 16'hffff;
                        end else begin
                            state                 <= S_WAIT_RSP;
                            owner                 <= OWNER_NOPHY;
                            nophy_is_media        <= 1'b0;
                            held_media_reset_safe <= 1'b0;
                        end
                    end else if (win_grant_valid && warm_flag_cleared && waiting_media &&
                                 (!waiting_memory || prefer_media)) begin
                        discard               <= 1'b0;
                        prefer_media          <= 1'b0;
                        media_seen            <= 1'b1;
                        held_media_reset_safe <= media_read_reset_safe;
                        if (media_physical) begin
                            state          <= S_ISSUE;
                            owner          <= OWNER_MEDIA;
                            held_lane      <= media_read_addr[3:0];
                            held_write     <= 1'b0;
                            win_address    <= {9'h002, media_read_addr[18:4], 4'd0};
                            win_burstcount <= 8'd1;
                            win_read       <= 1'b1;
                            win_writedata  <= 128'd0;
                            win_byteenable <= 16'hffff;
                        end else begin
                            state          <= S_WAIT_RSP;
                            owner          <= OWNER_NOPHY;
                            nophy_is_media <= 1'b1;
                        end
                    end
                end
            end

            S_ISSUE: begin
                if (!win_waitrequest) begin
                    win_read       <= 1'b0;
                    win_write      <= 1'b0;
                    win_burstcount <= 8'd0;
                    state          <= S_WAIT_RSP;
                end
            end

            S_WAIT_RSP: begin
                if (owner == OWNER_NOPHY) begin
                    state <= S_IDLE;
                    if (!cold_reset && !discard) begin
                        if (nophy_is_media) begin
                            if (!reset || held_media_reset_safe) begin
                                media_read_ready <= 1'b1;
                                media_read_data  <= 8'hff;
                            end
                        end else if (!reset) begin
                            memory_done  <= 1'b1;
                            memory_rdata <= 8'hff;
                        end
                    end
                end else if (held_write ? win_writeresponsevalid : win_readdatavalid) begin
                    state <= S_IDLE;
                    if (!cold_reset && !cold_pending) begin
                        case (owner)
                            OWNER_WARM: begin
                                if (!discard) warm_flag_cleared <= 1'b1;
                            end
                            OWNER_FIRMWARE: begin
                                firmware_done <= 1'b1;
                            end
                            OWNER_LOAD: begin
                                disk_load_done <= 1'b1;
                            end
                            OWNER_MEMORY: begin
                                if (!reset && !discard) begin
                                    memory_done <= 1'b1;
                                    if (!held_write) memory_rdata <= win_readdata[held_lane * 8 +: 8];
                                end
                            end
                            OWNER_MEDIA: begin
                                if ((!reset || held_media_reset_safe) && !discard) begin
                                    media_read_ready <= 1'b1;
                                    media_read_data  <= win_readdata[held_lane * 8 +: 8];
                                end
                            end
                            default: begin end
                        endcase
                    end
                end
            end

            default: begin
                state     <= S_IDLE;
                win_read  <= 1'b0;
                win_write <= 1'b0;
            end
        endcase

        if (cold_reset && state == S_IDLE) begin
            state <= S_IDLE;
        end
    end
endmodule
