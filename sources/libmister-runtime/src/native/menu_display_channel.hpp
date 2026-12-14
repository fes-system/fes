// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include <cstdint>
namespace mister { namespace native {
// The command channel a session display is driven through: a core's FES GP
// mailbox, or a MiSTer shell's own DISPLAY and REPLY registers. Both carry
// the same display-plane opcodes and one 16-bit reply.
class MenuDisplayChannel {
public:
 virtual ~MenuDisplayChannel() {}
 virtual Error Exchange(std::uint8_t opcode,std::uint8_t index,std::uint16_t argument,
  std::uint64_t absolute_deadline_ms,std::uint16_t* response)=0;
 // An exchange left ambiguous; nothing more is issued until Recover succeeds.
 virtual bool Poisoned()=0;
 // Re-establishes an ambiguous channel against the same core without issuing
 // a display command.
 virtual Error Recover(const CoreDescriptor& identity,std::uint64_t absolute_deadline_ms)=0;
};
} }
