// Retail 128 KiB NOR command decoder. The shared AXI engine performs
// byte programming and erases, and acknowledges the CPU after completion.
module fes_dreamcast_flash (
    input logic clk, reset, command_valid,
    input logic [16:2] word_address,
    input logic [3:0] byte_enable,
    input logic [31:0] data,
    output logic id_mode, program_byte, erase, erase_byte,
    output logic [11:0] first_line, last_line
);
    typedef enum logic [2:0] {ARRAY, UNLOCK, COMMAND, PROGRAM, ERASE_UNLOCK,
                              ERASE_CONFIRM, ERASE_SELECT, ID} mode_t;
    mode_t mode;
    logic [1:0] lane;
    logic [11:0] unlock_address;
    logic [7:0] value;
    logic first_unlock, second_unlock, byte_write, chip_erase, protected_sector;

    assign lane = {|byte_enable[3:2], byte_enable[3] || byte_enable[1]};
    assign value = data[{lane, 3'b0}+:8];
    assign unlock_address = {word_address[11:2], lane};
    wire unlock_555 = unlock_address == 12'h555;
    wire unlock_aaa = unlock_address == 12'haaa;
    assign first_unlock = unlock_555 || unlock_aaa;
    assign second_unlock = ({word_address[15:12], unlock_address} inside {16'h02aa, 16'h2aaa}) || unlock_address == 12'h555;
    assign byte_write = $onehot(byte_enable);
    assign protected_sector = word_address[16:13] == 4'hd;
    assign id_mode = mode == ID;
    assign program_byte = mode == PROGRAM && byte_write && !protected_sector;
    // The two chip erase addresses select bytes one and two. Compare
    // both in parallel so the line bounds do not wait for a byte mux.
    (* keep = "true" *) wire chip_byte_1 = data[15:8] == 8'h10;
    (* keep = "true" *) wire chip_byte_2 = data[23:16] == 8'h10;
    assign chip_erase = (unlock_555 && chip_byte_1) ||
                        (unlock_aaa && chip_byte_2);
    assign erase_byte = mode == ERASE_SELECT && byte_write;
    // Each lane recognizes the sector command before byte selection.
    // erase_byte requires one active lane, including on an invalid command.
    (* keep *) wire [3:0] sector_bytes;
    for (genvar n=0; n<4; n++) begin : sectors
        assign sector_bytes[n] = data[8*n+:8] == 8'h30;
    end
    // Each unlock address identifies one byte. Decode the three commands
    // on those two lanes in parallel with the address check.
    function automatic logic [2:0] decode_command(input logic [7:0] b);
        return {b == 8'ha0, b == 8'h80, b == 8'h90};
    endfunction
    (* keep *) wire [2:0] byte_one = decode_command(data[15:8]);
    (* keep *) wire [2:0] byte_two = decode_command(data[23:16]);
    wire [2:0] command = ({3{unlock_555}} & byte_one) | ({3{unlock_aaa}} & byte_two);
    wire sector_command = |(sector_bytes & byte_enable);
    assign erase = erase_byte &&
                   (chip_erase || (sector_command && !protected_sector));
`ifdef VERILATOR
    always @(posedge clk) if (!reset && byte_write)
        assert(sector_command==(value==8'h30));
`endif

    // Only valid erases consume these bounds. At the two chip command
    // lanes bit 5 distinguishes 10h from sector command 30h. Keep the
    // full byte, address and protection checks on erase itself.
    wire whole_chip_bounds = (byte_enable[1] && !data[13]) ||
                             (byte_enable[2] && !data[21]);
`ifdef VERILATOR
    always @(posedge clk) if (!reset && command_valid && erase)
        assert(whole_chip_bounds == chip_erase);
`endif
    always_comb begin
        if (whole_chip_bounds) begin
            first_line = 0;
            last_line = 12'hfff;
        end else if (!word_address[16]) begin
            first_line = 0;
            last_line = 12'h7ff;
        end else if (!word_address[15]) begin
            first_line = 12'h800;
            last_line = 12'hbff;
        end else if (!word_address[14]) begin
            first_line = 12'hc00;
            last_line = 12'hcff;
        end else begin
            first_line = 12'he00;
            last_line = 12'hfff;
        end
    end

    always_ff @(posedge clk) begin
        if (reset)
            mode <= ARRAY;
        else if (command_valid) begin
            mode <= ARRAY;
            if (byte_write) begin
                case (mode)
                    ARRAY: if (first_unlock && value == 8'haa) mode <= UNLOCK;
                    UNLOCK: if (second_unlock && value == 8'h55) mode <= COMMAND;
                    COMMAND: case (command)
                        3'b100: mode <= PROGRAM;
                        3'b010: mode <= ERASE_UNLOCK;
                        3'b001: mode <= ID;
                        default: mode <= ARRAY;
                    endcase
                    ERASE_UNLOCK: if (first_unlock && value == 8'haa) mode <= ERASE_CONFIRM;
                    ERASE_CONFIRM: if (second_unlock && value == 8'h55) mode <= ERASE_SELECT;
                    ID: if (!(value inside {8'hf0, 8'hff})) mode <= ID;
                    default: mode <= ARRAY;
                endcase
            end
        end
    end
endmodule
