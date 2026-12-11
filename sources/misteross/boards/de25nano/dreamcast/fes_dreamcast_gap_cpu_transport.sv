// Private transport prototype. Resets initiate a common diagnostic session.
// CPU owns packet RAM until req/ack returns. Host reads a separate pinned bank.
module fes_dreamcast_gap_cpu_transport #(
    parameter int COUNT_BITS=27,
    parameter int PIN_EDGES=1048576,
    parameter logic [31:0] ORD_SEED=0,
    parameter logic [31:0] LEASE_SEED=0
) (
    input logic cpu_clk,cpu_reset,
    input logic gap_end,gap_begin,gap_cancel,hist_counting,hist_published,
    input logic [COUNT_BITS-1:0] hist_cycles,hist_word,
    input logic hist_valid,hist_saturated,
    input logic [COUNT_BITS-1:0] hist_overlap_admit,hist_overlap_ack,
    input logic [31:0] hist_sequence,
    input logic [15:0][31:0] cpu_profile,
    input logic cpu_profile_bad,
    output logic hist_read,hist_release,
    output logic [2:0] hist_index,
    input  logic join_published,join_valid,join_saturated,
    input  logic [COUNT_BITS-1:0] join_cycles,join_word,
    input  logic [31:0] join_sequence,
    output logic join_read,
    output logic [7:0] join_index,
    input logic holly_clk,holly_reset,
    input logic pair_valid,
    input logic [31:0] pair_done_request,pair_next_request,pair_ticks,
    input logic [2:0][31:0] discard_counts,
    input logic [1:0][31:0] axi_failure,
    output logic arm_axi,
    input logic select_trace,
    input logic [7:0] selected_index,trace_index,
    output logic [31:0] trace_value
);
    localparam int BASE_JOIN_WORDS = 3*64;
    localparam int JOIN_WORDS = BASE_JOIN_WORDS+3*4;
    localparam int JOIN_BASE = 32;
    localparam int PACKET_WORDS = JOIN_BASE+JOIN_WORDS;
    localparam int STREAM_WORDS = 2+JOIN_WORDS;
    // CDC memory is written by the CPU and synchronously read by Holly.
    // No ordering, data or asynchronous multibit sampling from its write port.
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] packet[0:255];
    logic req,ack;
    (* async_reg="true" *) logic req_meta,req_seen,ack_meta,ack_seen;
    always_ff @(posedge holly_clk)
        if (holly_reset) {req_meta,req_seen}<='0;
        else {req_meta,req_seen}<={req,req_meta};
    always_ff @(posedge cpu_clk)
        if (cpu_reset) {ack_meta,ack_seen}<='0;
        else {ack_meta,ack_seen}<={ack,ack_meta};

    typedef enum logic [2:0] {TX_IDLE,TX_HEAD,TX_SCAN,TX_AUX,TX_JOIN,TX_POST,TX_WAIT} tx_t;
    tx_t tx;
    logic [31:0] end_ordinal,accepted_ordinal,tx_id,tx_sequence,tx_cycles,last_sequence;
    logic have_last;
    logic [3:0] aux_index;
    logic [2:0] head;
    logic [3:0] issued,received;
    logic [7:0] join_issued,join_received;
    wire start_tx = hist_published && (!have_last || hist_sequence!=last_sequence);
    // Mirror the same qualified END event ordinal in both local domains, even
    // when the histogram did not accept it. Only a genuinely accepted END
    // binds that ordinal to a new histogram publication.
    wire same_record = hist_published && join_published &&
                       hist_sequence==tx_sequence && join_sequence==tx_sequence;
    assign hist_read = tx==TX_SCAN && issued<8 && same_record;
    assign hist_index = issued[2:0];
    assign join_read = tx==TX_JOIN && join_issued<8'(JOIN_WORDS) && same_record;
    assign join_index = join_issued;
    assign hist_release = tx==TX_JOIN && same_record && join_valid && join_received==8'(JOIN_WORDS-1);
    wire tx_put = same_record && (tx==TX_HEAD || (tx==TX_SCAN && hist_valid) ||
                                  tx==TX_AUX || (tx==TX_JOIN && join_valid));
    wire [7:0] tx_windex = tx==TX_HEAD ? 8'(head) : tx==TX_AUX ? 8'd13+8'(aux_index) :
                          tx==TX_JOIN ? 8'(JOIN_BASE)+join_received : 8'd5+8'(received);
    logic [31:0] tx_wdata;
    always_comb begin
        tx_wdata=tx==TX_AUX ? cpu_profile[aux_index] :
                 tx==TX_JOIN ? 32'(join_word) : 32'(hist_word);
        if (tx==TX_HEAD)
            case (head)
                0: tx_wdata=tx_id;
                1: tx_wdata=tx_sequence;
                2: tx_wdata=tx_cycles;
                // The same histogram hold guards both words. Do not copy
                // them when their epoch has expired or been replaced.
                3: tx_wdata=32'(hist_overlap_admit);
                4: tx_wdata=32'(hist_overlap_ack);
                default: tx_wdata=0;
            endcase
    end
    always_ff @(posedge cpu_clk)
        if (!cpu_reset && tx_put) packet[tx_windex]<=tx_wdata;
    always_ff @(posedge cpu_clk) begin
        if (gap_end) begin
            end_ordinal <= end_ordinal+1'b1;
            if (hist_counting && !gap_begin && !gap_cancel)
                accepted_ordinal <= end_ordinal+1'b1;
        end
        case (tx)
            TX_IDLE: if (start_tx) begin
                have_last <= 1;
                last_sequence <= hist_sequence;
                tx_sequence <= hist_sequence;
                tx_id <= accepted_ordinal;
                tx_cycles <= {hist_saturated || join_saturated || cpu_profile_bad ||
                             join_cycles!=hist_cycles,31'(hist_cycles)};
                head <= 0;
                issued <= 0;
                received <= 0;
                tx <= TX_HEAD;
            end
            TX_HEAD: if (!same_record) tx<=TX_IDLE;
                     else if (head==4) tx<=TX_SCAN;
                     else head<=head+1'b1;
            TX_SCAN: begin
                if (hist_read) issued<=issued+1'b1;
                if (same_record && hist_valid) begin
                    received<=received+1'b1;
                    if (received==7) begin
                        aux_index<=0;
                        tx<=TX_AUX;
                    end
                end
                if (!same_record) tx<=TX_IDLE;
            end
            TX_AUX: if (!same_record) tx<=TX_IDLE;
                else if (aux_index==15) begin
                    tx<=TX_JOIN;
                    join_issued<=0;
                    join_received<=0;
                end
                    else aux_index<=aux_index+1'b1;
            TX_JOIN: if (!same_record) tx<=TX_IDLE;
                else begin
                    if (join_read) join_issued<=join_issued+1'b1;
                    if (join_valid) begin
                        join_received<=join_received+1'b1;
                        if (join_received==8'(JOIN_WORDS-1)) tx<=TX_POST;
                    end
                end
            TX_POST: begin
                req<=!req;
                tx<=TX_WAIT;
            end
            TX_WAIT: if (ack_seen==req) tx<=TX_IDLE;
            default: tx<=TX_IDLE;
        endcase
        if (cpu_reset) begin
            tx<=TX_IDLE;
            req<=0;
            end_ordinal<=ORD_SEED;
            accepted_ordinal<=ORD_SEED;
            have_last<=0;
            last_sequence<=0;
            tx_id<=0;
            tx_sequence<=0;
            tx_cycles<=0;
            {head,issued,received,aux_index}<='0;
            {join_issued,join_received}<='0;
        end
    end

    // A single Holly metadata slot (newest marker) deliberately drops a record
    // on association overrun rather than cross-joining epochs. A second,
    // already sealed record can wait behind a pinned front record.
    logic [31:0] meta_ordinal,meta_done,meta_next,meta_ticks;
    logic meta_valid;
    logic [31:0] rx_data,rx_id,rx_sequence,rx_cycles,sealed_done,sealed_ticks;
    logic [34:0] rx_sum,rx_wram_sum;
    logic [32:0] rx_overlap_sum;
    logic rx_overlap_odd;
    logic [7:0] rx_index;
    logic [39:0] rx_join_sum;
    logic [34:0] rx_cpu_sum;
    logic rx_cpu_bad;
    logic [31:0] rx_irq_total,rx_irq_unique;
    typedef enum logic [2:0] {RX_IDLE,RX_READ,RX_TAKE,RX_SEAL,RX_META} rx_t;
    rx_t rx;
    // Two banks share one RAM. While a front record is pinned the
    // receiver can write only the other bank.
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] host_banks[0:511];
    logic front,front_valid,staged,pinned;
    // Configuration-time token. Never reuse a lease after a logical
    // observer reset, even if an old host read is still in flight.
    logic [31:0] lease=LEASE_SEED;
    localparam int PIN_BITS=$clog2(PIN_EDGES+1);
    logic [PIN_BITS-1:0] pin_left;
    logic [31:0] drops;
    wire acquire = !holly_reset && select_trace && selected_index==8'hb1;
    wire release_pin = select_trace && selected_index==8'hb2;
    wire promote = staged && !pinned && !acquire;
    wire rx_pending = req_seen!=ack;
    wire [32:0] expected_cpu_cycles={meta_ticks,1'b0};
    wire exact = meta_valid && meta_ordinal==rx_id && meta_next==meta_done+1'b1 &&
                 !rx_cycles[31] && expected_cpu_cycles!=0 &&
                 expected_cpu_cycles=={1'b0,rx_cycles} && rx_sum==35'(rx_cycles) &&
                 !rx_cpu_bad && rx_cpu_sum==35'(rx_cycles) &&
                 rx_join_sum==40'(rx_cycles) &&
                 !rx_overlap_odd && {2'b0,rx_overlap_sum}<=rx_wram_sum;
    wire drop_event = (rx==RX_IDLE && rx_pending && staged && !promote) ||
                      (rx==RX_SEAL && !exact);
    logic [7:0] host_windex;
    logic [31:0] host_wdata;
    wire put_aux = rx==RX_TAKE && rx_index inside {8'd3,8'd4};
    wire put_bin = rx==RX_TAKE && rx_index>=5 && rx_index<=12;
    wire put_cpu = rx==RX_TAKE && rx_index>=13 && rx_index<=28;
    wire put_join = rx==RX_TAKE && rx_index>=8'(JOIN_BASE);
    always_comb begin
        host_windex = put_cpu ? rx_index+8'd3 : put_bin ? rx_index+8'd3 :
                      put_aux ? rx_index-8'd3 : rx_index;
        case (rx_index)
            4: host_wdata=rx_id;
            5: host_wdata=sealed_done;
            6: host_wdata=sealed_ticks;
            default: host_wdata=rx_sequence;
        endcase
        if (put_bin || put_aux || put_cpu || put_join) host_wdata=rx_data;
    end
    wire write_host_word = !holly_reset && (put_bin || put_aux || put_cpu || put_join || rx==RX_META);
    always_ff @(posedge holly_clk) begin
        if (rx==RX_READ) rx_data <= packet[rx_index];
        if (write_host_word)
            host_banks[{!front,host_windex}] <= host_wdata;
    end
    // The mailbox latches trace_index on the selector write edge.
    // Sample the incoming index on that same edge so the following
    // data read sees the selected RAM word without an additional cycle.
    // Reuse the two original tagged adjunct selectors. 8c rewinds and
    // returns the previous number of 8d select commands. 8d advances at
    // SELECT, not at DATA read. The first two words are the SQ overlaps.
    logic [7:0] cursor,cursor_report;
    logic stream_word_valid;
    wire stream_select = !holly_reset && select_trace && pinned && selected_index==8'h8d;
    wire stream_read = stream_select && cursor<8'(STREAM_WORDS);
    wire [7:0] host_rindex = stream_select ? (cursor<2 ? cursor : cursor+8'(JOIN_BASE-2)) :
                            {3'b0,selected_index[7:4]==4'hc,selected_index[3:0]};
    wire read_host_word = !holly_reset && select_trace && pinned &&
                          ((selected_index>=8'hb4 && selected_index<=8'hcf) || stream_read);
    logic [31:0] host_word;
    always_ff @(posedge holly_clk)
        if (read_host_word)
            host_word <= host_banks[{front,host_rindex}];

    // The existing adjunct selectors carry health only while unpinned.
    // These are registered reads of related-clock counters, not a second
    // packet queue. The reader repeats the sweep to get stable totals.
    logic health_mode;
    logic [31:0] health_word;
    logic [15:0] health_epoch=0;
    logic reset_seen=0;
    wire health_select = !holly_reset && select_trace && !pinned && health_mode && selected_index==8'h8d;
    // B3 keeps its pinned-lease meaning. Only an unpinned reader that has
    // deliberately read the entire extended health page can arm the latch.
    wire arm_select = !holly_reset && select_trace && !pinned && health_mode &&
                      cursor==8'd8 && trace_index==8'h8d && selected_index==8'hb3;
    always_ff @(posedge holly_clk) begin
        arm_axi<=arm_select;
        reset_seen<=holly_reset;
        if (holly_reset && !reset_seen && !(&health_epoch)) health_epoch<=health_epoch+1'b1;
        if (holly_reset || acquire || (select_trace && selected_index==8'h8c))
            health_word<=0;
        else if (health_select) begin
            case (cursor)
                0: health_word<=discard_counts[0]; // marker discards and writer DONEs
                1: health_word<=discard_counts[1]; // SQ and SH-4/AXI discards
                2: health_word<=discard_counts[2]; // histogram discards
                3: health_word<=meta_ordinal;      // paired markers, including discarded gaps
                4: health_word<=hist_sequence;     // completed CPU histograms
                5: health_word<=32'h47415831;      // GAX1, first AXI failure extension
                6,7: health_word<=axi_failure[cursor[0] ? 0 : 1];
                default: health_word<=0;
            endcase
        end
    end
    always_comb begin
        case (trace_index)
            8'hb0: trace_value=32'h47504a32; // GPJ2, the GPJ1 window with SH-4 detail
            8'hb7: trace_value=pinned ? host_word : 32'h44575431; // DWT1 extension; sequence under pin
            8'hb1,8'hb3: trace_value=pinned ? lease : '0;
            8'hb2: trace_value=drops;
            8'h8c: trace_value=pinned ? 32'(cursor_report) : {16'h4744,health_epoch};
            8'h8d: trace_value=pinned ? (stream_word_valid ? host_word : '0) :
                                      (health_mode ? health_word : '0);
            default: trace_value=pinned && trace_index[7:4] inside {4'hb,4'hc} ? host_word : '0;
        endcase
    end
    always_ff @(posedge holly_clk) begin
        if (select_trace && selected_index==8'h8c) begin
            if (pinned) cursor_report<=cursor;
            cursor<=0;
            stream_word_valid<=0;
            health_mode<=!pinned;
        end else if (stream_select) begin
            stream_word_valid<=stream_read;
            if (stream_read) cursor<=cursor+1'b1;
            else cursor<=8'(STREAM_WORDS+1); // an extra read must fail the cursor bookend
        end else if (arm_select) health_mode<=0;
        else if (health_select && cursor<8'd8) cursor<=cursor+1'b1;
        if (pair_valid) begin
            meta_valid<=1;
            meta_ordinal<=meta_ordinal+1'b1;
            {meta_done,meta_next,meta_ticks}<={pair_done_request,pair_next_request,pair_ticks};
        end
        if (promote) begin
            front<=!front;
            front_valid<=1;
            staged<=0;
        end
        if (pinned) begin
            if (release_pin || pin_left==1) pinned<=0;
            else pin_left<=pin_left-1'b1;
        end else if (acquire && front_valid && !(&lease)) begin
            pinned<=1;
            // Each publication is consumable once. If polling expires,
            // it is a lost sample, not a second copy of the same interval.
            front_valid<=0;
            lease<=lease+1'b1;
            pin_left<=PIN_BITS'(PIN_EDGES);
            {cursor,cursor_report,stream_word_valid}<='0;
            health_mode<=0;
        end
        if (drop_event && !(&drops)) drops<=drops+1'b1;
        case (rx)
            RX_IDLE: if (rx_pending) begin
                if (!staged) begin
                    rx_index<=0;
                    rx_cpu_sum<=0;
                    rx_cpu_bad<=0;
                    rx_sum<=0;
                    rx_wram_sum<=0;
                    rx_join_sum<=0;
                    rx<=RX_READ;
                end else if (!promote)
                    ack<=req_seen;
            end
            RX_READ: rx<=RX_TAKE;
            RX_TAKE: begin
                case (rx_index)
                    0: rx_id<=rx_data;
                    1: rx_sequence<=rx_data;
                    2: rx_cycles<=rx_data;
                    3: begin
                        rx_overlap_sum<={1'b0,rx_data};
                        rx_overlap_odd<=rx_data[0];
                    end
                    4: begin
                        rx_overlap_sum<=rx_overlap_sum+{1'b0,rx_data};
                        rx_overlap_odd<=rx_overlap_odd || rx_data[0];
                    end
                    default: begin
                        if (rx_index<=12) begin
                            rx_sum<=rx_sum+35'(rx_data);
                            if (rx_index>=6 && rx_index<=10)
                                rx_wram_sum<=rx_wram_sum+35'(rx_data);
                        end else if (rx_index<=20) rx_cpu_sum<=rx_cpu_sum+35'(rx_data);
                        else if (rx_index<=28) begin
                            if (rx_data>rx_cycles) rx_cpu_bad<=1;
                            if (rx_index<=24 && rx_data>(rx_cycles>>1)) rx_cpu_bad<=1;
                            if (rx_index==25) rx_irq_total<=rx_data;
                            if (rx_index==26) rx_irq_unique<=rx_data;
                            if (rx_index==27 &&
                                ({1'b0,rx_irq_unique}+{1'b0,rx_data}>{1'b0,rx_irq_total})) rx_cpu_bad<=1;
                        end else begin
                            // Check the original budget before reusing its accumulator
                            // for the independently counted DATA_WAIT split and complement.
                            if (rx_index==8'(JOIN_BASE+BASE_JOIN_WORDS)) begin
                                if (rx_join_sum!=40'(rx_cycles)) rx_cpu_bad<=1;
                                rx_join_sum<=40'(rx_data);
                            end else rx_join_sum<=rx_join_sum+40'(rx_data);
                            // Parent slots must be empty in every band. Their
                            // detail leaves are the only on-wire contributors.
                            if (rx_index<8'(JOIN_BASE+BASE_JOIN_WORDS) && rx_data!=0 &&
                                rx_index[5:0] inside {6'(JOIN_BASE+2),6'(JOIN_BASE+6)})
                                rx_cpu_bad<=1;
                        end
                    end
                endcase
                rx_index<=rx_index==28 ? 8'(JOIN_BASE) : rx_index+1'b1;
                rx<=rx_index==8'(PACKET_WORDS-1) ? RX_SEAL : RX_READ;
            end
            RX_SEAL: if (exact) begin
                {sealed_done,sealed_ticks}<={meta_done,meta_ticks};
                rx_index<=4;
                rx<=RX_META;
            end else begin
                ack<=req_seen;
                rx<=RX_IDLE;
            end
            RX_META: if (rx_index==7) begin
                staged<=1;
                ack<=req_seen;
                rx<=RX_IDLE;
            end else rx_index<=rx_index+1'b1;
            default: rx<=RX_IDLE;
        endcase
        if (holly_reset) begin
            {meta_valid,front,front_valid,staged,pinned,ack}<='0;
            meta_ordinal<=ORD_SEED;
            {meta_done,meta_next,meta_ticks,rx_id,rx_sequence,rx_cycles,rx_sum,rx_wram_sum,rx_overlap_sum,rx_overlap_odd,rx_index,pin_left,drops,sealed_done,sealed_ticks}<='0;
            rx_join_sum<=0;
            {cursor,cursor_report,stream_word_valid}<='0;
            health_mode<=0;
            rx<=RX_IDLE;
        end
    end
`ifdef VERILATOR
    initial begin
        assert(COUNT_BITS>0 && COUNT_BITS<=31);
        assert(PIN_EDGES>=1);
    end
    assert property (@(posedge holly_clk) disable iff (holly_reset)
        pinned |=> $stable(front));
    assert property (@(posedge holly_clk) disable iff (holly_reset)
        rx!=RX_IDLE |-> !staged);
`endif
endmodule
