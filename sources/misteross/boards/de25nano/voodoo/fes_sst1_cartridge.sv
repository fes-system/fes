// Optional fes.core ROM-load unit. One little-endian 8-byte record contains
// a zero-extended byte offset and a data dword. The mailbox enforces order,
// extent and CRC and only admits data under execution hold.
module fes_sst1_cartridge (
    input  logic clk, reset,
    input  logic [1:0] media_state, write_enable,
    input  logic [15:0] write_addr, write_data,
    input  logic fetch,
    input  logic [12:0] index,
    output logic [13:0] length,
    output logic invalid,
    output logic [23:0] addr,
    output logic [31:0] data
);
    (* ramstyle = "M20K" *) logic [55:0] ram [8192];
    logic [23:0] offset;
    logic [15:0] low;
    logic [13:0] words;
    logic malformed, partial;

    // The built-in, fixed point triangle has no media dependency. Its
    // complete accepted stream is checked against run.py in simulation.
    function automatic logic [55:0] triangle(input logic [4:0] word);
        case (word)
            5'd0: triangle = 56'h000110_00004301;
            5'd1: triangle = 56'h000118_00000280;
            5'd2: triangle = 56'h00011c_000001e0;
            5'd3: triangle = 56'h000148_00000000;
            5'd4: triangle = 56'h000124_00000000;
            5'd5: triangle = 56'h000104_04000000;
            5'd6: triangle = 56'h000008_00001400;
            5'd7: triangle = 56'h00000c_00000300;
            5'd8: triangle = 56'h000010_00000400;
            5'd9: triangle = 56'h000014_00001b00;
            5'd10: triangle = 56'h000018_00002400;
            5'd11: triangle = 56'h00001c_00001b00;
            5'd12: triangle = 56'h000020_000ff000;
            5'd13: triangle = 56'h000024_00000000;
            5'd14: triangle = 56'h000028_00000000;
            5'd15: triangle = 56'h000040_00000000;
            5'd16: triangle = 56'h000044_fffff808;
            5'd17: triangle = 56'h000048_000007f8;
            5'd18: triangle = 56'h000060_fffff560;
            5'd19: triangle = 56'h000064_00000550;
            5'd20: triangle = 56'h000068_00000550;
            5'd21: triangle = 56'h000080_80000000;
            5'd22: triangle = 56'h000128_00000001;
            default: triangle = 0;
        endcase
    endfunction

    wire loaded = media_state == 2'd3;
    assign length = loaded ? words : 14'd23;
    assign invalid = loaded ? (malformed || partial || words == 0) : media_state != 2'd1;

    always_ff @(posedge clk) begin
        if (reset) begin
            words <= 0;
            malformed <= 0;
            partial <= 0;
        end else if (write_enable != 0) begin
            if (write_addr == 0) begin
                words <= 0;
                malformed <= write_enable != 3;
            end else if (write_enable != 3 || write_addr[0]) malformed <= 1;
            partial <= write_addr[2:1] != 3;
            case (write_addr[2:1])
                0: offset[15:0] <= write_data;
                1: begin
                    offset[23:16] <= write_data[7:0];
                    if (|write_data[15:8] || |offset[1:0]) malformed <= 1;
                end
                2: low <= write_data;
                3: begin
                    ram[write_addr[15:3]] <= {offset,write_data,low};
                    words <= {1'b0,write_addr[15:3]} + 1'b1;
                end
            endcase
        end
        if (fetch) {addr,data} <= loaded ? ram[index] : triangle(index[4:0]);
    end
endmodule
