// Pentium protected-mode selector lookup. The owner installs a returned
// cache only on successful completion. Descriptor-table accesses are linear
// supervisor accesses; the paging unit supplies the precise #PF error code.
module pcp5_descriptor (
    input wire clk, reset, start,
    output wire ready,
    input wire [2:0] operation,
    input wire [15:0] selector,
    input wire [1:0] cpl,
    input wire check_offset,
    input wire [31:0] target_offset,
    input wire [31:0] gdtr_base, ldtr_base, ldtr_limit,
    input wire [15:0] gdtr_limit,
    input wire ldtr_valid,
    output logic done, fault,
    output logic [4:0] fault_vector,
    output logic [31:0] fault_error,
    output logic cache_valid,
    output logic [15:0] cache_selector, cache_ar,
    output logic [31:0] cache_base, cache_limit,
    output wire [63:0] raw_descriptor,
    output wire mem_valid, mem_write, mem_lock,
    output wire [31:0] mem_addr, mem_wdata,
    output wire [3:0] mem_be,
    input wire mem_ready, mem_fault,
    input wire [31:0] mem_rdata, mem_fault_error
);
    // READ_RAW returns an unmodified descriptor for ID-independent gate and
    // task dispatch. Its caller applies the transfer-specific checks.
    localparam [2:0] LOAD_DATA=0, LOAD_SS=1, DIRECT_CS=2, LOAD_LDT=3, LOAD_TR=4, READ_RAW=5, CALL_TARGET=6, FINISH_CALL=7;
    typedef enum logic [2:0] {IDLE, CHECK_TABLE, READ_LOW, READ_HIGH, CHECK_TYPE, UPDATE} phase_t;
    phase_t phase;
    logic [2:0] op;
    logic [1:0] privilege;
    logic [15:0] sel;
    logic [31:0] entry, low_q, high_q;
    logic [15:0] fault_error_q;
    logic table_ok, check_target;
    assign fault_error = {16'd0, fault_error_q};
    wire [15:0] offset={selector[15:3],3'b000};
    wire [31:0] table_limit=selector[2] ? ldtr_limit : {16'b0,gdtr_limit};
    wire [7:0] access_byte=high_q[15:8];
    wire [3:0] descriptor_type=access_byte[3:0];
    wire [1:0] dpl=access_byte[6:5];
    wire system_descriptor=!access_byte[4];
    wire code=access_byte[3], conforming=code && access_byte[2];
    wire [19:0] limit20={high_q[19:16],low_q[15:0]};
    wire [31:0] expanded_limit=high_q[23] ? {limit20,12'hfff} : {12'd0,limit20};
    wire ltr=op==LOAD_TR;
    wire null_selector=sel[15:2]==0;
    wire [31:0] selector_error={16'd0,sel[15:2],2'b0};
    wire set_accessed=op<=DIRECT_CS && !access_byte[0];
    wire [7:0] updated_access=access_byte|(ltr ? 8'h02 : set_accessed ? 8'h01 : 8'h00);
    assign cache_selector = (cache_valid && op == DIRECT_CS) ? {sel[15:2], privilege} : sel;
    assign cache_base     = cache_valid ? {high_q[31:24], high_q[7:0], low_q[31:16]} : 32'd0;
    assign cache_limit    = cache_valid ? expanded_limit : 32'd0;
    assign cache_ar       = cache_valid ? {high_q[23:22], 1'b0, high_q[20], 4'd0, updated_access} : 16'd0;
    logic allowed;
    always_comb begin
        case (op)
            LOAD_DATA: allowed=!system_descriptor && (!code || access_byte[1]) &&
                               (conforming || (privilege<=dpl && sel[1:0]<=dpl));
            LOAD_SS: allowed=!system_descriptor && !code && access_byte[1] &&
                             privilege==dpl && sel[1:0]==privilege;
            DIRECT_CS,CALL_TARGET: allowed=system_descriptor ? op==CALL_TARGET :
                               code && (conforming ? dpl<=privilege : dpl==privilege && sel[1:0]<=privilege);
            LOAD_LDT: allowed=system_descriptor && descriptor_type==2;
            LOAD_TR: allowed=system_descriptor && (descriptor_type==1 || descriptor_type==9);
            default: allowed=op==READ_RAW;
        endcase
    end

    assign ready=phase==IDLE;
    assign mem_valid=phase==READ_LOW || phase==READ_HIGH || phase==UPDATE;
    assign mem_write=phase==UPDATE;
    // The arbiter must exclude competing writes between the table read and
    // the accessed/busy update, including a held write response.
    assign mem_lock=phase==READ_LOW || phase==READ_HIGH || phase==CHECK_TYPE || phase==UPDATE;
    assign mem_addr=phase==READ_LOW ? entry : entry+(phase==UPDATE && !ltr ? 32'd5 : 32'd4);
    assign mem_be=phase==UPDATE && !ltr ? 4'b0001 : 4'b1111;
    assign mem_wdata=ltr ? high_q|32'h00000200 : {24'd0,updated_access};
    assign raw_descriptor={high_q,low_q};

    task automatic finish_fault(input logic [4:0] vector,input logic [31:0] error_code);
        begin
            fault<=1; fault_vector<=vector; fault_error_q<=error_code[15:0];
            cache_valid<=0; done<=1; phase<=IDLE;
        end
    endtask
    always_ff @(posedge clk) begin
        done<=0;
        if (reset) begin phase<=IDLE; done<=0; fault<=0; cache_valid<=0; end
        else if (mem_valid && mem_ready && mem_fault) finish_fault(14,mem_fault_error);
        else case (phase)
            IDLE: if (start) begin
                // A same-ring direct far CALL pushes its return frame between
                // checking the descriptor and checking EIP / marking it accessed.
                op<=operation==FINISH_CALL ? DIRECT_CS : operation; sel<=selector; privilege<=cpl; check_target<=check_offset;
                entry<=(selector[2] ? ldtr_base : gdtr_base)+{16'd0,offset};
                table_ok<=(!selector[2] || ldtr_valid) && {16'd0,offset[15:3],3'b111}<=table_limit;
                fault<=0; fault_vector<=0; fault_error_q<=0;
                cache_valid<=0;
                phase<=operation==FINISH_CALL ? CHECK_TYPE : CHECK_TABLE;
            end
            CHECK_TABLE: begin
                if ((op==LOAD_LDT || op==LOAD_TR) && privilege!=0) finish_fault(13,0);
                else if (null_selector && (op==LOAD_DATA || op==LOAD_LDT)) begin
                    done<=1; phase<=IDLE;
                end else if (null_selector || !table_ok || ((op==LOAD_LDT || op==LOAD_TR) && sel[2])) finish_fault(13,selector_error);
                else phase<=READ_LOW;
            end
            READ_LOW: if (mem_ready) begin low_q<=mem_rdata; phase<=READ_HIGH; end
            READ_HIGH: if (mem_ready) begin high_q<=mem_rdata; phase<=CHECK_TYPE; end
            CHECK_TYPE: begin
                if (!allowed) finish_fault(13,selector_error);
                else if (op!=READ_RAW && !(op==CALL_TARGET && system_descriptor) && !access_byte[7]) finish_fault(op==LOAD_SS ? 12 : 11,selector_error);
                else if (op==DIRECT_CS && check_target && target_offset>expanded_limit) finish_fault(13,0);
                else begin
                    if (ltr || set_accessed) phase<=UPDATE;
                    else begin cache_valid<=op!=READ_RAW; done<=1; phase<=IDLE; end
                end
            end
            UPDATE: if (mem_ready) begin cache_valid<=1; done<=1; phase<=IDLE; end
            default: phase<=IDLE;
        endcase
    end
endmodule
