// Retail 128 KiB NOR command decoder. The shared AXI engine performs
// byte programming and erases, and acknowledges the CPU after completion.
module fes_dreamcast_flash (
    input logic clk, reset, command_valid,
    input logic [16:2] word_address,
    input logic [3:0] byte_enable,
    input logic [31:0] data,
    output logic id_mode, program_byte, erase,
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
    assign first_unlock = unlock_address inside {12'h555, 12'haaa};
    assign second_unlock = ({word_address[15:12], unlock_address} inside {16'h02aa, 16'h2aaa}) || unlock_address == 12'h555;
    assign byte_write = $onehot(byte_enable);
    assign protected_sector = word_address[16:13] == 4'hd;
    assign id_mode = mode == ID;
    assign program_byte = mode == PROGRAM && byte_write && !protected_sector;
    assign chip_erase = first_unlock && value == 8'h10;
    assign erase = mode == ERASE_SELECT && byte_write &&
                   (chip_erase || (value == 8'h30 && !protected_sector));

    always_comb begin
        if (chip_erase) begin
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
                    COMMAND: if (first_unlock) begin
                        case (value)
                            8'ha0: mode <= PROGRAM;
                            8'h80: mode <= ERASE_UNLOCK;
                            8'h90: mode <= ID;
                            default: mode <= ARRAY;
                        endcase
                    end
                    ERASE_UNLOCK: if (first_unlock && value == 8'haa) mode <= ERASE_CONFIRM;
                    ERASE_CONFIRM: if (second_unlock && value == 8'h55) mode <= ERASE_SELECT;
                    ID: if (!(value inside {8'hf0, 8'hff})) mode <= ID;
                    default: mode <= ARRAY;
                endcase
            end
        end
    end
endmodule
