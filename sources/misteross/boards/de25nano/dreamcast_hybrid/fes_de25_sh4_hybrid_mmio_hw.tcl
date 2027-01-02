# SPDX-License-Identifier: GPL-3.0-or-later
# Platform Designer wrapper for fes_de25_sh4_hybrid_mmio (64 KiB core-private MMIO at 0x2002_0000).
package require -exact qsys 24.3

set_module_property NAME fes_de25_sh4_hybrid_mmio
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES Dreamcast SH-4 Hybrid MMIO (Tier A+B)"
set_module_property AUTHOR "FES"
set_module_property INTERNAL false
set_module_property OPAQUE_ADDRESS_MAP true

add_fileset QUARTUS_SYNTH QUARTUS_SYNTH "" ""
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_sh4_hybrid_mmio
set_fileset_property QUARTUS_SYNTH ENABLE_RELATIVE_INCLUDE_PATHS true
add_fileset_file fes_sh4_bridge.sv SYSTEM_VERILOG PATH fes_sh4_bridge.sv
add_fileset_file fes_sh4_sq_dma.sv SYSTEM_VERILOG PATH fes_sh4_sq_dma.sv
add_fileset_file fes_sh7091_tmu.sv SYSTEM_VERILOG PATH fes_sh7091_tmu.sv
add_fileset_file fes_sh7091_intc.sv SYSTEM_VERILOG PATH fes_sh7091_intc.sv
add_fileset_file fes_de25_sh4_hybrid_mmio.sv SYSTEM_VERILOG PATH fes_de25_sh4_hybrid_mmio.sv TOP_LEVEL_FILE

add_interface clk clock end
add_interface_port clk clk clk Input 1

add_interface reset_n reset end
set_interface_property reset_n associatedClock clk
set_interface_property reset_n synchronousEdges DEASSERT
add_interface_port reset_n rst_n reset_n Input 1

# 64 KiB byte-addressed Avalon-MM slave (offset 0x20000)
add_interface avs avalon end
set_interface_property avs addressUnits SYMBOLS
set_interface_property avs associatedClock clk
set_interface_property avs associatedReset reset_n
set_interface_property avs bitsPerSymbol 8
set_interface_property avs explicitAddressSpan 65536
set_interface_property avs maximumPendingReadTransactions 0
set_interface_property avs readLatency 1
set_interface_property avs readWaitTime 0
set_interface_property avs timingUnits Cycles
set_interface_property avs writeWaitTime 0
add_interface_port avs avs_address address Input 16
add_interface_port avs avs_read read Input 1
add_interface_port avs avs_write write Input 1
add_interface_port avs avs_writedata writedata Input 32
add_interface_port avs avs_readdata readdata Output 32
add_interface_port avs avs_waitrequest waitrequest Output 1

# Coherent-arena core command conduit (matches fes_de25_coherent_arena.core_coh)
add_interface coh conduit start
set_interface_property coh associatedClock clk
set_interface_property coh associatedReset reset_n
add_interface_port coh core_hold hold Output 1
add_interface_port coh coh_req_valid req_valid Output 1
add_interface_port coh coh_req_write req_write Output 1
add_interface_port coh coh_req_doorbell req_doorbell Output 1
add_interface_port coh coh_req_offset req_offset Output 32
add_interface_port coh coh_req_ready req_ready Input 1
add_interface_port coh coh_rsp_valid rsp_valid Input 1
add_interface_port coh coh_rsp_fault rsp_fault Input 1
add_interface_port coh coh_buf_addr buf_addr Input 4
add_interface_port coh coh_buf_rdata buf_rdata Output 32
add_interface_port coh coh_buf_we buf_we Input 1
add_interface_port coh coh_buf_wdata buf_wdata Input 32
add_interface_port coh coh_aw_handshake_pulse aw_handshake_pulse Input 1

add_interface hold_in conduit end
set_interface_property hold_in associatedClock clk
set_interface_property hold_in associatedReset reset_n
add_interface_port hold_in ext_hold hold Input 1

add_interface irq conduit end
set_interface_property irq associatedClock clk
set_interface_property irq associatedReset reset_n
add_interface_port irq irq_out irq Output 1
