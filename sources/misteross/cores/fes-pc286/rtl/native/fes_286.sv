// SPDX-License-Identifier: MIT

// First real-mode 286 execution slice. clk advances one guest CPU clock.
// Not a board shell. Unsupported opcodes stop explicitly, never turn into NOP.
module fes_286 (
    input  wire        clk, reset,
    // Optional architectural state supplied ONLY during reset for replay of
    // cold-start silicon captures. Otherwise use the 80286 reset state.
    input  wire        replay,
    input  wire [15:0] replay_cs, replay_ip, replay_cx,
    input  wire [7:0]  replay_al,
    input  wire        ready,
    input  wire [15:0] rdata,
    output wire [1:0]  phase,
    output wire [3:0]  status,
    output wire [23:0] address,
    output wire [1:0]  lanes,
    output wire [15:0] wdata,
    output logic       halted, unsupported,
    output logic [7:0] al,
    output logic [15:0] ip, cx
);
    localparam logic [3:0] CODE = 4'hd, IOR = 4'h9, IOW = 4'ha, HALT = 4'h4;
    typedef enum logic [2:0] {EU_IDLE, EU_DELAY, EU_IORW, EU_IN_STORE, EU_HALT, EU_REDIRECT} eu_state_t;
    eu_state_t eu;
    logic [2:0] clocks_left;
    logic [15:0] branch_ip;
    logic refill_after_branch;
    logic [7:0] io_port;
    logic io_read;
    logic [7:0] io_byte;

    // The address unit has a hidden CS base on reset. A 17-bit cursor
    // detects the segment limit before the visible 16-bit IP rolls over.
    logic [23:0] base;
    logic [16:0] fetch_ip;
    logic [1:0] initial_reads;
    logic [47:0] bytes_q;
    logic [2:0] byte_count;
    logic [15:0] decoded [0:2];  // {imm8, opcode}, independent of the byte queue
    logic [1:0] decoded_count;
    logic stop_decode;

    wire accept, complete;
    wire code_done = complete && status == CODE;
    wire io_done = complete && (status == IOR || status == IOW);
    wire [2:0] fill = code_done ? (lanes == 2'b11 ? 3'd2 : 3'd1) : 3'd0;
    wire [7:0] opcode = bytes_q[7:0];
    wire uses_imm = opcode == 8'he4 || opcode == 8'he6 || opcode == 8'hb0 || opcode == 8'he2;
    wire [2:0] size = uses_imm ? 3'd2 : 3'd1;
    wire cold_ready = initial_reads == 2'd3 ||
                      (fetch_ip[16] && (phase == 0 || code_done));
    wire dispatch = (eu == EU_IDLE || (eu == EU_IORW && io_done && !io_read)) &&
                    clocks_left == 0 && cold_ready && decoded_count != 0 && !unsupported && !halted;
    wire [15:0] dispatch_ip = ip + (io_done ? 16'd2 : 16'd0);
    wire decode = byte_count >= size && (decoded_count < 3 || dispatch) &&
                  !stop_decode && !unsupported && !halted;
    wire [2:0] consume = decode ? size : 3'd0;
    wire [2:0] retained = byte_count - consume;
    wire [3:0] next_byte_count = {1'b0, retained} + {1'b0, fill};
    wire [47:0] remaining_bytes = bytes_q >> (8 * consume);

    // Advance the fetch cursor on Ts admission, so the next fetch can start
    // at the end of Tc. Include any in-flight response in the reservation.
    wire one_byte = fetch_ip[0];
    wire [1:0] fetch_lanes = one_byte ? 2'b10 : 2'b11;
    wire fetch = !halted && !unsupported && !fetch_ip[16] &&
                 next_byte_count + (one_byte ? 4'd1 : 4'd2) <= 4'd6 &&
                 !(refill_after_branch && stop_decode &&
                   (initial_reads == 3 || (initial_reads == 2 && code_done)));
    wire out_in = eu == EU_DELAY && clocks_left == 1;
    wire halt_status = eu == EU_HALT;
    wire restart = eu == EU_REDIRECT && clocks_left == 1;
    wire select_fetch = !halt_status && !out_in;
    wire [3:0] req_status = halt_status ? HALT : out_in ? (io_read ? IOR : IOW) : CODE;
    wire [23:0] req_address = halt_status ? 24'd2 :
                             out_in ? {16'd0, io_port} : base + {8'd0, restart ? branch_ip : fetch_ip[15:0]};
    wire [1:0] req_lanes = halt_status ? 2'b00 : out_in ?
                          (io_port[0] ? 2'b10 : 2'b01) : restart ? (branch_ip[0] ? 2'b10 : 2'b11) : fetch_lanes;
    wire [15:0] req_wdata = io_port[0] ? {al, 8'd0} : {8'd0, al};

    fes_286_bus bus (
        .clk(clk), .reset(reset), .request(halt_status || out_in || restart || fetch),
        .accept(accept), .req_status(req_status), .req_address(req_address),
        .req_lanes(req_lanes), .req_wdata(req_status == IOW ? req_wdata : 16'd0),
        .ready(ready), .complete(complete), .phase(phase),
        .status(status), .address(address), .lanes(lanes), .wdata(wdata)
    );

    always_ff @(posedge clk) begin
        if (reset) begin
            base <= replay ? {4'd0, replay_cs, 4'd0} : 24'hff0000;
            fetch_ip <= replay ? {1'b0, replay_ip} : 17'h0fff0;
            ip <= replay ? replay_ip : 16'hfff0;
            al <= replay ? replay_al : 8'd0;
            cx <= replay ? replay_cx : 16'd0;
            branch_ip <= 0;
            refill_after_branch <= 0;
            initial_reads <= 0;
            bytes_q <= 0;
            byte_count <= 0;
            decoded_count <= 0;
            stop_decode <= 0;
            for (int i = 0; i < 3; i++) decoded[i] <= 0;
            clocks_left <= 0;
            io_port <= 0;
            io_read <= 0;
            io_byte <= 0;
            halted <= 0;
            unsupported <= 0;
            eu <= EU_IDLE;
        end else begin
            if (accept && select_fetch)
                fetch_ip <= fetch_ip + (one_byte ? 17'd1 : 17'd2);
            if (code_done && initial_reads != 3)
                initial_reads <= initial_reads + 1'd1;

            byte_count <= next_byte_count[2:0];
            if (code_done)
                bytes_q <= remaining_bytes |
                           ((lanes == 2'b11 ? {32'd0, rdata} : {40'd0, rdata[15:8]}) <<
                            (8 * retained));
            else
                bytes_q <= remaining_bytes;

            if (dispatch) begin
                decoded[0] <= decoded[1];
                decoded[1] <= decoded[2];
            end
            if (decode) begin
                decoded[decoded_count - 2'(dispatch)] <= bytes_q[15:0];
                if (opcode == 8'hf4) stop_decode <= 1;
            end
            decoded_count <= decoded_count + 2'(decode) - 2'(dispatch);

            case (eu)
                EU_REDIRECT:
                    if (clocks_left > 1) clocks_left <= clocks_left - 1'd1;
                    else if (accept) begin
                        // Ts already carries the target, so cancel the
                        // sequential response and both queues on this edge.
                        fetch_ip <= {1'b0, branch_ip} + (branch_ip[0] ? 17'd1 : 17'd2);
                        ip <= branch_ip;
                        bytes_q <= 0;
                        byte_count <= 0;
                        decoded_count <= 0;
                        stop_decode <= 0;
                        initial_reads <= 0;
                        refill_after_branch <= 1;
                        clocks_left <= 0;
                        eu <= EU_IDLE;
                    end
                EU_DELAY:
                    if (clocks_left > 1) clocks_left <= clocks_left - 1'd1;
                    else if (accept) begin
                        clocks_left <= 0;
                        eu <= EU_IORW;
                    end
                EU_IORW: if (io_done) begin
                    if (io_read) begin
                        io_byte <= lanes[1] ? rdata[15:8] : rdata[7:0];
                        // Bus sampling and AL writeback occupy separate clocks.
                        eu <= EU_IN_STORE;
                    end else begin
                        ip <= ip + 16'd2;
                        eu <= EU_IDLE;
                    end
                end
                EU_IN_STORE: begin
                    al <= io_byte;
                    ip <= ip + 16'd2;
                    eu <= EU_IDLE;
                end
                EU_HALT: if (accept) begin
                    halted <= 1;
                    ip <= ip + 16'd1;
                    eu <= EU_IDLE;
                end
                default: if (clocks_left != 0) clocks_left <= clocks_left - 1'd1;
            endcase

            // NOP, MOV and port setup below are the provisional execution
            // pipeline of this slice. No game-specific divisor or I/O delay.
            if (dispatch) begin
                case (decoded[0][7:0])
                    8'h90: begin ip <= dispatch_ip + 16'd1; clocks_left <= 2; end
                    8'hb0: begin
                        al <= decoded[0][15:8];
                        ip <= dispatch_ip + 16'd2;
                        clocks_left <= 1;
                    end
                    8'he4, 8'he6: begin
                        io_port <= decoded[0][15:8];
                        io_read <= decoded[0][7:0] == 8'he4;
                        clocks_left <= 2;
                        eu <= EU_DELAY;
                    end
                    8'he2: begin
                        cx <= cx - 1'd1;
                        if (cx == 1) begin
                            ip <= dispatch_ip + 16'd2;
                            clocks_left <= 5;
                        end else begin
                            branch_ip <= dispatch_ip + 16'd2 +
                                         {{8{decoded[0][15]}}, decoded[0][15:8]};
                            clocks_left <= 4;
                            eu <= EU_REDIRECT;
                        end
                    end
                    8'hf4: eu <= EU_HALT;
                    default: unsupported <= 1;
                endcase
            end
        end
    end
endmodule
