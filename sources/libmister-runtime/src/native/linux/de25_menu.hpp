// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/menu_display.hpp"
#include "native/linux/menu_window.hpp"
#include <array>
#include <atomic>
#include <memory>
#include <mutex>

namespace mister { namespace native {
class Clock;
class De25WindowKernel;
// The kernel owner's window ABI 1 calls on /dev/fes-de25-scanout. Construction
// performs no device access. Off Linux the owner offers no window.
std::unique_ptr<De25WindowKernel> LinuxDe25WindowKernel();
// Portable observations of the kernel grant, without CPU/DMA addresses. The
// Linux operations translate the canonical kernel UAPI; tests inject operations.
struct De25MenuGrant {
 std::uint64_t generation=0;
 std::uint32_t version=0,allocation_bytes=0,slot_bytes=0,frame_bytes=0;
 std::uint32_t width=0,height=0,stride=0,slots=0,state=0,reserved=0;
 std::uint32_t accepted_sequence=0,displayed_sequence=0,displayed_slot=0;
 std::uint32_t pending_sequence=0,pending_slot=0,back_slot=0;
 std::uint32_t hardware_status=0,hardware_errors=0,underflows=0,outstanding=0;
 std::array<std::uint32_t,4> build_id{};
};
// Optional cached first-underflow observation. Separate from allocation ABI3;
// it contains no addresses and cannot authorize publication or recovery.
struct De25MenuDiagnostics {
 std::uint64_t generation=0;
 std::uint32_t version=0,reserved=0;
 std::array<std::uint32_t,4> build_id{};
 std::uint32_t flags=0,first_fault_state=0,first_fault_occupancy=0,first_fault_gaps=0;
};
// Scanout1.3 companion; read only on this still-owned retired grant FD.
struct De25MenuRetirement {
 std::uint64_t generation=0;
 std::uint32_t version=0,reserved=0;
 std::array<std::uint32_t,4> build_id{};
 std::uint32_t flags=0,allocation_bytes=0,slot_bytes=0,frame_bytes=0,width=0,height=0,stride=0,slots=0;
 std::uint32_t hardware_status=0,hardware_errors=0,underflows=0,outstanding=0;
 std::uint32_t accepted_sequence=0,displayed_sequence=0,current_sequence=0,slot_state=0;
};
class De25MenuOperations {
public:
 virtual ~De25MenuOperations() {}
 virtual Error OwnerAbi(std::uint32_t*)=0;
 virtual Error OwnerInfo(bool*,De25MenuGrant*) {
  return {ErrorCode::unsupported_interface,"owner allocation observation unavailable","recovery"};
 }
 // busy means the pages are in use for the moment and nothing was kept.
 virtual Error Allocate(int*)=0;
 virtual Error Info(int,De25MenuGrant*)=0;
 virtual Error Poll(int,De25MenuGrant*)=0;
 // A generation-bound cached read only: never sample MMIO after failed POLL.
 virtual Error Diagnostics(int,std::uint64_t,De25MenuDiagnostics*) {
  return {ErrorCode::unsupported_interface,"cached DE25 diagnostics unavailable","menu"};
 }
 virtual Error Retirement(int,std::uint64_t,De25MenuRetirement*) {
  return {ErrorCode::unsupported_interface,"authenticated retirement receipt unavailable","menu"};
 }
 // Asks the bound scanout for 50 or 60 Hz. unsupported_interface means the
 // kernel or the bitstream offers only 60 Hz, and nothing was written.
 virtual Error SetRefresh(int,std::uint64_t,std::uint32_t) {
  return {ErrorCode::unsupported_interface,"this core outputs 60 Hz only","menu"};
 }
 // unsupported_interface: this kernel or bitstream does not read the EDID.
 virtual Error Edid(int,std::uint64_t,DisplayEdid*) {
  return {ErrorCode::unsupported_interface,"this core does not read the display's EDID","menu"};
 }
 virtual Error Publish(int,std::uint64_t,std::uint32_t,std::uint32_t)=0;
 virtual Error RevokeGrant(int fd,bool* done) {
  (void)fd;
  if(done)*done=true;
  return {};
 }
 // Only the kernel's EAGAIN drain observation returns false without error.
 // Every call retains the same kernel allocation/epoch and performs no reset.
 virtual Error Reap(bool* done)=0;
 virtual Error Idle(bool* idle)=0;
 virtual Error Duplicate(int,int*)=0;
 virtual void Close(int)=0;
 virtual void WaitMs(std::uint32_t)=0;
};
// One context supplies both existing MENU interfaces for one kernel allocation.
// Construction performs no device access. A selected driver must Bind the
// expected immutable build after programming. This does not admit a profile,
// adopt an inherited configuration, or construct the production factory.
class LinuxDe25Menu final : public MenuMemory, public MenuDisplay {
public:
 explicit LinuxDe25Menu(Clock&,std::uint32_t revoke_ms=10000);
 LinuxDe25Menu(Clock&,De25MenuOperations&,std::uint32_t revoke_ms=10000);
 LinuxDe25Menu(Clock&,MenuDisplay&,std::uint32_t revoke_ms=10000);
 LinuxDe25Menu(Clock&,De25MenuOperations&,MenuDisplay&,std::uint32_t revoke_ms=10000);
 ~LinuxDe25Menu() override;
 Error CheckOwnerAbi(std::uint64_t deadline);
 Error Bind(const std::array<std::uint32_t,4>&,std::uint64_t deadline,
            MenuDisplay* session_control=nullptr);
 // A MiSTer port's session display is driven through its shell's own
 // registers, not the core's GP mailbox.
 void SetMisterShellEndpoint(MenuDisplay& display) {mister_shell_endpoint_=&display;}
 Error BindSession(const CoreDescriptor&,std::uint64_t deadline) override;
 Error Activate(bool clear,bool blitter) override;
 bool FrameMapping() const override {return true;}
 bool FreshSlotsOnActivate() const override {return true;}
 Error Revoke() override;
 Error StopExposure(std::uint64_t deadline) override;
 Error RetireInherited(const CoreDescriptor&,std::uint64_t) override;
 Error OwnerIdle(std::uint64_t,bool*) override;
 Error Share(int*) const override;
 Error Clean(std::uint8_t,const std::vector<MenuRect>&) const override;
 Error CleanBlit(std::uint32_t,std::uint32_t,const std::vector<MenuSpan>&) const override;
 Error ReadInfo(std::uint64_t,MenuDisplayInfo*) override;
 Error PollScanout(std::uint64_t,MenuDisplayInfo*) override;
 Error Configure(std::uint64_t) override;
 Error Enable(std::uint64_t) override;
 Error Submit(std::uint8_t,std::uint32_t,std::uint64_t) override;
 Error Quiesce(std::uint64_t,const CoreDescriptor* =nullptr,MenuDisplayInfo* =nullptr) override;
 Error SetPresenterSuppressed(bool,std::uint64_t) override;
 Error SetScanoutCrop(bool,std::uint64_t) override;
 // Remembers the output rate for every later allocation and applies it to the
 // live one. Each FPGA configuration starts at 60 Hz, so Bind applies it again.
 Error SetRefresh(std::uint32_t hz,std::uint64_t deadline);
 // What the bound scanout last read from the display.
 Error ReadEdid(DisplayEdid*);
 // The rate the bound scanout was last given; safe from any thread.
 std::uint32_t RefreshHz() const {return refresh_hz_.load();}
 Error RunBlit(std::uint32_t,std::uint32_t,std::uint8_t,std::uint64_t) override;
 Error ReadBlit(std::uint64_t,MenuBlitState*) override;
 bool CanRecoverTransientUnderflow() const;
private:
 Error AllocateGrant(std::uint64_t);
 Error BindLocked(const std::array<std::uint32_t,4>&,std::uint64_t,MenuDisplay*);
 Error ApplyRefresh(std::uint64_t);
 Error SessionInfo(std::uint64_t,MenuDisplayInfo*);
 Error Deadline(std::uint64_t) const;
 Error Fault(Error);
 bool IsRecoverableUnderflow(const De25MenuGrant&) const;
 Error Validate(const De25MenuGrant&) const;
 Error Refresh(std::uint64_t);
 Error ValidateRetirement(const De25MenuRetirement&) const;
 Error Publish(std::uint32_t,std::uint8_t,std::uint64_t);
 Error Complete(std::uint64_t);
 Error Retire(std::uint64_t);
 void Observation(MenuDisplayInfo*,bool retired=false) const;
 Clock& clock_;
 std::unique_ptr<De25MenuOperations> owned_;
 De25MenuOperations* operations_;
 std::uint32_t revoke_ms_;
 mutable std::mutex mutex_;
 int grant_=-1;
 std::uint32_t wanted_refresh_hz_=60;
 std::atomic<std::uint32_t> refresh_hz_{60};
 De25MenuGrant info_;
 std::array<std::uint32_t,4> expected_{};
 // Session GP control owns visibility; the kernel remains the sole publisher.
 MenuDisplay* session_endpoint_=nullptr;
 MenuDisplay* mister_shell_endpoint_=nullptr;
 MenuDisplay* session_control_=nullptr;
 bool session_quiesced_=false;
 std::uint32_t sequence_base_=0;
 std::uint32_t submitted_=0,completed_=0;
 std::uint8_t submitted_slot_=0,completed_slot_=0;
 bool activated_=false,bootstrapped_=false,exposure_possible_=false,reap_done_=false;
 bool faulted_=false,revoke_failed_=false,recoverable_underflow_=false;
 bool configuration_wait_=false,configuration_timeout_=false,configuration_retired_=false;
 Error revoke_error_;
};
} }
