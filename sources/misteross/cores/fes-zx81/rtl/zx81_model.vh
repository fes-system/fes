// SPDX-License-Identifier: GPL-2.0-or-later
// ZX81-family models. zx81_machine takes one of the ZX81_MODEL_ID_* codes as
// its `model` input. A shell that still builds one model per package defines
// one of ZX81_MODEL_ZX80, ZX81_MODEL_TS1000 or ZX81_MODEL_TS1500 (none is the
// Sinclair ZX81) and ties the input to ZX81_MODEL_ID. The define, not a
// parameter, selects the linked ROM lanes so their routed cell names stay flat.
`ifndef ZX81_MODEL_VH
`define ZX81_MODEL_VH
`define ZX81_MODEL_ID_ZX81 2'd0
`define ZX81_MODEL_ID_ZX80 2'd1
`define ZX81_MODEL_ID_TS1000 2'd2
`define ZX81_MODEL_ID_TS1500 2'd3
`ifdef ZX81_MODEL_ZX80
`define ZX81_MODEL_ID `ZX81_MODEL_ID_ZX80
`define ZX81_ROM_4K
`elsif ZX81_MODEL_TS1000
`define ZX81_MODEL_ID `ZX81_MODEL_ID_TS1000
`elsif ZX81_MODEL_TS1500
`define ZX81_MODEL_ID `ZX81_MODEL_ID_TS1500
`else
`define ZX81_MODEL_ID `ZX81_MODEL_ID_ZX81
`endif
`endif
