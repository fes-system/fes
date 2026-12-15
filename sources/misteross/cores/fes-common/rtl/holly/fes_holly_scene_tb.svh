// Linear aperture model for the small raster fixtures. The second submission
// context gets a separate parameter and OPB bank while the first awaits render.
    wire [23:0] frame_rgb;
    wire isp_reset = 0, row_pending = 0;
    wire region_line_available = 0, region_snoop = 0;
    wire [17:0] region_snoop_line = 0;
    logic reg_valid = 0, scene_valid, scene_write, scene_ready;
    logic [6:0] reg_word;
    logic [31:0] reg_data, scene_rdata, scene_wdata;
    logic [3:0] palette_wstrb = 0;
    logic [9:0] palette_word = 0;
    logic [31:0] palette_data = 0;
    wire [1:0] fog_table_wstrb = 0;
    wire [6:0] fog_table_word = 0;
    wire [15:0] fog_table_data = 0;
    logic [22:0] scene_address;
    logic [23:0] itp, next_opb;
    logic [31:0] scene_ram [8192];
    logic [12:0] scene_index;
    assign scene_index = {scene_address[20],scene_address[13:2]};
    assign scene_rdata = scene_ram[scene_index];
    bit [1:0] scene_phase;
    always_ff @(posedge clk) scene_phase <= scene_phase + 1'b1;
    assign scene_ready = scene_phase == 0;
    assert property (@(posedge clk) disable iff (reset)
        scene_valid && !scene_ready |=> scene_valid && $stable({scene_address, scene_write, scene_wdata}));
    always_ff @(posedge clk)
        if (scene_valid && scene_write && scene_ready) scene_ram[scene_index] <= scene_wdata;
    wire unused_scene = &{1'b0,frame_rgb,next_opb,scene_address};
    task automatic reg_write(input logic [6:0] index, input logic [31:0] value);
        reg_valid = 1;
        reg_word = index;
        reg_data = value;
        @(negedge clk);
        reg_valid = 0;
    endtask
    task automatic configure_context();
        logic [31:0] base;
        base = {8'b0,list_context,20'b0};
        reg_write('h49,base+'h1000);
        reg_write('h4a,base);
        reg_write('h4b,base+'h2fff);
        reg_write('h4c,base+'hfff);
        reg_write('h59,base+'h2000);
    endtask
    task automatic configure_scene(input int tiles);
        for (int i=0;i<tiles;i++) begin
            scene_ram['hc00+i*6] = (i==tiles-1 ? 32'h80000000 : 0) | (i<<2);
            scene_ram['hc01+i*6] = 'h1000+i*32;
            scene_ram['hc02+i*6] = 'h80000000;
            scene_ram['hc03+i*6] = 'h1000+(tiles+i)*32;
            scene_ram['hc04+i*6] = 'h80000000;
            scene_ram['hc05+i*6] = 'h80000000;
        end
        configure_context();
        reg_write('h0b,'h3000);
        reg_write('h1f,'h200000);
        reg_write('h50,'h101);
        reg_write('h4f,tiles-1);
        list_init=1;
        @(negedge clk);
        list_init=0;
    endtask
