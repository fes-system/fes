// SPDX-License-Identifier: GPL-2.0-or-later
// Atari 520ST PR-slot memory controller over the 256 MiB HPS DDR SMMU window
// (fes.memory.hps-ddr, 128-bit Avalon-MM master -> fes_de25_pr_core_bridge).
//
// Preserves st_memory's 5-client fair round-robin arbitration and held-request
// one-clock ready-pulse handshake while running completely inside slot_inst on
// the 100 MHz system clock domain with synchronous reset hygiene (Agilex 5 PR).
//
// DDR window byte map (16-byte aligned beats, big-endian 68000 halfword lanes):
//   0x000000 .. 0x07FFFF : 512 KiB ST RAM         (words 0x00000 .. 0x3FFFF)
//   0x080000 .. 0x14CFFF : 820 KiB writable .st   (words 0x00000 .. 0x667FF)
//   0x180000 .. 0x1AFFFF : 192 KiB TOS / diag ROM (words 0x00000 .. 0x17FFF)
module atari_st_pr_window_memory (
    input  wire         clk,
    input  wire         reset,
    input  wire         win_grant_valid,
    output wire         initialized,

    input  wire         cpu_req,
    input  wire         cpu_rom,
    input  wire [18:1]  cpu_addr,
    input  wire         cpu_write,
    input  wire [15:0]  cpu_wdata,
    input  wire [1:0]   cpu_byte_enable,
    output reg          cpu_ready,
    output reg  [15:0]  cpu_rdata,

    input  wire         video_req,
    input  wire [18:1]  video_addr,
    output reg          video_ready,
    output reg  [15:0]  video_rdata,

    input  wire         dma_req,
    input  wire [23:0]  dma_addr,
    input  wire         dma_write,
    input  wire [15:0]  dma_wdata,
    input  wire [1:0]   dma_byte_enable,
    output reg          dma_ready,
    output reg  [15:0]  dma_rdata,

    input  wire         media_write_req,
    input  wire [19:1]  media_write_addr,
    input  wire [15:0]  media_write_wdata,
    input  wire [1:0]   media_write_byte_enable,
    output reg          media_write_ready,

    input  wire         media_read_req,
    input  wire [19:0]  media_read_addr,
    output reg          media_read_ready,
    output reg  [7:0]   media_read_rdata,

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
    localparam [2:0] CPU         = 3'd0,
                     VIDEO       = 3'd1,
                     DMA         = 3'd2,
                     MEDIA_WRITE = 3'd3,
                     MEDIA_READ  = 3'd4;

    localparam [2:0] ST_IDLE        = 3'd0,
                     ST_WAIT_ACCEPT = 3'd1,
                     ST_WAIT_RESP   = 3'd2,
                     ST_EMPTY       = 3'd3,
                     ST_REARM       = 3'd4;

    localparam [1:0] TARGET_RAM   = 2'd0,
                     TARGET_MEDIA = 2'd1,
                     TARGET_ROM   = 2'd2;

    wire unused_dma_byte0 = dma_addr[0];

    assign initialized = !reset && win_grant_valid;

    wire [4:0] requests = {media_read_req, media_write_req, dma_req, video_req, cpu_req};
    reg  [4:0] seen;
    reg  [2:0] cursor, owner;
    reg  [2:0] state;

    // Cyclic precedence identical in structure to st_memory.sv.
    wire [4:0] eligible = requests & ~seen;
    wire [4:0] winner;
    genvar client, other;
    generate
        for (client = 0; client < 5; client = client + 1) begin : gen_arb
            wire [4:0] pred;
            for (other = 0; other < 5; other = other + 1) begin : gen_pred
                if (other < client) begin : lower
                    assign pred[other] = cursor <= 3'(other) || cursor > 3'(client);
                end else if (other > client) begin : higher
                    assign pred[other] = cursor <= 3'(other) && cursor > 3'(client);
                end else begin : self
                    assign pred[other] = 1'b0;
                end
            end
            assign winner[client] = eligible[client] && !( |(eligible & pred) );
        end
    endgenerate

    wire [2:0] selected = {winner[4], winner[3] | winner[2], winner[3] | winner[1]};
    wire [2:0] next_cursor = (selected == MEDIA_READ) ? CPU : (selected + 3'd1);

    wire dma_in_range         = ~|dma_addr[23:19] && |dma_addr[18:3];
    wire media_write_in_range = media_write_addr[19:12] < 8'hcd;
    wire media_read_in_range  = media_read_addr[19:12]  < 8'hcd;

    wire selected_in_range =
        winner[CPU]         ? 1'b1 :
        winner[VIDEO]       ? 1'b1 :
        winner[DMA]         ? dma_in_range :
        winner[MEDIA_WRITE] ? media_write_in_range :
        winner[MEDIA_READ]  ? media_read_in_range : 1'b0;

    // 1-entry 128-bit read caches for video scanline fetches and CPU ROM fetches.
    reg         vid_cache_valid;
    reg [14:0]  vid_cache_tag;
    reg [127:0] vid_cache_data;

    reg         rom_cache_valid;
    reg [13:0]  rom_cache_tag;
    reg [127:0] rom_cache_data;

    wire vid_cache_hit = winner[VIDEO] && vid_cache_valid && (video_addr[18:4] == vid_cache_tag);
    wire rom_cache_hit = winner[CPU] && cpu_rom && !cpu_write && !cpu_addr[18] &&
                         rom_cache_valid && (cpu_addr[17:4] == rom_cache_tag);

    reg        held_write, held_odd, discard;
    reg [1:0]  held_target;
    reg [2:0]  held_lane;
    reg [14:0] held_tag;

    function automatic [15:0] lane_word(input [127:0] beat, input [2:0] lane);
        case (lane)
            3'd0: lane_word = beat[15:0];
            3'd1: lane_word = beat[31:16];
            3'd2: lane_word = beat[47:32];
            3'd3: lane_word = beat[63:48];
            3'd4: lane_word = beat[79:64];
            3'd5: lane_word = beat[95:80];
            3'd6: lane_word = beat[111:96];
            3'd7: lane_word = beat[127:112];
        endcase
    endfunction

    function automatic [15:0] lane_byteenable(input [2:0] lane, input [1:0] be);
        case (lane)
            3'd0: lane_byteenable = {14'd0, be};
            3'd1: lane_byteenable = {12'd0, be, 2'd0};
            3'd2: lane_byteenable = {10'd0, be, 4'd0};
            3'd3: lane_byteenable = {8'd0,  be, 6'd0};
            3'd4: lane_byteenable = {6'd0,  be, 8'd0};
            3'd5: lane_byteenable = {4'd0,  be, 10'd0};
            3'd6: lane_byteenable = {2'd0,  be, 12'd0};
            3'd7: lane_byteenable = {be, 14'd0};
        endcase
    endfunction

    // Combinational selection of outgoing DDR command for the winning client.
    reg [27:0] req_addr;
    reg        req_write, req_odd;
    reg [15:0] req_wdata;
    reg [1:0]  req_be;
    reg [1:0]  req_target;
    reg [2:0]  req_lane;
    reg [14:0] req_tag;
    always @* begin
        req_addr   = 28'd0;
        req_write  = 1'b0;
        req_wdata  = 16'd0;
        req_be     = 2'b11;
        req_target = TARGET_RAM;
        req_lane   = 3'd0;
        req_tag    = 15'd0;
        req_odd    = 1'b0;
        if (winner[CPU]) begin
            if (cpu_rom) begin
                req_addr   = 28'h0180000 + {10'd0, cpu_addr[17:4], 4'd0};
                req_target = TARGET_ROM;
                req_tag    = {1'b0, cpu_addr[17:4]};
            end else begin
                req_addr   = {9'd0, cpu_addr[18:4], 4'd0};
                req_target = TARGET_RAM;
                req_tag    = cpu_addr[18:4];
            end
            req_write = cpu_write;
            req_wdata = cpu_wdata;
            req_be    = cpu_byte_enable;
            req_lane  = cpu_addr[3:1];
        end else if (winner[VIDEO]) begin
            req_addr   = {9'd0, video_addr[18:4], 4'd0};
            req_target = TARGET_RAM;
            req_lane   = video_addr[3:1];
            req_tag    = video_addr[18:4];
        end else if (winner[DMA]) begin
            req_addr   = {9'd0, dma_addr[18:4], 4'd0};
            req_write  = dma_write;
            req_wdata  = dma_wdata;
            req_be     = dma_byte_enable;
            req_target = TARGET_RAM;
            req_lane   = dma_addr[3:1];
            req_tag    = dma_addr[18:4];
        end else if (winner[MEDIA_WRITE]) begin
            req_addr   = 28'h0080000 + {8'd0, media_write_addr[19:4], 4'd0};
            req_write  = 1'b1;
            req_wdata  = media_write_wdata;
            req_be     = media_write_byte_enable;
            req_target = TARGET_MEDIA;
            req_lane   = media_write_addr[3:1];
        end else if (winner[MEDIA_READ]) begin
            req_addr   = 28'h0080000 + {8'd0, media_read_addr[19:4], 4'd0};
            req_target = TARGET_MEDIA;
            req_lane   = media_read_addr[3:1];
            req_odd    = media_read_addr[0];
        end
    end

    wire [15:0] resp_word = lane_word(win_readdata, held_lane);

    always @(posedge clk) begin
        cpu_ready         <= 1'b0;
        video_ready       <= 1'b0;
        dma_ready         <= 1'b0;
        media_write_ready <= 1'b0;
        media_read_ready  <= 1'b0;

        if (reset) begin
            state            <= ST_IDLE;
            seen             <= 5'd0;
            cursor           <= CPU;
            owner            <= CPU;
            held_write       <= 1'b0;
            held_odd         <= 1'b0;
            discard          <= 1'b0;
            held_target      <= TARGET_RAM;
            held_lane        <= 3'd0;
            held_tag         <= 15'd0;
            cpu_rdata        <= 16'd0;
            video_rdata      <= 16'd0;
            dma_rdata        <= 16'd0;
            media_read_rdata <= 8'd0;
            win_address      <= 28'd0;
            win_burstcount   <= 8'd1;
            win_read         <= 1'b0;
            win_write        <= 1'b0;
            win_writedata    <= 128'd0;
            win_byteenable   <= 16'd0;
            vid_cache_valid  <= 1'b0;
            vid_cache_tag    <= 15'd0;
            vid_cache_data   <= 128'd0;
            rom_cache_valid  <= 1'b0;
            rom_cache_tag    <= 14'd0;
            rom_cache_data   <= 128'd0;
        end else begin
            seen <= seen & requests;

            case (state)
                ST_IDLE: begin
                    win_read  <= 1'b0;
                    win_write <= 1'b0;
                    if (win_grant_valid && (|eligible)) begin
                        owner       <= selected;
                        cursor      <= next_cursor;
                        seen        <= (seen & requests) | winner;
                        held_write  <= req_write;
                        held_odd    <= req_odd;
                        held_target <= req_target;
                        held_lane   <= req_lane;
                        held_tag    <= req_tag;
                        discard     <= 1'b0;

                        if (!selected_in_range) begin
                            state <= ST_EMPTY;
                        end else if (vid_cache_hit) begin
                            video_ready <= 1'b1;
                            video_rdata <= lane_word(vid_cache_data, video_addr[3:1]);
                            state       <= ST_REARM;
                        end else if (rom_cache_hit) begin
                            cpu_ready <= 1'b1;
                            cpu_rdata <= lane_word(rom_cache_data, cpu_addr[3:1]);
                            state     <= ST_REARM;
                        end else begin
                            if (req_write && req_target == TARGET_RAM && req_tag == vid_cache_tag) begin
                                vid_cache_valid <= 1'b0;
                            end
                            if (req_write && req_target == TARGET_ROM && req_tag[13:0] == rom_cache_tag) begin
                                rom_cache_valid <= 1'b0;
                            end
                            win_address    <= req_addr;
                            win_burstcount <= 8'd1;
                            win_read       <= !req_write;
                            win_write      <= req_write;
                            win_writedata  <= {8{req_wdata}};
                            win_byteenable <= req_write ? lane_byteenable(req_lane, req_be) : 16'hFFFF;
                            state          <= ST_WAIT_ACCEPT;
                        end
                    end
                end

                ST_WAIT_ACCEPT: begin
                    if (!requests[owner]) begin
                        discard <= 1'b1;
                    end
                    if (!win_waitrequest) begin
                        win_read  <= 1'b0;
                        win_write <= 1'b0;
                        state     <= ST_WAIT_RESP;
                    end
                end

                ST_WAIT_RESP: begin
                    if (!requests[owner]) begin
                        discard <= 1'b1;
                    end
                    if (held_write ? win_writeresponsevalid : win_readdatavalid) begin
                        if (!held_write && owner == VIDEO && !discard) begin
                            vid_cache_valid <= 1'b1;
                            vid_cache_tag   <= held_tag;
                            vid_cache_data  <= win_readdata;
                        end
                        if (!held_write && owner == CPU && held_target == TARGET_ROM && !discard) begin
                            rom_cache_valid <= 1'b1;
                            rom_cache_tag   <= held_tag[13:0];
                            rom_cache_data  <= win_readdata;
                        end
                        if (!discard && requests[owner]) begin
                            case (owner)
                                CPU: begin
                                    cpu_ready <= 1'b1;
                                    cpu_rdata <= resp_word;
                                end
                                VIDEO: begin
                                    video_ready <= 1'b1;
                                    video_rdata <= resp_word;
                                end
                                DMA: begin
                                    dma_ready <= 1'b1;
                                    dma_rdata <= resp_word;
                                end
                                MEDIA_WRITE: begin
                                    media_write_ready <= 1'b1;
                                end
                                MEDIA_READ: begin
                                    media_read_ready <= 1'b1;
                                    media_read_rdata <= held_odd ? resp_word[7:0] : resp_word[15:8];
                                end
                                default: ;
                            endcase
                        end
                        state <= ST_REARM;
                    end
                end

                ST_EMPTY: begin
                    if (!discard && requests[owner]) begin
                        case (owner)
                            DMA: begin
                                dma_ready <= 1'b1;
                                dma_rdata <= 16'd0;
                            end
                            MEDIA_WRITE: begin
                                media_write_ready <= 1'b1;
                            end
                            MEDIA_READ: begin
                                media_read_ready <= 1'b1;
                                media_read_rdata <= 8'd0;
                            end
                            default: ;
                        endcase
                    end
                    state <= ST_REARM;
                end

                ST_REARM: begin
                    state <= ST_IDLE;
                end

                default: begin
                    win_read  <= 1'b0;
                    win_write <= 1'b0;
                    state     <= ST_IDLE;
                end
            endcase
        end
    end
endmodule
