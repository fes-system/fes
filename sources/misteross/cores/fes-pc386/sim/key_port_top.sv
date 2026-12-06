// SPDX-License-Identifier: MIT
// fes.keyboard.events from the GP mailbox to the 8042, as pc386_system wires
// it, alone: fes_computer_mailbox_core, pc386_key_port and pc386_kbc. The
// 8042 is in reset while execution is held.
module key_port_top (
    input wire clk,
    input wire [31:0] gpo,
    output wire [31:0] gpi,
    input wire access, write, a2,
    input wire [7:0] wdata,
    output wire [7:0] rdata
);
    wire exec_reset, gp_request, gp_response_valid, gp_response_error;
    wire [6:0] opcode;
    wire [7:0] index;
    wire [15:0] argument, gp_response_data;
    wire storage_request, event_valid, event_accept, event_queued;
    wire [11:0] status;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_computer_mailbox_core #(.ENABLE_KEYBOARD_EVENTS(1)) gp_mailbox (
        .clk(clk), .gpo(gpo), .build_id(128'd0), .gpi(gpi), .exec_reset(exec_reset),
        .keyboard_rows(), .controller_buttons(),
        .mouse_valid(), .mouse_dx(), .mouse_dy(), .mouse_buttons(), .mouse_ready(1'b1),
        .media_write_addr(), .media_write_data(), .media_write_enable(), .media_write_unit(),
        .media_write_ready(1'b1), .media_write_busy(1'b0), .media_changed(1'b0), .media_reset(1'b0), .media_frozen(),
        .media_read_req(), .media_read_addr(), .media_read_ready(1'b0), .media_read_data(8'd0),
        .save_ready(1'b0), .save_busy(1'b0), .save_size(15'd0),
        .unit0_state(), .unit0_size(), .unit1_state(), .unit1_size(),
        .display_request(), .display_opcode(), .display_index(), .display_argument(),
        .display_response_valid(1'b0), .display_response_error(1'b0), .display_response_data(16'd0),
        .display_quiesced(1'b1),
        .storage_request(gp_request), .storage_opcode(opcode), .storage_index(index),
        .storage_argument(argument), .storage_response_valid(gp_response_valid),
        .storage_response_error(gp_response_error), .storage_response_data(gp_response_data),
        .execution_accepted()
    );
    pc386_key_port key_port (
        .clk(clk), .request(gp_request), .opcode(opcode),
        .response_valid(gp_response_valid), .response_error(gp_response_error), .response_data(gp_response_data),
        .storage_request(storage_request), .storage_response_valid(1'b0),
        .storage_response_error(1'b0), .storage_response_data(16'd0),
        .event_valid(event_valid), .event_accept(event_accept), .event_queued(event_queued), .status(status)
    );
    pc386_kbc #(.US_N(1), .US_D(10)) kbc (
        .clk(clk), .reset(exec_reset), .access(access), .write(write), .a2(a2), .wdata(wdata), .rdata(rdata),
        .irq1(), .irq12(), .a20(), .cpu_reset(),
        .key_event_valid(event_valid), .key_event_code(index), .key_event_press(argument[0]),
        .key_event_accept(event_accept), .key_event_queued(event_queued), .key_event_status(status),
        .mouse_valid(1'b0), .mouse_dx(8'sd0), .mouse_dy(8'sd0), .mouse_buttons(2'b00), .mouse_ready()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    wire unused = storage_request;
endmodule
