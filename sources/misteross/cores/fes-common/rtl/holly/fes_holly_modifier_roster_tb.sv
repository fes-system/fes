// Build a real ten-word modifier, append a background, start rendering
// and distinguish proven unused space from physical ownership collisions.
module fes_holly_modifier_roster_tb;
    bit clk, reset, producer_reset, producer_fresh, producer_continue, producer_fault;
    bit [2:0] producer_context, bin_write_context, render_context;
    bit [7:0] producer_dep_pages, external_write_pages, render_dep_pages;
    bit external_single_word, bin_write_valid, bin_write_parameter;
    bit [22:2] external_word;
    bit [22:0] bin_write_address, modifier_record_address;
    bit modifier_header_valid, modifier_list_end, modifier_record_valid;
    bit [31:0] modifier_header_isp;
    bit [1:0] modifier_header_clip;
    bit render_start, render_stop, tail_seen, lookup_en;
    bit [4:0] lookup_index;
    logic render_valid, lookup_valid, lookup_exclude;
    logic [5:0] render_scope_count;
    logic [22:0] lookup_start, lookup_end;

    initial forever #5 clk = !clk;
    fes_holly_modifier_roster dut(.*);
    task automatic step;
        @(negedge clk);
    endtask
    task automatic build(input bit [2:0] owner, input bit [7:0] deps, input bit exclude);
        reset = 1;
        step();
        reset = 0;
        producer_context = owner;
        bin_write_context = owner;
        render_context = owner;
        producer_dep_pages = deps;
        producer_fresh = 1;
        step();
        producer_fresh = 0;
        bin_write_valid = 1;
        bin_write_parameter = 0;
        bin_write_address = {owner,20'h90000};
        step();
        bin_write_address = {owner,20'h8fc00};
        step();
        bin_write_valid = 0;
        modifier_header_valid = 1;
        modifier_header_isp = exclude ? 32'h40000000 : 32'h20000000;
        step();
        modifier_header_valid = 0;
        modifier_record_address = {owner,20'h82100};
        bin_write_parameter = 1;
        bin_write_valid = 1;
        for (int i=0; i<10; i++) begin
            bin_write_address = modifier_record_address + 23'(4*i);
            step();
        end
        bin_write_valid = 0;
        modifier_record_valid = 1;
        step();
        modifier_record_valid = 0;
        modifier_list_end = 1;
        step();
        modifier_list_end = 0;
    endtask
    task automatic snoop(input bit [7:0] pages, input bit single, input bit [22:2] word_address);
        external_write_pages = pages;
        external_single_word = single;
        external_word = word_address;
        step();
        external_write_pages = 0;
        external_single_word = 0;
    endtask
    task automatic draw(input bit [7:0] pages, input bit live);
        render_dep_pages = pages;
        render_start = 1;
        step();
        render_start = 0;
        lookup_en = 1;
        step();
        lookup_en = 0;
        assert(render_valid == live && lookup_valid == live);
        if (live) begin
            assert(render_scope_count == 1 && lookup_start == modifier_record_address);
            assert(lookup_end == modifier_record_address && lookup_exclude == modifier_header_isp[30]);
        end else assert(render_scope_count == 0 && lookup_start == 0 && lookup_end == 0);
    endtask

    initial begin
        producer_reset = 0;
        producer_continue = 0;
        producer_fault = 0;
        modifier_header_clip = 0;
        render_stop = 0;
        lookup_index = 0;
        for (int i=0; i<8; i++) begin
            build(i[2:0],8'(1<<i),i[0]);
            for (int j=0; j<48; j++)
                snoop(8'(1<<i),1,{i[2:0],18'h2084a+18'(j)});
            snoop(8'(1<<i),1,{i[2:0],18'd0});
            draw(0,1);
            // Once frozen even a write in the previously free slice kills.
            external_write_pages = 8'(1<<i);
            external_single_word = 1;
            #1;
            assert(!render_valid && !lookup_valid);
            step();
            external_write_pages = 0;
            external_single_word = 0;
            for (int j=0; j<10; j++) begin
                build(i[2:0],8'(1<<i),0);
                snoop(8'(1<<i),1,{i[2:0],18'h20840+18'(j)});
                draw(0,0);
            end
        end
        build(0,1,1);
        snoop(1,1,21'h23f00); // Lowest OPB block.
        draw(0,0);
        build(0,1,1);
        snoop(1,0,21'h2084a); // Burst, no single-word provenance.
        draw(0,0);
        build(0,1,1);
        snoop(8'h11,1,21'h2084a); // Interleaved raw aperture.
        draw(0,0);
        // Keep the entire claim until a terminal region header is observed.
        for (int i=0; i<4; i++) begin
            build(0,i[1] ? 7 : 3,1);
            draw(6,1);
            tail_seen = i[0];
            step();
            tail_seen = 0;
            snoop(4,0,21'd0);
            #1;
            assert(render_valid == (i==1));
            snoop(2,0,21'd0);
            #1;
            assert(!render_valid);
        end
        build(4,8'h30,1);
        draw(8'h60,1);
        tail_seen = 1;
        snoop(8'h40,0,0); // A simultaneous write still wins.
        tail_seen = 0;
        #1;
        assert(!render_valid);
        build(7,8'h80,0);
        draw(8'h81,1);
        tail_seen = 1;
        step();
        tail_seen = 0;
        snoop(1,0,0); // A lower page is never the optional successor of page 7.
        #1;
        assert(!render_valid);
        $display("PASS modifier append and region ownership");
        $finish;
    end
endmodule
