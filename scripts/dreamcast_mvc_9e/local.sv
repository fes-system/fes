    // Local transition properties. No assumption of FIFO traffic or of an initial raster phase.
    wire [23:0] end_bundle={frame_underflow_pix,fault_h_pix,fault_v_pix,fault_lane_pix};
    wire [23:0] cap_bundle={frame_underflow_cap,fault_h_cap,fault_v_cap,fault_lane_cap};
    always @(posedge pixel_clk) begin
        if (!pixel_reset_n) begin
            assert(rd_gray_pix==0 && rd_bin_pix==0 && !frame_started_toggle_pix && !frame_end_toggle_pix);
        end
        if (pixel_reset_n && $past(pixel_reset_n)) begin
            if ($past(rd_gray_pix==bin2gray(rd_bin_pix))) begin
                assert(rd_gray_pix==bin2gray(rd_bin_pix));
                assert($onehot0(rd_gray_pix ^ $past(rd_gray_pix)));
            end
            if (frame_started_toggle_pix!=$past(frame_started_toggle_pix))
                assert(pix_state==PIX_DISPLAY && h==0 && v==0);
            if (frame_end_toggle_pix!=$past(frame_end_toggle_pix))
                assert(pix_state==PIX_ENDED);
            if (frame_started_toggle_pix==$past(frame_started_toggle_pix))
                assert(frame_started_ok_pix==$past(frame_started_ok_pix));
            if ($past(frame_end_toggle_pix)!=$past(frame_end_toggle_pix,2) && $past(pixel_reset_n,2))
                assert($stable(end_bundle) && $stable(frame_end_toggle_pix));
            if ($past(frame_end_toggle_pix,2)!=$past(frame_end_toggle_pix,3) && $past(pixel_reset_n,2) && $past(pixel_reset_n,3))
                assert($stable(end_bundle) && $stable(frame_end_toggle_pix));
            if ($past(frame_started_toggle_pix)!=$past(frame_started_toggle_pix,2) && $past(pixel_reset_n,2))
                assert($stable(frame_started_ok_pix) && $stable(frame_started_toggle_pix));
            if ($past(frame_started_toggle_pix,2)!=$past(frame_started_toggle_pix,3) && $past(pixel_reset_n,2) && $past(pixel_reset_n,3))
                assert($stable(frame_started_ok_pix) && $stable(frame_started_toggle_pix));
            if ($past(pixel_reset_n,2) && $past(pixel_reset_n,3) && $past(pixel_reset_n,4)) begin
                if ($past(frame_end_toggle_pix,3)!=$past(frame_end_toggle_pix,4))
                    assert($stable(end_bundle) && $stable(frame_end_toggle_pix));
                if ($past(frame_started_toggle_pix,3)!=$past(frame_started_toggle_pix,4))
                    assert($stable(frame_started_ok_pix) && $stable(frame_started_toggle_pix));
            end
        end
    end
    always @(posedge clk_sys) begin
        if (!reset_n) assert(wr_gray_sys==0 && wr_bin_sys==0 && !frame_end_fire && !frame_started_fire);
        if (reset_n && $past(reset_n)) begin
            if ($past(wr_gray_sys==bin2gray(wr_bin_sys))) begin
                assert(wr_gray_sys==bin2gray(wr_bin_sys));
                assert($onehot0(wr_gray_sys ^ $past(wr_gray_sys)));
            end
            assert(frame_end_fire==$past(frame_end_edge && !legal_clear));
            assert(frame_started_fire==$past(frame_started_edge && !legal_clear));
            if (frame_end_fire) assert(cap_bundle==$past(end_bundle));
            if (frame_started_fire) assert(frame_started_ok_cap==$past(frame_started_ok_pix));
        end
    end
endmodule
