// One diagnostic controller on Maple port A. Other ports drain requests
// without replying, as an unconnected port would.
module fes_dreamcast_menu_controller (
    input  logic clk, reset, cancel,
    input  logic tx_valid, tx_last,
    input  logic [1:0] port_number,
    input  logic [2:0] tx_operation,
    input  logic [31:0] tx_data,
    output logic tx_ready,
    input  logic rx_ready,
    output logic rx_valid, rx_last,
    output logic [31:0] rx_data,
    input  logic [15:0] buttons,
    input  logic [15:0] stick,
    output logic [15:0] last_buttons
);
    localparam logic [31:0] CONTROLLER_FUNCTION = 32'h01000000;
    localparam logic [767:0] DEVICE_DESCRIPTION = {
        8'hff, 8'h00, "Dreamcast Controller          ",
        "FES Dreamcast bring-up                                      ",
        16'hae01, 16'hf401
    };
    logic [31:0] request_header, header;
    logic [8:0] request_words, packet_words;
    logic [7:0] reply_code;
    logic [4:0] reply_words, reply_index;
    logic [31:0] descriptor_word;
    logic [15:0] last_stick;

    assign header = request_words == 0 ? tx_data : request_header;
    assign packet_words = request_words + 9'd1;
    assign rx_valid = reply_index != 0;
    assign rx_last = rx_valid && reply_index == reply_words + 5'd1;
    assign tx_ready = !reset && !rx_valid;

    always_comb begin
        descriptor_word = 0;
        if (reply_index >= 6 && reply_index <= 29)
            descriptor_word = DEVICE_DESCRIPTION[767 - (int'(reply_index) - 6) * 32 -: 32];

        rx_data = 0;
        case (reply_index)
            // Reply from controller A (0x20) to host (0x00).
            1: rx_data = {3'b0, reply_words, 16'h2000, reply_code};
            2: rx_data = CONTROLLER_FUNCTION;
            3: rx_data = reply_code == 8 ? {16'b0, ~last_buttons} : 32'hfe060f00;
            // Unsigned Maple axes are low X, then Y. The HPS uses signed
            // bytes so a zero command still releases the entire controller.
            4: rx_data = reply_code == 8 ? {16'h8080, last_stick ^ 16'h8080} : 0;
            5: rx_data = 0;
            default: rx_data = {descriptor_word[7:0], descriptor_word[15:8],
                                descriptor_word[23:16], descriptor_word[31:24]};
        endcase
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            request_header <= 0;
            request_words <= 0;
            reply_code <= 0;
            reply_words <= 0;
            reply_index <= 0;
            last_buttons <= 0;
            last_stick <= 0;
        end else if (cancel) begin
            request_words <= 0;
            reply_index <= 0;
        end else begin
            if (rx_valid && rx_ready)
                reply_index <= rx_last ? 5'd0 : reply_index + 5'd1;
            if (tx_valid && tx_ready) begin
                if (request_words == 0)
                    request_header <= tx_data;
                if (!tx_last) begin
                    if (request_words < 256)
                        request_words <= packet_words;
                end else begin
                    request_words <= 0;
                    if (port_number == 0 && tx_operation == 0 && header[23:8] == 16'h0020 &&
                        packet_words == {1'b0, header[31:24]} + 9'd1) begin
                        reply_index <= 1;
                        case (header[7:0])
                            1: begin
                                reply_code <= 5;
                                reply_words <= 28;
                            end
                            3, 4: begin
                                reply_code <= 7;
                                reply_words <= 0;
                            end
                            9: if (packet_words == 2 && tx_data == CONTROLLER_FUNCTION) begin
                                reply_code <= 8;
                                reply_words <= 3;
                                last_buttons <= buttons;
                                last_stick <= stick;
                            end else begin
                                reply_code <= 8'hfe;
                                reply_words <= 0;
                            end
                            default: begin
                                reply_code <= 8'hfd;
                                reply_words <= 0;
                            end
                        endcase
                    end
                end
            end
        end
    end
endmodule
