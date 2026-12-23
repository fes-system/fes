// SPDX-License-Identifier: MIT

// Bootstrap length decoder. A partial instruction can be held by the IU
// while the six-byte bus queue fetches more bytes. Segment and repeat
// prefixes are carried with the decoded instruction, not made global.
module fes_286_decode #(parameter bit PROTECTED_ENTRY = 0) (
    input  wire [79:0] bytes,
    input  wire [3:0]  count,
    output logic [3:0] size,
    output logic [47:0] body,
    output logic [1:0] repeat_kind, segment_index, query_group,
    output logic       segment_override, system_group, selector_group,
    output logic       complete, halt, transfer
);
    logic [3:0] prefix_count, body_size, disp;
    logic [7:0] op;
    logic [1:0] mode;
    logic [2:0] rm;
    logic scanning;

    always_comb begin
        prefix_count = 0;
        repeat_kind = 0;
        segment_index = 0;
        segment_override = 0;
        scanning = 1;
        for (int i = 0; i < 10; i++) begin
            if (scanning && count > 4'(i)) begin
                case (bytes[i * 8 +: 8])
                    8'h26, 8'h2e, 8'h36, 8'h3e: begin
                        segment_override = 1;
                        segment_index = bytes[i * 8 + 3 +: 2];
                        prefix_count = 4'(i + 1);
                    end
                    8'hf2, 8'hf3: begin
                        repeat_kind = bytes[i * 8] ? 2'd3 : 2'd2;
                        prefix_count = 4'(i + 1);
                    end
                    default: scanning = 0;
                endcase
            end
        end

        body = 48'(bytes >> (8 * prefix_count));
        op = body[7:0];
        // 0F 00 through 0F 03 /r have an extra opcode byte. Keep the actual instruction
        // length but align ModR/M and displacement for the same EA unit.
        system_group = body[15:0] == 16'h010f;
        selector_group = PROTECTED_ENTRY && body[15:0] == 16'h000f;
        query_group = PROTECTED_ENTRY && body[15:9] == 7'h01 && op == 8'h0f ? body[9:8] : 0;
        if (system_group || selector_group || query_group[1]) body = {8'd0, body[47:16], op};
        mode = body[15:14];
        rm = body[10:8];
        disp = mode == 2 || (mode == 0 && rm == 6) ? 4'd2 : mode == 1 ? 4'd1 : 4'd0;
        casez (op)
            8'h0f: body_size = (system_group || selector_group || query_group[1]) ? 4'd3 + disp : 4'd2;
            8'hb?, 8'h6a, 8'ha8, 8'hd4, 8'hd5, 8'he4, 8'he5, 8'he6, 8'he7, 8'heb, 8'hcd:
                body_size = op[7:3] == 5'b10111 ? 4'd3 : 4'd2;
            8'b101000??, 8'h68, 8'ha9, 8'hc2, 8'hca, 8'he8, 8'he9: body_size = 3;
            8'hc8: body_size = 4;
            8'b00???00?, 8'b00???01?: body_size = 4'd2 + disp;
            8'b00???10?: body_size = op[0] ? 4'd3 : 4'd2;
            8'h63: body_size = PROTECTED_ENTRY ? 4'd2 + disp : 4'd1;
            8'h6b, 8'h80, 8'h83, 8'hc0, 8'hc1: body_size = 4'd3 + disp;
            8'b0111????, 8'b111000??: body_size = 2;
            8'h69, 8'h81: body_size = 4'd4 + disp;
            8'h9a, 8'hea: body_size = 5;
            8'h84, 8'h85, 8'h86, 8'h87, 8'h88, 8'h89, 8'h8a, 8'h8b,
            8'h8c, 8'h8d, 8'h8e, 8'h8f, 8'hc4, 8'hc5, 8'hd0, 8'hd1, 8'hd2, 8'hd3,
            8'b11011???, 8'hfe, 8'hff: body_size = 4'd2 + disp;
            8'hf6, 8'hf7: body_size = 4'd2 + disp + (body[13:11] == 0 ? 4'd1 + 4'(op[0]) : 4'd0);
            8'hc6, 8'hc7: body_size = 4'd3 + disp + 4'(op[0]);
            default: body_size = 1;
        endcase
        size = prefix_count + body_size;
        if (size > 10) begin
            // An overlength instruction must not deadlock the queue. The EU
            // stops at this IP until general exception delivery is implemented.
            size = 10;
            body = 48'h0f;
            system_group = 0;
            selector_group = 0;
            query_group = 0;
        end
        complete = count >= size;
        halt = op == 8'hf4;
        // Jcc, LOOP/JCXZ, CALL, JMP, RET, software interrupts and IRET.
        transfer = op[7:4] == 4'h7 || op[7:2] == 6'b111000 ||
                   (op inside {8'h9a,8'hc2,8'hc3,8'hca,8'hcb,8'hcc,8'hcd,8'hcf,
                               8'he8,8'he9,8'hea,8'heb}) ||
                   (op == 8'hff && body[13:11] inside {3'd2,3'd3,3'd4,3'd5});
    end
endmodule
