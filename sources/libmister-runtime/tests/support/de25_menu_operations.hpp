// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/linux/de25_menu.hpp"
#include "native/hardware.hpp"
#include "native/generated/fes_de25_scanout.hpp"
#include "native/generated/fes_application.hpp"
#include <cassert>
#include <functional>
#include <utility>
#include <vector>
namespace mister_test { namespace de25_menu {
using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;
const std::array<std::uint32_t,4> build{{0x76543210,0xfedcba98,0x89abcdef,0x01234567}};
struct TestClock final : Clock {
 std::uint64_t now=0;
 std::uint64_t NowMs() const override{return now;}
};
struct Operations final : De25MenuOperations {
 TestClock clock;
 De25MenuGrant state;
 De25MenuRetirement retirement;
 bool retirement_valid=false,retirement_missing=false;
 unsigned retirement_mutation=0,retirement_queries=0;
 std::uint32_t abi=3;
 int abi_calls=0,allocations=0,infos=0,polls=0,reaps=0,grant_revokes=0,idles=0,closes=0,shares=0;
 int drain_waits=0,peer_waits=0,peers=0,ready_waits=0,pending_polls=0;
 bool allocated=false,grant_open=false,ready=true,wrong_build=false,wrong_generation=false;
 bool never_complete=false,reap_error=false,late_publish=false;
 bool poll_error=false,info_error=false;
 bool retained=false;
 int owner_infos=0;
 std::function<void()> on_reap,on_poll;
 std::uint32_t poll_error_delay=0;
 // A scanout that offers 50 Hz; each configuration of it starts at 60.
 bool refresh_offered=false,refresh_error=false;
 std::vector<std::uint32_t> refreshes;
 std::vector<std::pair<std::uint32_t,std::uint32_t>> published;
 Operations(){Reset();}
 void Reset() {
  const auto generation=state.generation+1;state={};retirement={};retirement_valid=false;state.generation=generation;
  state.version=3;state.allocation_bytes=FesDe25ScanoutAllocationBytes;
  state.slot_bytes=FesDe25ScanoutSlotBytes;state.frame_bytes=FesDe25ScanoutFrameBytes;
  state.width=FesDe25ScanoutFrameWidth;state.height=FesDe25ScanoutFrameHeight;
  state.stride=FesDe25ScanoutFrameStride;state.slots=2;state.back_slot=1;
  state.pending_slot=~std::uint32_t(0);state.build_id=build;
  state.hardware_status=FesDe25ScanoutStatusDrained|(ready?FesDe25ScanoutStatusDisplayReady:0);
 }
 Error OwnerAbi(std::uint32_t* out) override {++abi_calls;*out=abi;return {};}
 Error OwnerInfo(bool* present,De25MenuGrant* out) override {
  ++owner_infos;if(info_error)return {ErrorCode::io_failed,"retained metadata unavailable","menu"};
  *present=retained;*out=state;if(wrong_build)++out->build_id[2];if(wrong_generation)++out->generation;return {};
 }
 // Refusals to come, and the code each one carries.
 int allocation_refusals=0;ErrorCode refusal=ErrorCode::busy;
 Error Allocate(int* out) override {
  assert(!allocated&&!grant_open);++allocations;
  if(allocation_refusals){--allocation_refusals;*out=-1;return {refusal,"DE25 allocation: Cannot allocate memory","menu"};}
  allocated=grant_open=true;Reset();*out=100;return {};
 }
 Error Info(int fd,De25MenuGrant* out) override {
  assert(fd==100&&grant_open);++infos;
  if(info_error)return {ErrorCode::io_failed,"cached metadata unavailable","menu"};
  *out=state;if(wrong_build)++out->build_id[2];if(wrong_generation)++out->generation;return {};
 }
 Error Poll(int fd,De25MenuGrant* out) override {
  assert(fd==100&&grant_open&&out->version==3&&out->generation==state.generation);++polls;
  if(on_poll)on_poll();
  if(poll_error){clock.now+=poll_error_delay;return {ErrorCode::io_failed,"DE25 grant poll: Input/output error","menu"};}
  if(!never_complete&&(state.state&8)&&++pending_polls>=3) {
   state.displayed_sequence=state.accepted_sequence;state.displayed_slot=state.pending_slot;
   state.pending_slot=~std::uint32_t(0);state.pending_sequence=0;state.back_slot=state.displayed_slot^1;
   state.state=2;state.hardware_status&=~FesDe25ScanoutStatusPending;
  }
  *out=state;if(wrong_build)++out->build_id[2];if(wrong_generation)++out->generation;return {};
 }
 Error SetRefresh(int fd,std::uint64_t generation,std::uint32_t hz) override {
  assert(fd==100&&grant_open&&generation==state.generation);
  if(refresh_error)return {ErrorCode::io_failed,"DE25 refresh rate: Input/output error","menu"};
  if(!refresh_offered)return De25MenuOperations::SetRefresh(fd,generation,hz);
  refreshes.push_back(hz);return {};
 }
 bool edid_offered=false;
 Error Edid(int fd,std::uint64_t generation,DisplayEdid* out) override {
  assert(fd==100&&grant_open&&generation==state.generation);
  if(!edid_offered)return De25MenuOperations::Edid(fd,generation,out);
  out->result=DisplayEdid::Result::complete;out->bytes[1]=0xff;return {};
 }
 Error Publish(int fd,std::uint64_t generation,std::uint32_t sequence,std::uint32_t slot) override {
  assert(fd==100&&grant_open&&ready&&generation==state.generation&&state.back_slot==slot);
  published.emplace_back(sequence,slot);state.accepted_sequence=sequence;
  state.pending_sequence=sequence;state.pending_slot=slot;state.back_slot=~std::uint32_t(0);
  state.state=2|8;pending_polls=0;
  state.hardware_status=FesDe25ScanoutStatusConfigured|FesDe25ScanoutStatusRunning|FesDe25ScanoutStatusPending|FesDe25ScanoutStatusDisplayReady;
  if(late_publish)clock.now+=1000;
  return {};
 }
 Error Retirement(int fd,std::uint64_t generation,De25MenuRetirement* out) override {
  assert(fd==100&&grant_open&&generation==state.generation);++retirement_queries;
  if(retirement_missing||!retirement_valid)return {ErrorCode::unsupported_interface,"retirement receipt missing","menu"};
  *out=retirement;
  switch(retirement_mutation){
   case 1:++out->generation;break;case 2:++out->build_id[0];break;
   case 3:++out->allocation_bytes;break;case 4:++out->version;break;
   case 5:out->reserved=1;break;case 6:out->flags=0;break;
   case 7:out->outstanding=1;break;case 8:out->hardware_status|=FesDe25ScanoutStatusRunning;break;
   case 9:++out->accepted_sequence;break;case 10:out->slot_state^=1u<<8;break;
   case 11:out->underflows=1;break;case 12:out->hardware_errors=0x10;break;
  }
  return {};
 }
 Error RevokeGrant(int fd,bool* done) override {
  assert(fd==100&&grant_open);
  ++grant_revokes;
  if(reap_error)return {ErrorCode::io_failed,"uncertain kernel drain","menu"};
  if(drain_waits){--drain_waits;*done=false;return {};}
  state.displayed_sequence=state.accepted_sequence=state.pending_sequence=0;
  state.state=0;state.pending_slot=~std::uint32_t(0);
  state.hardware_status=FesDe25ScanoutStatusDrained|(ready?FesDe25ScanoutStatusDisplayReady:0);
  *done=true;
  return {};
 }
 Error Reap(bool* done) override {
  ++reaps;if(reap_error)return {ErrorCode::io_failed,"uncertain kernel drain","menu"};
  if(drain_waits){--drain_waits;*done=false;return {};}
  if(on_reap)on_reap();
  retirement={};retirement.generation=state.generation;retirement.version=1;retirement.flags=1;
  retirement.build_id=state.build_id;retirement.allocation_bytes=state.allocation_bytes;
  retirement.slot_bytes=state.slot_bytes;retirement.frame_bytes=state.frame_bytes;
  retirement.width=state.width;retirement.height=state.height;retirement.stride=state.stride;retirement.slots=state.slots;
  retirement.hardware_status=FesDe25ScanoutStatusConfigured|FesDe25ScanoutStatusDrained|
   (ready?FesDe25ScanoutStatusDisplayReady:0)|(state.hardware_status&(FesDe25ScanoutStatusFault|FesDe25ScanoutStatusClockFault));
  retirement.hardware_errors=state.hardware_errors;retirement.underflows=state.underflows;
  retirement.accepted_sequence=state.accepted_sequence;retirement.displayed_sequence=state.displayed_sequence;
  retirement.current_sequence=state.displayed_sequence;
  retirement.slot_state=(state.displayed_slot<<8)|state.displayed_slot|
   (state.pending_slot==~std::uint32_t(0)?0:state.pending_slot<<16);
  retirement_valid=true;
  // Real OWNER_REAP proves STOP/drain, then CLEAR resets the physical
  // counters before returning. The separate GP view sees those cleared values.
  state.displayed_sequence=state.accepted_sequence=state.pending_sequence=0;
  state.state=0;state.pending_slot=~std::uint32_t(0);
  state.hardware_status=FesDe25ScanoutStatusDrained|(ready?FesDe25ScanoutStatusDisplayReady:0);
  *done=true;allocated=false;return {};
 }
 Error Idle(bool* idle) override {
  ++idles;
  if(!allocated&&!grant_open&&peer_waits){--peer_waits;*idle=false;return {};}
  *idle=!allocated&&!grant_open&&!peers;return {};
 }
 Error Duplicate(int fd,int* out) override {assert(fd==100&&grant_open);++shares;++peers;*out=200;return {};}
 void Close(int fd) override {++closes;if(fd==100)grant_open=false;else {assert(fd==200&&peers);--peers;}}
 void WaitMs(std::uint32_t ms) override {
  clock.now+=ms;
  if(ready_waits&&!--ready_waits){ready=true;state.hardware_status|=FesDe25ScanoutStatusDisplayReady;}
 }
};
// Visibility remains the existing GP display contract. Only Operations::Publish
// below can expose a kernel allocation; the GP submit path must never run.
struct SessionControl final : MenuDisplay {
 Operations& operations;
 bool configured=false,enabled=false,quiesced=true,fail_quiesce=false,stale_retired_counter=false;
 unsigned enables=0,quiesces=0,submits=0,reads=0;
 std::function<void(MenuDisplayInfo*)> on_info;
 explicit SessionControl(Operations& o):operations(o) {}
 Error ReadInfo(std::uint64_t,MenuDisplayInfo* out) override {
  ++reads;
  *out={};out->geometry={FesDe25ScanoutFrameWidth,FesDe25ScanoutFrameHeight,FesDe25ScanoutFrameStride,FesDe25ScanoutFrameBytes,FesDe25ScanoutSlotBytes};
  out->configured=configured;out->enabled=enabled;out->quiesced=quiesced;
  out->pending=operations.state.state&8;
  out->displayed_sequence=operations.state.displayed_sequence;
  if(stale_retired_counter&&!operations.allocated)out->displayed_sequence=1;
  out->pixel_format=2;out->picture={312,90,656,540};
  if(on_info)on_info(out);
  return {};
 }
 Error Configure(std::uint64_t) override {assert(!enabled&&quiesced);configured=true;return {};}
 Error Enable(std::uint64_t) override {assert(configured);++enables;enabled=true;quiesced=false;return {};}
 Error Submit(std::uint8_t,std::uint32_t,std::uint64_t) override {++submits;assert(false);return {};}
 Error Quiesce(std::uint64_t d,const CoreDescriptor*,MenuDisplayInfo* out) override {
  assert(!operations.allocated&&!operations.grant_open&&!operations.peers);
  ++quiesces;
  if(fail_quiesce)return {ErrorCode::io_failed,"uncertain GP quiescence","menu"};
  enabled=false;quiesced=true;return ReadInfo(d,out);
 }
 // Independent pixel-control model behind the real GP display driver. Buffer
 // publication remains exclusively in Operations, including completion counters.
 std::pair<unsigned,std::uint16_t> Command(unsigned op,unsigned index,unsigned argument) {
  using namespace generated;
  if(op==FesApplicationOpcodeMenuConfigure) {
   if(index||argument!=FesApplicationMenuLayout)return {3,0};
   if(enabled||!quiesced)return {4,0};
   return {Configure(0).ok()?0u:4u,0};
  }
  if(op==FesApplicationOpcodeMenuControl) {
   if(index)return {2,0};
   if(argument==FesApplicationMenuControlEnable)return {Enable(0).ok()?0u:4u,0};
   if(argument==FesApplicationMenuControlQuiesce) {
    MenuDisplayInfo info;return {Quiesce(0,nullptr,&info).ok()?0u:4u,0};
   }
   return {3,0};
  }
  if(op==FesApplicationOpcodeMenuInfo) {
   if(argument)return {3,0};
   MenuDisplayInfo info;ReadInfo(0,&info);
   const std::uint16_t state=std::uint16_t((configured?1:0)|(enabled?2:0)|(info.pending?4:0)|(quiesced?8:0));
   const std::uint16_t words[]={1280,720,5120,16384,56,0,64,2,2,state,
    std::uint16_t(info.displayed_sequence),std::uint16_t(info.displayed_sequence>>16),0,0,312,90,656,540};
   return index<18?std::make_pair(0u,words[index]):std::make_pair(2u,std::uint16_t(0));
  }
  return {1,0}; // GP cannot publish a frame.
 }
 Error RunBlit(std::uint32_t,std::uint32_t,std::uint8_t,std::uint64_t) override {assert(false);return {};}
 Error ReadBlit(std::uint64_t,MenuBlitState*) override {assert(false);return {};}
};
} }
