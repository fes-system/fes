// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/hardware.hpp"
#include <memory>
#include <functional>
#include <string>
#include <vector>
#include <sys/types.h>

namespace mister { namespace native {
// The permanent base tree owns DMA and suppliers. Only explicit scanout
// selection adds the marker consumed by that owner's POST_APPLY notifier.
// Static startup formats do not select a programming profile or admit a
// package. The base creates an empty child region; its separate initial
// persona carries the partial image. A new choice requires a new base load.
// A window machine's allocated profile also carries the window child, the
// owner's sign that the bitstream has the fes.fabric.de25-hps-window block.
enum class De25OverlayProfile {
    firmware_only, allocated_scanout, allocated_scanout_window,
    static_expansion_base, static_expansion_persona, persistent_hdmi_pr_base
};
std::vector<unsigned char> De25ProgrammingOverlay(
    De25OverlayProfile = De25OverlayProfile::firmware_only);
using De25RecoveryGuard = std::function<Error(const CoreDescriptor&,std::uint64_t)>;
class Mmio;

#if defined(MISTER_RUNTIME_TESTING)
class LinuxMmioTestOperations;
struct De25FpgaTestPaths {
    std::string config, firmware, state, search, lease, record, notes, default_firmware;
    std::vector<std::string> package_roots;
};
class De25FpgaTestOperations {
public:
    virtual ~De25FpgaTestOperations() = default;
    virtual int Create(int overlays_fd, const char* name) = 0;
    virtual ssize_t Write(int dtbo_fd, const unsigned char*, std::size_t) = 0;
    virtual int Remove(int overlays_fd, const char* name) = 0;
    virtual int Close(int dtbo_fd) = 0;
    virtual ssize_t WriteSearch(int fd, const char*, std::size_t) = 0;
    virtual LinuxMmioTestOperations* StartupRegisters() { return nullptr; }
    // Logical-clock filesystem fixtures complete synchronously. Real-clock
    // blocked-I/O tests opt into the production worker; their operations must
    // outlive outstanding callbacks, including after manager destruction.
    virtual bool ThreadedSubmission() const { return false; }
};
#endif

// The caller owns the serialized physical lifecycle and holds the existing
// /run/fes-de25-computer.lock. A duplicate retains that same open-file lease.
// Destruction never removes a running/uncertain kernel configuration.
class LinuxDe25FpgaManager final : public FpgaManager {
public:
    // Normal runtime owns the same maintenance flock used by native clients.
    explicit LinuxDe25FpgaManager(Clock&);
    // Production-only lost-process retirement, using the same admitted roots
    // and permanent-owner allocation adapter as normal programming.
    LinuxDe25FpgaManager(Clock&,MenuMemory&,std::vector<std::string> package_roots,
                        De25RecoveryGuard);
    LinuxDe25FpgaManager(Clock&, int lease_fd);
#if defined(MISTER_RUNTIME_TESTING)
    LinuxDe25FpgaManager(Clock&, int lease_fd, const De25FpgaTestPaths&,
                        De25FpgaTestOperations&,MenuMemory* recovery_memory=nullptr,
                        De25RecoveryGuard = {});
#endif
    ~LinuxDe25FpgaManager() override;
    NativeResult Program(const Artifact&, ProgrammingProfile, std::uint64_t) override;
    NativeResult ProgramWindowMachine(const Artifact&, ProgrammingProfile, std::uint64_t) override;
    bool SupportsStaticComposition() const override;
    NativeResult ProgramStatic(const Artifact&, const Artifact&,
                               const CoreStaticComposition&, std::uint64_t) override;
    // Cold startup only: caller holds execution. The programmer owns a fresh,
    // guarded PR mapping only after the full base has been applied, and closes
    // it before returning. Normal dispatch is default-off and additionally requires
    // the matched cold-start kernel contract.
    NativeResult ProgramStatic(const Artifact& base, const Artifact& persona,
                               const De25StaticSelection&,
                               std::uint64_t absolute_deadline_ms);
#if defined(MISTER_RUNTIME_TESTING)
    // Protocol/configfs model injection, absent from production archives.
    NativeResult ProgramStatic(const Artifact& base, const Artifact& persona,
                               const De25StaticSelection&, Mmio& startup_registers,
                               std::uint64_t absolute_deadline_ms);
    NativeResult ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
                                    const De25StaticSelection&, Mmio& startup_registers,
                                    std::uint64_t absolute_deadline_ms);
    NativeResult ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
                                    const De25StaticSelection&,
                                    const std::function<Error()>& before_resume,
                                    Mmio& startup_registers,
                                    std::uint64_t absolute_deadline_ms);
    NativeResult FreezeTwoTierSlot(Mmio& startup_registers, std::uint64_t absolute_deadline_ms);
#endif
    // Two-tier runtime path: keeps persistent HDMI+PR shell resident across PR
    // slot hot-swaps, while allowing ReleaseConfiguration/Program to tear down
    // cleanly for full-FPGA exceptions (e.g. Dreamcast).
    bool SupportsPersistentHdmiPrShell() const override;
    NativeResult ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
                                    const De25StaticSelection&,
                                    std::uint64_t absolute_deadline_ms);
    NativeResult ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
                                    const De25StaticSelection&,
                                    const std::function<Error()>& before_resume,
                                    std::uint64_t absolute_deadline_ms) override;
    NativeResult FreezeTwoTierSlot(std::uint64_t absolute_deadline_ms) override;
    De25TwoTierStatus TwoTierStatus() const override;
    NativeResult ReleaseConfiguration(std::uint64_t) override;
    Error ReleaseHpsDdrPorts(std::uint64_t) override;
    bool BootHpsDdrLayout() override { return false; }
    bool Poisoned() const;
    // Read-only board/kernel/lease preflight, before normal factory admission.
    Error CheckPlatform(std::uint64_t);
private:
    class Impl;
    std::unique_ptr<Impl> impl_;
};
} }
