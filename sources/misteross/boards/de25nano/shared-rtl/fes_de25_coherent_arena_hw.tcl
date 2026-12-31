# SPDX-License-Identifier: GPL-3.0-or-later
# Platform Designer component descriptor for fes_de25_coherent_arena 1.0 (ADR 0020 Phase 4).
package require -exact qsys 24.3

set_module_property NAME fes_de25_coherent_arena
set_module_property VERSION 1.0
set_module_property DISPLAY_NAME "FES DE25 Coherent Arena (ACE5-Lite)"
set_module_property DESCRIPTION "Bounded 256 KiB-2 MiB coherent arena DMA guard and 256-bit ACE5-Lite manager for Agilex 5 fpga2hps"
set_module_property AUTHOR "FES"
set_module_property INTERNAL false
set_module_property OPAQUE_ADDRESS_MAP true

add_fileset QUARTUS_SYNTH QUARTUS_SYNTH "" ""
set_fileset_property QUARTUS_SYNTH TOP_LEVEL fes_de25_coherent_arena
set_fileset_property QUARTUS_SYNTH ENABLE_RELATIVE_INCLUDE_PATHS true
add_fileset_file generated/fes_de25_coherent_arena.vh SYSTEM_VERILOG_INCLUDE PATH generated/fes_de25_coherent_arena.vh
add_fileset_file fes_de25_coherent_arena_control.v VERILOG PATH fes_de25_coherent_arena_control.v
add_fileset_file fes_de25_coherent_arena.v VERILOG PATH fes_de25_coherent_arena.v TOP_LEVEL_FILE

# Control plane clock & reset
add_interface clk_sys clock end
set_interface_property clk_sys ENABLED true
add_interface_port clk_sys clk_sys clk Input 1

add_interface reset_n reset end
set_interface_property reset_n associatedClock clk_sys
set_interface_property reset_n synchronousEdges DEASSERT
add_interface_port reset_n reset_n reset_n Input 1

# Core / ACE5-Lite clock & reset
add_interface core_clk clock end
set_interface_property core_clk ENABLED true
add_interface_port core_clk core_clk clk Input 1

add_interface core_reset_n reset end
set_interface_property core_reset_n associatedClock core_clk
set_interface_property core_reset_n synchronousEdges DEASSERT
add_interface_port core_reset_n core_reset_n reset_n Input 1

# LWH2F 64-byte byte-addressed Avalon-MM control slave (offset 0x10800)
add_interface avs avalon end
set_interface_property avs addressUnits SYMBOLS
set_interface_property avs associatedClock clk_sys
set_interface_property avs associatedReset reset_n
set_interface_property avs bitsPerSymbol 8
set_interface_property avs burstOnBurstBoundariesOnly false
set_interface_property avs explicitAddressSpan 64
set_interface_property avs linewrapBursts false
set_interface_property avs maximumPendingReadTransactions 1
set_interface_property avs maximumPendingWriteTransactions 1
set_interface_property avs readLatency 0
set_interface_property avs readWaitTime 0
set_interface_property avs setupTime 0
set_interface_property avs timingUnits Cycles
set_interface_property avs writeWaitTime 0
add_interface_port avs avs_address address Input 6
add_interface_port avs avs_read read Input 1
add_interface_port avs avs_write write Input 1
add_interface_port avs avs_byteenable byteenable Input 4
add_interface_port avs avs_writedata writedata Input 32
add_interface_port avs avs_readdata readdata Output 32
add_interface_port avs avs_readdatavalid readdatavalid Output 1
add_interface_port avs avs_writeresponsevalid writeresponsevalid Output 1
add_interface_port avs avs_response response Output 2
add_interface_port avs avs_waitrequest waitrequest Output 1

# Core-facing 64-byte cache-line command conduit
add_interface core_coh conduit end
set_interface_property core_coh associatedClock core_clk
set_interface_property core_coh associatedReset core_reset_n
add_interface_port core_coh core_hold hold Input 1
add_interface_port core_coh req_valid req_valid Input 1
add_interface_port core_coh req_write req_write Input 1
add_interface_port core_coh req_doorbell req_doorbell Input 1
add_interface_port core_coh req_offset req_offset Input 32
add_interface_port core_coh req_ready req_ready Output 1
add_interface_port core_coh rsp_valid rsp_valid Output 1
add_interface_port core_coh rsp_fault rsp_fault Output 1
add_interface_port core_coh buf_addr buf_addr Output 4
add_interface_port core_coh buf_rdata buf_rdata Input 32
add_interface_port core_coh buf_we buf_we Output 1
add_interface_port core_coh buf_wdata buf_wdata Output 32
add_interface_port core_coh aw_handshake_pulse aw_handshake_pulse Output 1

# 256-bit ACE5-Lite manager -> agilex_hps.fpga2hps (f2s_data_width=256, f2s_SMMU=true)
add_interface m_ace5lite ace5lite start
set_interface_property m_ace5lite associatedClock core_clk
set_interface_property m_ace5lite associatedReset core_reset_n
set_interface_property m_ace5lite atomicTransactions true
set_interface_property m_ace5lite cacheStashTransactions true
set_interface_property m_ace5lite untranslatedTransactions true
set_interface_property m_ace5lite readIssuingCapability 1
set_interface_property m_ace5lite writeIssuingCapability 1
set_interface_property m_ace5lite combinedIssuingCapability 1
add_interface_port m_ace5lite m_awid awid Output 5
add_interface_port m_ace5lite m_awaddr awaddr Output 32
add_interface_port m_ace5lite m_awdomain awdomain Output 2
add_interface_port m_ace5lite m_awsnoop awsnoop Output 4
add_interface_port m_ace5lite m_awlen awlen Output 8
add_interface_port m_ace5lite m_awsize awsize Output 3
add_interface_port m_ace5lite m_awburst awburst Output 2
add_interface_port m_ace5lite m_awlock awlock Output 1
add_interface_port m_ace5lite m_awcache awcache Output 4
add_interface_port m_ace5lite m_awprot awprot Output 3
add_interface_port m_ace5lite m_awqos awqos Output 4
add_interface_port m_ace5lite m_awregion awregion Output 4
add_interface_port m_ace5lite m_awstashnid awstashnid Output 11
add_interface_port m_ace5lite m_awstashniden awstashniden Output 1
add_interface_port m_ace5lite m_awstashlpid awstashlpid Output 5
add_interface_port m_ace5lite m_awstashlpiden awstashlpiden Output 1
add_interface_port m_ace5lite m_awatop awatop Output 6
add_interface_port m_ace5lite m_awuser awuser Output 8
add_interface_port m_ace5lite m_awmmusecsid awmmusecsid Output 1
add_interface_port m_ace5lite m_awmmusid awmmusid Output 16
add_interface_port m_ace5lite m_awvalid awvalid Output 1
add_interface_port m_ace5lite m_awready awready Input 1
add_interface_port m_ace5lite m_wdata wdata Output 256
add_interface_port m_ace5lite m_wstrb wstrb Output 32
add_interface_port m_ace5lite m_wlast wlast Output 1
add_interface_port m_ace5lite m_wuser wuser Output 8
add_interface_port m_ace5lite m_wvalid wvalid Output 1
add_interface_port m_ace5lite m_wready wready Input 1
add_interface_port m_ace5lite m_bid bid Input 5
add_interface_port m_ace5lite m_bresp bresp Input 2
add_interface_port m_ace5lite m_buser buser Input 8
add_interface_port m_ace5lite m_bvalid bvalid Input 1
add_interface_port m_ace5lite m_bready bready Output 1
add_interface_port m_ace5lite m_arid arid Output 5
add_interface_port m_ace5lite m_araddr araddr Output 32
add_interface_port m_ace5lite m_ardomain ardomain Output 2
add_interface_port m_ace5lite m_arsnoop arsnoop Output 4
add_interface_port m_ace5lite m_arlen arlen Output 8
add_interface_port m_ace5lite m_arsize arsize Output 3
add_interface_port m_ace5lite m_arburst arburst Output 2
add_interface_port m_ace5lite m_arlock arlock Output 1
add_interface_port m_ace5lite m_arcache arcache Output 4
add_interface_port m_ace5lite m_arprot arprot Output 3
add_interface_port m_ace5lite m_arqos arqos Output 4
add_interface_port m_ace5lite m_arregion arregion Output 4
add_interface_port m_ace5lite m_aruser aruser Output 8
add_interface_port m_ace5lite m_armmusecsid armmusecsid Output 1
add_interface_port m_ace5lite m_armmusid armmusid Output 16
add_interface_port m_ace5lite m_arvalid arvalid Output 1
add_interface_port m_ace5lite m_arready arready Input 1
add_interface_port m_ace5lite m_rid rid Input 5
add_interface_port m_ace5lite m_rdata rdata Input 256
add_interface_port m_ace5lite m_rresp rresp Input 2
add_interface_port m_ace5lite m_rlast rlast Input 1
add_interface_port m_ace5lite m_ruser ruser Input 8
add_interface_port m_ace5lite m_rvalid rvalid Input 1
add_interface_port m_ace5lite m_rready rready Output 1
