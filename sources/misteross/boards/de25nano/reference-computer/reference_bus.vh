// SPDX-License-Identifier: GPL-2.0-or-later
// The registered expansion bus between the reference machine and a PR slot.
// The request carries whole one-clock writes; reads follow the held address.
`ifndef REFERENCE_BUS_VH
`define REFERENCE_BUS_VH
`define REFERENCE_REQUEST_BITS 24
`define REFERENCE_REQUEST_DATA 7:0
`define REFERENCE_REQUEST_ADDRESS 21:8
`define REFERENCE_REQUEST_WRITE 22
`define REFERENCE_REQUEST_RUN 23
`define REFERENCE_RESPONSE_BITS 9
`define REFERENCE_RESPONSE_DATA 7:0
`define REFERENCE_RESPONSE_PRESENT 8
`endif
