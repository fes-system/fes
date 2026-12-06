// SPDX-License-Identifier: MIT
// Pentium legacy paging. The requester supplies access type and privilege
// (descriptor/TSS reads are supervisor accesses even when initiated at CPL3).
// Each completed walk returns the translation and the effective rights for a
// 4 KiB TLB entry. A 4 MiB page may also be cached one 4 KiB slice at a time.
module pcp5_page_walk (
    input  logic clk, reset,
    input  logic request,
    output logic request_ready, busy,
    input  logic [31:0] linear,
    input  logic [19:0] directory,
    input  logic user_access, write_access, write_protect, page_size_extensions,
    output logic response, page_fault,
    output logic [3:0] fault_code, // RSVD, U/S, W/R, P
    output logic [31:0] resolved_linear, physical,
    output logic allow_user, allow_write, dirty,
    // Use the physical AT memory port, including A20 and cache coherence.
    // The aligned dword request is held until the single completion edge.
    output logic mem_valid, mem_write,
    output logic [31:0] mem_addr, mem_wdata,
    input  logic mem_ready,
    input  logic [31:0] mem_rdata
);
    typedef enum logic [2:0] {IDLE, READ_PDE, READ_PTE, WRITE_PDE, WRITE_LEAF, DONE} state_t;
    state_t state;
    logic [31:0] pde_addr, pte_addr, pde, leaf;
    logic user_q, write_q, wp_q, pse_q, leaf_large;
    logic leaf_missing_bits;

    wire large_leaf = state == READ_PDE && pse_q && mem_rdata[7];
    wire shared_user = mem_rdata[2] && (state == READ_PDE || pde[2]);
    wire shared_write = mem_rdata[1] && (state == READ_PDE || pde[1]);
    wire reserved = large_leaf && |mem_rdata[21:12];
    wire denied = (user_q && !shared_user) || (write_q && (user_q || wp_q) && !shared_write);
    wire need_leaf = !mem_rdata[5] || (write_q && !mem_rdata[6]);

    assign busy = state != IDLE;
    assign request_ready = !busy && !reset;
    assign response = state == DONE && !reset;
    assign mem_valid = !reset && (state == READ_PDE || state == READ_PTE ||
                                   state == WRITE_PDE || state == WRITE_LEAF);
    assign mem_write = state == WRITE_PDE || state == WRITE_LEAF;
    assign mem_addr = state == READ_PTE || (state == WRITE_LEAF && !leaf_large) ? pte_addr : pde_addr;
    assign mem_wdata = state == WRITE_PDE ? pde | 32'h20 : leaf | (write_q ? 32'h60 : 32'h20);

`ifdef PCP5_HIGH_CLOCK
    // Sample the prospective PDE address while idle. The arbiter's live
    // request still controls when the walk starts, but no longer enables
    // this address bank. Idle samples are not visible as memory accesses.
    // The address sampled on the start edge stays put through A/D writes.
    always_ff @(posedge clk)
        if (!reset && state == IDLE)
            pde_addr <= {directory,linear[31:22],2'b00};
`endif

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
        end else case (state)
            IDLE: if (request) begin
`ifndef PCP5_HIGH_CLOCK
                pde_addr <= {directory,linear[31:22],2'b00};
`endif
                resolved_linear <= linear;
                user_q <= user_access;
                write_q <= write_access;
                wp_q <= write_protect;
                pse_q <= page_size_extensions;
                page_fault <= 0;
                fault_code <= 0;
                state <= READ_PDE;
            end
            READ_PDE, READ_PTE: if (mem_ready) begin
                if (!mem_rdata[0] || reserved || ((large_leaf || state == READ_PTE) && denied)) begin
                    page_fault <= 1;
                    fault_code <= {mem_rdata[0] && reserved,user_q,write_q,mem_rdata[0]};
                    state <= DONE;
                end else if (state == READ_PDE && !large_leaf) begin
                    pde <= mem_rdata;
                    pte_addr <= {mem_rdata[31:12],resolved_linear[21:12],2'b00};
                    state <= READ_PTE;
                end else begin
                    leaf <= mem_rdata;
                    leaf_large <= large_leaf;
                    leaf_missing_bits <= need_leaf;
                    physical <= large_leaf ? {mem_rdata[31:22],resolved_linear[21:0]} :
                                             {mem_rdata[31:12],resolved_linear[11:0]};
                    allow_user <= shared_user;
                    allow_write <= shared_write;
                    dirty <= mem_rdata[6] || write_q;
                    if (!large_leaf && !pde[5]) state <= WRITE_PDE;
                    else state <= need_leaf ? WRITE_LEAF : DONE;
                end
            end
            WRITE_PDE: if (mem_ready) state <= leaf_missing_bits ? WRITE_LEAF : DONE;
            WRITE_LEAF: if (mem_ready) state <= DONE;
            DONE: state <= IDLE;
            default: state <= IDLE;
        endcase
    end
endmodule
