// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/linux/de25_fpga_manager.hpp"
#include "native/artifacts.hpp"
#include "native/sha256.hpp"
#include "native/core_package.hpp"
#include "native/de25_core_contract.hpp"
#include "native/de25_pr_control.hpp"
#include "native/generated/fes_de25_pr_control.hpp"
#include "native/linux/de25_pr_mmio.hpp"
#include "native/linux/menu_window.hpp"
#include "daemon/json.hpp"
#include <algorithm>
#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <cstring>
#include <dirent.h>
#include <fcntl.h>
#include <mutex>
#include <sys/file.h>
#include <sys/mount.h>
#include <sys/stat.h>
#if defined(__linux__)
#include <sys/statfs.h>
#endif
#include <sys/utsname.h>
#include <system_error>
#include <thread>
#include <unistd.h>

namespace mister { namespace native {
namespace {
// Images that own an allocated scanout: the menu, the Dreamcast, a standard
// computer and a MiSTer core behind fes.mister-shell.
bool AllocatedScanout(ProgrammingProfile profile) {
    return profile == ProgrammingProfile::de25_linux_menu_v1 || profile == ProgrammingProfile::de25_linux_dreamcast_v1 ||
           profile == ProgrammingProfile::de25_linux_computer_v1 || profile == ProgrammingProfile::de25_mister_shell_v1 ||
           profile == ProgrammingProfile::de25_core_v2;
}
constexpr const char* kOverlay = "fes-runtime";
constexpr const char* kFirmware = "fes-runtime-core.rbf";
constexpr const char* kPersonaOverlay = "fes-runtime-persona";
constexpr const char* kPersonaFirmware = "fes-runtime-persona.rbf";
constexpr const char* kStaticContract = "de25-cold-persona-retained-v1";
constexpr const char* kPersistentShellContract = "de25-hdmi-pr-shell-v1";
constexpr std::uint64_t kMaximum = 32u * 1024u * 1024u;
struct Fd {
    int n;
    explicit Fd(int value = -1): n(value) {}
    ~Fd() { if (n >= 0) close(n); }
    Fd(const Fd&) = delete;
    Fd& operator=(const Fd&) = delete;
};
Error Failure(const std::string& what) { return {ErrorCode::program_failed, what, "program"}; }
Error SystemError(const char* what) { return Failure(std::string(what) + ": " + std::strerror(errno)); }
// A kernel release callback can outlive the caller's deadline. Its descriptor,
// bytes and duplicate physical lease belong to this work item, not Impl: the
// expired caller may destroy Impl while close remains blocked. The worker
// never resets hardware, removes files or publishes a core.
struct ConfigurationSubmission {
    Fd lease;
    int lease_errno;
    const std::vector<unsigned char> bytes;
    int descriptor;
    std::function<ssize_t(int,const unsigned char*,std::size_t)> write;
    std::function<int(int)> close;
    std::mutex mutex;
    std::condition_variable changed;
    bool released = false, cancelled = false, done = false, expired = false;
    ssize_t written = -1;
    int closed = -1;
    ConfigurationSubmission(int physical_lease, int fd,
                            const std::vector<unsigned char>& blob)
        : lease(fcntl(physical_lease, F_DUPFD_CLOEXEC, 0)),
          lease_errno(lease.n < 0 ? errno : 0), bytes(blob), descriptor(fd) {}
};
class StartupMmio final : public Mmio {
public:
    StartupMmio(Mmio& registers, std::function<Error()> check)
        : registers_(registers), check_(std::move(check)) {}
    Error Read32(std::uint32_t offset, std::uint32_t* value) override {
        if (failure_.ok()) failure_ = check_();
        if (failure_.ok()) failure_ = registers_.Read32(offset, value);
        return failure_;
    }
    Error Write32(std::uint32_t offset, std::uint32_t value) override {
        if (failure_.ok()) failure_ = check_();
        if (failure_.ok()) failure_ = registers_.Write32(offset, value);
        return failure_;
    }
private:
    Mmio& registers_;
    std::function<Error()> check_;
    Error failure_;
};
void Word(std::vector<unsigned char>& v, std::uint32_t x) {
    for (int shift = 24; shift >= 0; shift -= 8) v.push_back((x >> shift) & 255);
}
void Pad(std::vector<unsigned char>& v) { while (v.size() & 3) v.push_back(0); }
void Node(std::vector<unsigned char>& v, const char* name) {
    Word(v, 1); v.insert(v.end(), name, name + std::strlen(name) + 1); Pad(v);
}
void Property(std::vector<unsigned char>& v, std::uint32_t name, const char* data) {
    Word(v, 3); Word(v, std::strlen(data) + 1); Word(v, name);
    v.insert(v.end(), data, data + std::strlen(data) + 1); Pad(v);
}
bool Read(int fd, std::vector<unsigned char>* out, std::size_t maximum) {
    if (fd < 0) return false;
    out->clear(); unsigned char buf[256];
    for (;;) {
        const ssize_t n = read(fd, buf, sizeof(buf));
        if (n < 0 && errno == EINTR) continue;
        if (n < 0 || out->size() + n > maximum) return false;
        if (!n) return true;
        out->insert(out->end(), buf, buf + n);
    }
}
bool Text(const std::string& path, std::string* value) {
    Fd fd(open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
    std::vector<unsigned char> bytes;
    if (!Read(fd.n, &bytes, 256)) return false;
    value->assign(bytes.begin(), bytes.end());
    while (!value->empty() && (value->back() == '\n' || value->back() == '\0')) value->pop_back();
    return true;
}
bool Exact(const std::string& path, const std::string& expected) {
    std::string actual; return Text(path, &actual) && actual == expected;
}
bool SearchExact(const std::string& path, const std::string& expected) {
    Fd fd(open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
    std::vector<unsigned char> bytes;
    if (!Read(fd.n, &bytes, 257)) return false;
    const std::string actual(bytes.begin(), bytes.end());
    // sysfs appends one newline when displaying the string parameter. Do not
    // strip a newline stored in the value itself: that is a different path.
    return actual == expected || actual == expected + "\n";
}
bool DirectoryIsExclusive(int fd, bool* owned, bool persona = false) {
    Fd copy(fcntl(fd, F_DUPFD_CLOEXEC, 0));
    if (copy.n < 0) return false;
    DIR* dir = fdopendir(copy.n);
    if (!dir) return false;
    // fdopendir owns this descriptor now.
    copy.n = -1; *owned = false; bool valid = true;
    errno = 0;
    while (auto* entry = readdir(dir)) {
        const std::string name = entry->d_name;
        if (name == "." || name == "..") continue;
        if (persona && name == kPersonaOverlay) continue;
        if (name != kOverlay) { valid = false; break; }
        *owned = true;
    }
    if (errno) valid = false;
    closedir(dir); return valid;
}
}

std::vector<unsigned char> De25ProgrammingOverlay(De25OverlayProfile profile) {
    if (profile != De25OverlayProfile::firmware_only &&
        profile != De25OverlayProfile::allocated_scanout &&
        profile != De25OverlayProfile::allocated_scanout_window &&
        profile != De25OverlayProfile::static_expansion_base &&
        profile != De25OverlayProfile::static_expansion_persona &&
        profile != De25OverlayProfile::persistent_hdmi_pr_base) return {};
    // FDT v17, one fragment targeting the vendor's existing SDM-managed region.
    const char names[] = "target-path\0firmware-name\0config-complete-timeout-us\0";
    const char compatible[] = "compatible";
    const char partial[] = "partial-fpga-config";
    const bool window = profile == De25OverlayProfile::allocated_scanout_window;
    const bool scanout = profile == De25OverlayProfile::allocated_scanout || window;
    const bool static_base = profile == De25OverlayProfile::static_expansion_base;
    const bool persistent_base = profile == De25OverlayProfile::persistent_hdmi_pr_base;
    const bool base = static_base || persistent_base;
    const bool persona = profile == De25OverlayProfile::static_expansion_persona;
    std::vector<unsigned char> tree;
    Node(tree, ""); Node(tree, "fragment@0");
    Property(tree, 0, persona ? "/fpga-region/fes-expansion" : "/fpga-region");
    Node(tree, "__overlay__");
    Property(tree, 12, persona ? "fes-runtime-persona.rbf" : kFirmware);
    Word(tree, 3); Word(tree, 4); Word(tree, 26); Word(tree, 30000000);
    if (persona) {
        Word(tree, 3); Word(tree, 0); Word(tree, sizeof(names) - 1);
    }
    if (scanout || base) {
        Node(tree, "scanout");
        const char* compat = "fes,de25-linux-dma-scanout";
        if (static_base) compat = "fes,de25-linux-static-expansion";
        else if (persistent_base) compat = "fes,de25-linux-hdmi-pr-shell";
        Property(tree, sizeof(names) - 1, compat);
        Word(tree, 2);
    }
    if (window) {
        Node(tree, "window");
        Property(tree, sizeof(names) - 1, "fes,de25-linux-dma-window");
        Word(tree, 2);
    }
    if (base) {
        Node(tree, "fes-expansion");
        Property(tree, sizeof(names) - 1, "fpga-region");
        Word(tree, 2);
    }
    Word(tree, 2); Word(tree, 2); Word(tree, 2); Word(tree, 9);
    std::vector<unsigned char> blob;
    const std::uint32_t strings = sizeof(names) - 1 +
        ((scanout || base) ? sizeof(compatible) : 0) + (persona ? sizeof(partial) : 0), start = 56;
    for (auto x : {0xd00dfeedu, start + std::uint32_t(tree.size()) + strings,
                   start, start + std::uint32_t(tree.size()), 40u, 17u, 16u, 0u,
                   strings, std::uint32_t(tree.size())}) Word(blob, x);
    blob.resize(start, 0); // Empty 64-bit reservation map.
    blob.insert(blob.end(), tree.begin(), tree.end());
    blob.insert(blob.end(), names, names + sizeof(names) - 1);
    if (scanout || base) blob.insert(blob.end(), compatible, compatible + sizeof(compatible));
    if (persona) blob.insert(blob.end(), partial, partial + sizeof(partial));
    return blob;
}

class LinuxDe25FpgaManager::Impl {
public:
    Clock& clock;
    std::vector<unsigned char> configured_overlay;
    std::array<std::uint8_t, 32> programmed_digest{};
    std::uint64_t programmed_size = 0;
    std::array<std::uint8_t, 32> persona_digest{};
    std::uint64_t persona_size = 0;
    bool persona_known = false, static_capable = false;
    bool persistent_shell_capable = false, persistent_shell_active = false, active_slot_frozen = false;
    std::string active_base_sha256, active_control_build_id;
    std::uint32_t active_persona_id = 0;
    std::uint64_t hot_swap_count = 0;
    Fd lease;
    Error lease_error;
    bool poisoned = false, configuration_known = false, kernel_known = false, search_owned = false;
    MenuMemory* recovery_memory = nullptr;
    De25RecoveryGuard recovery_guard;
    std::vector<std::string> package_roots;
    bool recovery_attempted = false;
    mutable std::mutex mutex;
    std::string config = "/sys/kernel/config", firmware = "/run/fes-de25-firmware";
    std::string default_firmware = "/lib/firmware";
    std::string state = "/sys/class/fpga_manager/fpga0/state";
    std::string search = "/sys/module/firmware_class/parameters/path";
    std::string record = "/usr/share/fes/kernel-modules.json", notes = "/sys/kernel/notes";
    std::string lease_path = "/run/fes-de25-computer.lock";
#if defined(MISTER_RUNTIME_TESTING)
    De25FpgaTestOperations* test = nullptr;
#endif
    Impl(Clock& c, int fd): clock(c), lease(fcntl(fd, F_DUPFD_CLOEXEC, 0)) {}
    explicit Impl(Clock& c): clock(c) {
        lease.n = open(lease_path.c_str(), O_RDWR | O_CREAT | O_CLOEXEC | O_NOFOLLOW, 0600);
        struct stat info{};
        if (lease.n < 0 || fstat(lease.n, &info) || !S_ISREG(info.st_mode) ||
            info.st_uid || (info.st_mode & 07777) != 0600)
            lease_error = Failure("DE25 maintenance lease is unavailable or has different permissions");
        else if (flock(lease.n, LOCK_EX | LOCK_NB))
            lease_error = {ErrorCode::busy, "DE25 is held by another maintenance or runtime owner", "platform"};
    }
    bool Testing() const {
#if defined(MISTER_RUNTIME_TESTING)
        return test != nullptr;
#else
        return false;
#endif
    }
    Error Check(std::uint64_t deadline) {
        if (!lease_error.ok()) return lease_error;
        if (poisoned) return Failure("DE25 programming context is uncertain; retained configuration requires external recovery");
        if (clock.NowMs() >= deadline) return Failure("DE25 programming deadline exceeded");
        if (lease.n < 0) return Failure("missing DE25 maintenance lease");
        struct stat fd{}, path{};
        if (fstat(lease.n, &fd) || lstat(lease_path.c_str(), &path) || !S_ISREG(fd.st_mode) ||
            fd.st_dev != path.st_dev || fd.st_ino != path.st_ino ||
            (fd.st_mode & 0777) != 0600 || fd.st_uid != geteuid())
            return Failure("DE25 maintenance lease identity/permissions differ");
        if (flock(lease.n, LOCK_EX | LOCK_NB)) return SystemError("DE25 maintenance lease busy");
        if (!Testing()) {
#if defined(__aarch64__) && defined(__linux__)
            struct utsname u{};
            if (geteuid() != 0 || uname(&u) || std::string(u.release) != "6.12.11-fes-de25-owner" ||
                !Exact("/etc/fes-board", "de25-nano") ||
                !Exact("/sys/firmware/devicetree/base/model", "SoCFPGA Agilex5 Terasic DE25-Nano"))
                return Failure("DE25 programming requires the identified FES owner kernel/board");
            struct stat owner{};
            if (lstat("/dev/fes-de25-scanout", &owner) || !S_ISCHR(owner.st_mode) ||
                owner.st_uid || owner.st_gid || (owner.st_mode & 0777) != 0600)
                return Failure("DE25 permanent owner unavailable");
#else
            return Failure("DE25 programming requires AArch64 Linux");
#endif
        }
        if (!kernel_known) {
            Fd meta(open(record.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
            struct stat st{};
            std::vector<unsigned char> data;
            if (meta.n < 0 || fstat(meta.n, &st) || !S_ISREG(st.st_mode) ||
                st.st_uid != geteuid() || (st.st_mode & 0022) || !Read(meta.n, &data, 8192))
                return Failure("kernel programming receipt unavailable or writable");
            daemon::json::Value value; std::string message;
            if (!daemon::json::ParseResponse(std::string(data.begin(), data.end()), &value, &message) ||
                value.type != daemon::json::Type::object) return Failure("invalid kernel programming receipt");
            auto field = [&](const std::string& name) {
                std::string result; unsigned count = 0;
                for (const auto& row : value.object) if (row.first == name) {
                    ++count;
                    if (row.second.type == daemon::json::Type::string) result = row.second.string_value;
                }
                return count == 1 ? result : std::string{};
            };
            const std::string expected = field("kernel_notes_sha256");
            if (field("classification") != "de25-owner-candidate" ||
                field("kernel") != "6.12.11-fes-de25-owner" ||
                field("programming_contract") != "de25-hps-first-retained-v1" || expected.size() != 64 ||
                expected.find_first_not_of("0123456789abcdef") != std::string::npos)
                return Failure("kernel receipt lacks retained-programming contract");
            Fd live(open(notes.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
            if (!Read(live.n, &data, 4096) || data.empty()) return Failure("running kernel identity unavailable");
            Sha256 hash; hash.Update(data.data(), data.size());
            if (Sha256Hex(hash.Final()) != expected) return Failure("running kernel differs from programming receipt");
            static_capable = field("static_expansion_contract") == kStaticContract;
            persistent_shell_capable = field("hdmi_pr_shell_contract") == kPersistentShellContract;
            kernel_known = true;
        }
        if (!SearchExact(search, search_owned ? firmware : "")) {
            // A killed writer can leave the system-wide override set after the
            // exact allocated overlay was applied but before it was cleared.
            // Admit that state only when the root-owned private staging path
            // and its retained DTBO still identify our recovery transaction.
            bool retained = false;
            if (!configuration_known && !search_owned && SearchExact(search, firmware)) {
                Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
                struct stat directory{};
                const uid_t owner = Testing() ? geteuid() : 0;
                Fd overlays(open((config + "/device-tree/overlays").c_str(),
                    O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
                bool exists = false;
                const auto blob = De25ProgrammingOverlay(De25OverlayProfile::allocated_scanout);
                if (fw.n >= 0 && !fstat(fw.n, &directory) && S_ISDIR(directory.st_mode) &&
                    directory.st_uid == owner && (directory.st_mode & 07777) == 0700 &&
                    overlays.n >= 0 && DirectoryIsExclusive(overlays.n, &exists) && exists &&
                    Exact(config + "/device-tree/overlays/" + kOverlay + "/status", "applied") &&
                    Exact(state, "operating")) {
                    Fd dir(openat(overlays.n, kOverlay, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
                    Fd dtbo(dir.n < 0 ? -1 : openat(dir.n, "dtbo", O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
                    std::vector<unsigned char> previous;
                    retained = Read(dtbo.n, &previous, blob.size()) && previous == blob;
                }
            }
            if (!retained)
                return Failure("firmware search override differs from this programming context");
        }
        // A lookup error in the private path must never select an old image
        // from the loader's remaining standard search locations.
        for (const auto& prefix : {"/updates/6.12.11-fes-de25-owner/", "/updates/", "/6.12.11-fes-de25-owner/", "/"}) {
            struct stat other{};
            if (!lstat((default_firmware + prefix + kFirmware).c_str(), &other) ||
                (errno != ENOENT && errno != ENOTDIR))
                return Failure("default firmware fallback is occupied or inaccessible");
        }
        return {};
    }
    Error SetSearch(const std::string& value) {
        Fd fd(open(search.c_str(), O_WRONLY | O_TRUNC | O_CLOEXEC | O_NOFOLLOW));
        if (fd.n < 0) return SystemError("open firmware search override");
        // The kernel string parameter retains a newline as part of the path.
        // A one-byte NUL clears it; a zero-byte sysfs write invokes no setter.
        const std::string line = value.empty() ? std::string(1, '\0') : value;
        ssize_t count;
#if defined(MISTER_RUNTIME_TESTING)
        if (test) count = test->WriteSearch(fd.n, line.data(), line.size());
        else
#endif
        count = write(fd.n, line.data(), line.size());
        const int closing = fd.n; fd.n = -1;
        const int closed = close(closing);
        if (count != ssize_t(line.size()) || closed || !SearchExact(search, value))
            return Failure("firmware search override write/verification failed");
        return {};
    }
    Error RestoreSearch() {
        if (!SearchExact(search, firmware)) return Failure("owned firmware search override changed");
        auto error = SetSearch("");
        if (error.ok()) search_owned = false;
        return error;
    }
    int Create(int fd, const char* name) {
#if defined(MISTER_RUNTIME_TESTING)
        if (test) return test->Create(fd, name);
#endif
        return mkdirat(fd, name, 0700);
    }
    int Remove(int fd, const char* name) {
#if defined(MISTER_RUNTIME_TESTING)
        if (test) return test->Remove(fd, name);
#endif
        return unlinkat(fd, name, AT_REMOVEDIR);
    }
    ssize_t Write(int fd, const std::vector<unsigned char>& data) {
#if defined(MISTER_RUNTIME_TESTING)
        if (test) return test->Write(fd, data.data(), data.size());
#endif
        return write(fd, data.data(), data.size());
    }
    int Close(int fd) {
#if defined(MISTER_RUNTIME_TESTING)
        if (test) return test->Close(fd);
#endif
        return close(fd);
    }
    NativeResult Submit(Fd& descriptor, const std::vector<unsigned char>& blob,
                        std::uint64_t deadline) {
#if defined(MISTER_RUNTIME_TESTING)
        if (test && !test->ThreadedSubmission()) {
            const ssize_t written = Write(descriptor.n, blob);
            const int fd = descriptor.n; descriptor.n = -1;
            const int closed = Close(fd);
            if (written != ssize_t(blob.size()) || closed)
                return {Failure("configuration write/close was unsuccessful or partial"), true};
            return {Check(deadline), true};
        }
#endif
        auto error = Check(deadline);
        if (!error.ok()) return {error, false};
        const auto now = clock.NowMs();
        if (now >= deadline) return {Failure("DE25 programming deadline exceeded"), false};
        const auto wall_now = std::chrono::steady_clock::now();
        const auto available = std::chrono::duration_cast<std::chrono::milliseconds>(
            std::chrono::steady_clock::time_point::max() - wall_now).count();
        // A valid far-future uint64 deadline must not wrap a signed chrono
        // duration into an already-expired wait.
        const auto remaining = std::min<std::uint64_t>(deadline - now,
            available > 0 ? std::uint64_t(available) : 0);
        const auto wall_deadline = wall_now + std::chrono::milliseconds(remaining);
        auto work = std::make_shared<ConfigurationSubmission>(lease.n, descriptor.n, blob);
        if (work->lease.n < 0)
            return {Failure(std::string("retain programming lease: ") +
                            std::strerror(work->lease_errno)), false};
        work->write = [](int fd, const unsigned char* data, std::size_t size) {
            return ::write(fd, data, size);
        };
        work->close = [](int fd) { return ::close(fd); };
#if defined(MISTER_RUNTIME_TESTING)
        if (test) {
            auto* operations = test;
            work->write = [operations](int fd, const unsigned char* data, std::size_t size) {
                return operations->Write(fd, data, size);
            };
            work->close = [operations](int fd) { return operations->Close(fd); };
        }
#endif
        std::thread worker;
        try {
            worker = std::thread([work, wall_deadline] {
                {
                    std::unique_lock<std::mutex> lock(work->mutex);
                    work->changed.wait(lock, [&work] { return work->released; });
                    if (work->cancelled) return;
                }
                const bool expired = std::chrono::steady_clock::now() >= wall_deadline;
                const auto written = expired ? ssize_t(-1) : work->write(work->descriptor,
                                                work->bytes.data(), work->bytes.size());
                // Close once, including after a partial/error write: SDM may
                // already have seen it. A timeout never retries this operation.
                // A worker not scheduled before its deadline drops the still
                // empty attribute without writing a configuration. Empty close
                // is the same non-submission cleanup as the caller's Fd guard.
                const int closed = expired ? ::close(work->descriptor) : work->close(work->descriptor);
                {
                    std::lock_guard<std::mutex> lock(work->mutex);
                    work->written = written; work->closed = closed;
                    work->expired = expired; work->done = true;
                }
                work->changed.notify_one();
            });
            worker.detach();
        } catch (const std::system_error& failure) {
            if (worker.joinable()) {
                {
                    std::lock_guard<std::mutex> lock(work->mutex);
                    work->cancelled = true; work->released = true;
                }
                work->changed.notify_one(); worker.join();
            }
            return {Failure(std::string("start configuration worker: ") + failure.what()), false};
        }
        error = Check(deadline);
        {
            std::lock_guard<std::mutex> lock(work->mutex);
            work->cancelled = !error.ok();
            if (error.ok()) descriptor.n = -1; // Transfer before any worker I/O.
            work->released = true;
        }
        work->changed.notify_one();
        if (!error.ok()) return {error, false};
        std::unique_lock<std::mutex> lock(work->mutex);
        while (!work->done) {
            const auto wait_now = std::chrono::steady_clock::now();
            if (wait_now >= wall_deadline)
                return {Failure("configuration worker exceeded deadline; programming is not retired"), true};
            // Some target libstdc++ versions convert steady waits through
            // CLOCK_REALTIME. A far-future deadline can overflow that conversion
            // and spin while holding this mutex, starving the worker. Short
            // waits preserve the original bound without overflowing either clock.
            work->changed.wait_until(lock, std::min(wall_deadline,
                wait_now + std::chrono::seconds(1)));
        }
        if (work->expired)
            return {Failure("configuration worker deadline expired before submission"), true};
        if (work->written != ssize_t(blob.size()) || work->closed)
            return {Failure("configuration write/close was unsuccessful or partial"), true};
        return {Check(deadline), true};
    }
    NativeResult Recover(int overlays, std::uint64_t deadline) {
        if (!recovery_memory || recovery_attempted)
            return {Failure("configuration belongs to an earlier context; external recovery required"), false};
        recovery_attempted = true;
        const bool restore_search_override = SearchExact(search, firmware);
        const auto blob = De25ProgrammingOverlay(De25OverlayProfile::allocated_scanout);
        const auto window_blob = De25ProgrammingOverlay(De25OverlayProfile::allocated_scanout_window);
        Fd dir(openat(overlays, kOverlay, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd dtbo(dir.n < 0 ? -1 : openat(dir.n, "dtbo", O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
        std::vector<unsigned char> previous;
        // A lost window machine is refused, with nothing touched. Its disk is
        // in HPS DDR behind a window whose ports may still run: the owner's
        // REAP answers EAGAIN until they drain, a replacement without
        // holding the machine first is what hangs the next boot (#2245), and
        // the guest's unsaved writes are lost. A reboot with the machine
        // stopped, or a power cycle, retires it.
        const bool read = Read(dtbo.n, &previous, std::max(blob.size(), window_blob.size()));
        if (read && previous == window_blob)
            return {Failure("a lost HPS-window machine cannot be replaced in place: its window may still be mastering memory and its disk is unsaved; power cycle the kit"), false};
        if (!read || previous != blob ||
            !Exact(config + "/device-tree/overlays/" + kOverlay + "/status", "applied") ||
            !Exact(state, "operating"))
            return {Failure("retained configuration is not the exact applied allocated profile"), false};
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{}, payload{};
        if (fw.n < 0 || fstat(fw.n, &directory) || directory.st_uid != geteuid() ||
            (directory.st_mode & 07777) != 0700 ||
            fstatat(fw.n, kFirmware, &payload, AT_SYMLINK_NOFOLLOW) ||
            !S_ISREG(payload.st_mode) || payload.st_uid != geteuid() ||
            (payload.st_mode & 07777) != 0444 || payload.st_nlink != 1 ||
            payload.st_size <= 0 || std::uint64_t(payload.st_size) > kMaximum)
            return {Failure("retained firmware identity or permissions differ"), false};
        PosixArtifactOpener opener; Artifact staged; std::string digest;
        Error error = opener.OpenRelative(fw.n, firmware, kFirmware, kMaximum, &staged);
        if (error.ok()) error = HashOpenedArtifact(staged, &digest);
        if (error.ok()) error = Check(deadline);
        if (!error.ok()) return {error, false};
        OpenedCorePackage selected;
        bool found = false;
        // Reuse package admission and the already selected trusted roots. No
        // restart journal can substitute for the outgoing payload's bytes.
        for (const auto& root : package_roots) {
            Fd parent(open(root.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
            if (parent.n < 0) continue;
            DIR* entries = fdopendir(parent.n);
            if (!entries) continue;
            parent.n = -1;
            while (auto* entry = readdir(entries)) {
                error = Check(deadline); if (!error.ok()) break;
                const std::string publication = entry->d_name;
                // Factory packages use the bare ID. The normal agent stages
                // ID-<32 lowercase hex characters>; the suffix is not identity.
                if (publication.size() != 64 &&
                    (publication.size() != 97 || publication[64] != '-' ||
                     publication.find_first_not_of("0123456789abcdef", 65) != std::string::npos)) continue;
                const std::string id = publication.substr(0, 64);
                if (id.size() != 64 || id.find_first_not_of("0123456789abcdef") != std::string::npos) continue;
                OpenedCorePackage candidate;
                error = OpenCorePackage(package_roots, root + "/" + publication, id, &candidate);
                if (!error.ok() || candidate.payload.size() != staged.size() ||
                    candidate.descriptor.payload.sha256 != digest) continue;
                error = CheckCoreCompatibility(candidate.descriptor, NativePlatform::de25_nano);
                if (error.ok()) error = candidate.descriptor.target.programming_profile == "de25-linux-menu-v1" ?
                    CheckDe25MenuContract(candidate.descriptor) :
                    candidate.descriptor.target.programming_profile == "de25-mister-shell-v1" ?
                    CheckDe25MisterShellContract(candidate.descriptor) :
                    candidate.descriptor.target.programming_profile == "de25-core-v2" ?
                    CheckDe25CoreV2Contract(candidate.descriptor) : CheckDe25StandardComputerContract(candidate.descriptor);
                if (!error.ok()) continue;
                selected = std::move(candidate); found = true; break;
            }
            closedir(entries);
            if (found || clock.NowMs() >= deadline) break;
        }
        if (!found) return {Failure("retained firmware has no matching admitted allocated package"), false};
        error = Check(deadline); if (!error.ok()) return {error, false};
        if (selected.descriptor.target.programming_profile == "de25-linux-computer-v1") {
            if (!recovery_guard)
                return {Failure("retained computer requires its live SAVE guard before retirement"), false};
            error = recovery_guard(selected.descriptor, deadline);
            if (error.ok()) error = Check(deadline);
            if (!error.ok()) { poisoned = true; return {error, true}; }
        }
        // This is abandonment of a lost process, never session adoption. The
        // kernel must prove STOP/drain/CLEAR and the last peer's release.
        error = recovery_memory->RetireInherited(selected.descriptor, deadline);
        if (error.ok()) error = Check(deadline);
        if (error.ok()) error = RecheckCorePackage(selected);
        if (!error.ok()) { poisoned = true; return {error, true}; }
        configured_overlay = blob;
        programmed_size = staged.size();
        auto digit = [](char c) { return c <= '9' ? c - '0' : c - 'a' + 10; };
        for (std::size_t i = 0; i < programmed_digest.size(); ++i)
            programmed_digest[i] = std::uint8_t((digit(digest[2*i]) << 4) | digit(digest[2*i+1]));
        configuration_known = true;
        // RetireInherited has proved the owner drained and idle, so it is now
        // safe to restore the interrupted process's temporary global override.
        if (restore_search_override) {
            search_owned = true;
            error = RestoreSearch();
            if (!error.ok()) { poisoned = true; return {error, true}; }
        } else if (!SearchExact(search, "")) {
            poisoned = true;
            return {Failure("firmware search override changed during recovery"), true};
        }
        const auto released = ReleaseConfiguration(deadline);
        if (!released.error.ok()) {
            if (released.mutation_attempted || released.error.code != ErrorCode::busy) poisoned = true;
            return {released.error, true};
        }
        return {{}, true};
    }
    Error EnsureConfigfs() {
        if (Testing()) return {};
#if defined(__linux__)
        struct statfs fs{};
        if (statfs(config.c_str(), &fs)) return SystemError("stat configfs");
        if (fs.f_type != 0x62656570 &&
            mount("configfs", config.c_str(), "configfs", MS_NODEV | MS_NOSUID | MS_NOEXEC, nullptr))
            return SystemError("mount configfs");
        return {};
#else
        return Failure("configfs programming requires Linux");
#endif
    }
    Error ValidateArtifact(const Artifact& artifact) {
        struct stat source{};
        if (artifact.fd() < 0 || fstat(artifact.fd(), &source) || !S_ISREG(source.st_mode) ||
            artifact.size() == 0 || artifact.size() > kMaximum ||
            std::uint64_t(source.st_size) != artifact.size()) return Failure("invalid retained DE25 RBF");
        return {};
    }
    Error CopyFirmware(int directory, const char* name, const Artifact& artifact,
                       std::uint64_t deadline, const std::string& expected,
                       std::array<std::uint8_t,32>* digest, bool* copied) {
        Fd output(openat(directory, name, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600));
        if (output.n < 0) return SystemError("create exclusive firmware");
        *copied = true; unsigned char buffer[65536]; std::uint64_t offset = 0;
        Sha256 hash;
        while (offset < artifact.size()) {
            auto error = Check(deadline); if (!error.ok()) return error;
            const auto count = std::min<std::uint64_t>(sizeof(buffer), artifact.size() - offset);
            const ssize_t n = pread(artifact.fd(), buffer, count, offset);
            if (n < 0 && errno == EINTR) continue;
            if (n <= 0) return Failure("retained firmware read failed");
            hash.Update(buffer, n);
            ssize_t done = 0;
            while (done < n) {
                error = Check(deadline); if (!error.ok()) return error;
                const ssize_t written = write(output.n, buffer + done, n - done);
                if (written < 0 && errno == EINTR) continue;
                if (written <= 0) return Failure("firmware staging write failed");
                done += written;
            }
            offset += n;
        }
        *digest = hash.Final();
        if (!expected.empty() && Sha256Hex(*digest) != expected)
            return Failure("firmware copy differs from selected payload");
        if (fchmod(output.n, 0444) || fsync(output.n)) return SystemError("sync firmware copy");
        const int fd = output.n; output.n = -1;
        // The kernel must never open a staged image while a writer remains.
        if (close(fd)) return SystemError("close firmware copy");
        return Check(deadline);
    }
    Error VerifyPayload(int fw, const char* name, std::uint64_t size,
                        const std::array<std::uint8_t,32>& expected, std::uint64_t deadline) {
        struct stat staged{}, opened{};
        if (fstatat(fw, name, &staged, AT_SYMLINK_NOFOLLOW) || !S_ISREG(staged.st_mode) ||
            staged.st_uid != geteuid() || (staged.st_mode & 07777) != 0444 ||
            staged.st_nlink != 1 || std::uint64_t(staged.st_size) != size)
            return Failure("owned firmware identity or permissions differ");
        Fd payload(openat(fw, name, O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
        if (payload.n < 0 || fstat(payload.n, &opened) || opened.st_dev != staged.st_dev ||
            opened.st_ino != staged.st_ino || opened.st_size != staged.st_size)
            return Failure("owned firmware changed while opening");
        Sha256 digest; unsigned char buffer[65536]; std::uint64_t offset = 0;
        while (offset < size) {
            auto error = Check(deadline); if (!error.ok()) return error;
            const auto count = std::min<std::uint64_t>(sizeof(buffer), size - offset);
            const ssize_t n = pread(payload.n, buffer, count, offset);
            if (n < 0 && errno == EINTR) continue;
            if (n <= 0) return Failure("owned firmware read failed");
            digest.Update(buffer, n); offset += n;
        }
        if (digest.Final() != expected) return Failure("owned firmware bytes differ");
        return {};
    }
    Error VerifyOverlay(int overlays, const char* name,
                        const std::vector<unsigned char>& blob, std::uint64_t deadline) {
        auto error = Check(deadline);
        if (!error.ok()) return error;
        Fd dir(openat(overlays, name, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd dtbo(dir.n < 0 ? -1 : openat(dir.n, "dtbo", O_RDONLY | O_CLOEXEC | O_NOFOLLOW));
        std::vector<unsigned char> previous;
        if (!Read(dtbo.n, &previous, blob.size()) || previous != blob ||
            !Exact(config + "/device-tree/overlays/" + name + "/status", "applied") ||
            !Exact(state, "operating"))
            return Failure("owned configuration is not verified/applied; retained for recovery");
        return Check(deadline);
    }
    Error VerifyOwned(int overlays, int fw, const char* name, const char* payload,
                      const std::vector<unsigned char>& blob, std::uint64_t size,
                      const std::array<std::uint8_t,32>& digest, std::uint64_t deadline) {
        const auto error = VerifyOverlay(overlays, name, blob, deadline);
        if (!error.ok()) return error;
        return VerifyPayload(fw, payload, size, digest, deadline);
    }
    Error PersonaFallbacks() {
        for (const auto& prefix : {"/updates/6.12.11-fes-de25-owner/", "/updates/", "/6.12.11-fes-de25-owner/", "/"}) {
            struct stat other{};
            if (!lstat((default_firmware + prefix + kPersonaFirmware).c_str(), &other) ||
                (errno != ENOENT && errno != ENOTDIR))
                return Failure("default persona firmware fallback is occupied or inaccessible");
        }
        return {};
    }
    Error ApplyChildPersonaOverlay(int overlays, std::uint64_t deadline) {
        auto error = SetSearch(firmware);
        // SetSearch may have changed the parameter even on a short/error write.
        if (!error.ok()) return error;
        search_owned = true;
        if (Create(overlays, kPersonaOverlay)) return SystemError("create initial persona configuration");
        Fd dir(openat(overlays, kPersonaOverlay, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd dtbo(dir.n < 0 ? -1 : openat(dir.n, "dtbo", O_WRONLY | O_CLOEXEC | O_NOFOLLOW));
        if (dtbo.n < 0) return SystemError("open initial persona configuration attribute");
        error = Check(deadline); if (!error.ok()) return error;
        const auto blob = De25ProgrammingOverlay(De25OverlayProfile::static_expansion_persona);
        const auto submitted = Submit(dtbo, blob, deadline);
        if (!submitted.error.ok()) return submitted.error;
        if (!Exact(config + "/device-tree/overlays/" + kPersonaOverlay + "/status", "applied") ||
            !Exact(state, "operating")) return Failure("initial persona completion/status is uncertain");
        persona_known = true;
        return RestoreSearch();
    }
    Error ApplyInitialPersona(std::uint64_t deadline) {
        auto error = Check(deadline); if (!error.ok()) return error;
        const bool allowed_base =
            configured_overlay == De25ProgrammingOverlay(De25OverlayProfile::static_expansion_base) ||
            configured_overlay == De25ProgrammingOverlay(De25OverlayProfile::persistent_hdmi_pr_base);
        if (!configuration_known || persona_known || !allowed_base)
            return Failure("initial persona requires this context's fresh static base");
        Fd overlays(open((config + "/device-tree/overlays").c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{}; bool exists = false;
        if (overlays.n < 0 || !DirectoryIsExclusive(overlays.n, &exists) || !exists ||
            fw.n < 0 || fstat(fw.n, &directory) || directory.st_uid != geteuid() ||
            (directory.st_mode & 07777) != 0700)
            return Failure("initial persona configuration or staging ownership differs");
        error = VerifyOwned(overlays.n, fw.n, kOverlay, kFirmware, configured_overlay,
                            programmed_size, programmed_digest, deadline);
        if (error.ok()) error = VerifyPayload(fw.n, kPersonaFirmware, persona_size, persona_digest, deadline);
        if (error.ok()) error = PersonaFallbacks();
        if (!error.ok()) return error;
        return ApplyChildPersonaOverlay(overlays.n, deadline);
    }
    Error HotSwapPersona(const Artifact& persona, const std::string& expected_sha256, std::uint64_t deadline) {
        auto error = Check(deadline); if (!error.ok()) return error;
        if (!configuration_known || !persistent_shell_active || !persona_known ||
            configured_overlay != De25ProgrammingOverlay(De25OverlayProfile::persistent_hdmi_pr_base))
            return Failure("hot-swap requires an active persistent HDMI+PR shell");
        Fd overlays(open((config + "/device-tree/overlays").c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{}; bool exists = false;
        if (overlays.n < 0 || !DirectoryIsExclusive(overlays.n, &exists, true) || !exists ||
            fw.n < 0 || fstat(fw.n, &directory) || directory.st_uid != geteuid() ||
            (directory.st_mode & 07777) != 0700)
            return Failure("hot-swap configuration or staging ownership differs");
        error = VerifyOwned(overlays.n, fw.n, kOverlay, kFirmware, configured_overlay,
                            programmed_size, programmed_digest, deadline);
        if (error.ok())
            error = VerifyOwned(overlays.n, fw.n, kPersonaOverlay, kPersonaFirmware,
                                De25ProgrammingOverlay(De25OverlayProfile::static_expansion_persona),
                                persona_size, persona_digest, deadline);
        if (error.ok()) error = PersonaFallbacks();
        if (!error.ok()) return error;
        if (Remove(overlays.n, kPersonaOverlay))
            return SystemError("remove outgoing PR persona overlay");
        persona_known = false;
        persona_size = 0;
        if (unlinkat(fw.n, kPersonaFirmware, 0))
            return SystemError("unlink outgoing PR persona firmware");
        bool copied = false;
        error = CopyFirmware(fw.n, kPersonaFirmware, persona, deadline, expected_sha256,
                             &persona_digest, &copied);
        if (!error.ok()) return error;
        persona_size = persona.size();
        return ApplyChildPersonaOverlay(overlays.n, deadline);
    }
    template <typename Fn>
    Error RunWithStartupMmio(const std::vector<unsigned char>& expected_base, Mmio* injected,
                             std::uint64_t deadline, Fn&& fn) {
        std::unique_ptr<LinuxMmio> physical;
        std::unique_ptr<De25PrMmio> translated;
        if (!injected) {
#if defined(MISTER_RUNTIME_TESTING)
            if (test) {
                auto* operations = test->StartupRegisters();
                if (!operations) return Failure("startup register fixture is unavailable");
                physical.reset(new LinuxMmio(*operations));
            } else
#endif
                physical.reset(new LinuxMmio);
            translated.reset(new De25PrMmio(*physical));
        }
        StartupMmio registers(injected ? *injected : *translated, [&] {
            auto checked = Check(deadline);
            if (!checked.ok()) return checked;
            if (!configuration_known || configured_overlay != expected_base)
                return Failure("startup registers lack their owned static base");
            Fd overlays(open((config + "/device-tree/overlays").c_str(),
                             O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
            bool exists = false;
            if (overlays.n < 0 || !DirectoryIsExclusive(overlays.n, &exists, persona_known) || !exists)
                return Failure("startup configuration ownership differs");
            checked = VerifyOverlay(overlays.n, kOverlay, configured_overlay, deadline);
            if (checked.ok() && persona_known)
                checked = VerifyOverlay(overlays.n, kPersonaOverlay,
                    De25ProgrammingOverlay(De25OverlayProfile::static_expansion_persona), deadline);
            return checked;
        });
        auto error = fn(registers);
        if (error.ok()) error = Check(deadline);
        if (physical) {
            const auto closed = physical->Close();
            if (!closed.ok() && error.ok()) error = Failure(closed.message);
        }
        if (error.ok()) error = Check(deadline);
        return error;
    }
    static bool ValidSelectionStrings(const De25StaticSelection& selection) {
        const auto hex = [](const std::string& value, std::size_t size) {
            return value.size() == size && value.find_first_not_of("0123456789abcdef") == std::string::npos;
        };
        return hex(selection.base_sha256, 64) && hex(selection.persona_sha256, 64) &&
               hex(selection.control_build_id, 32) &&
               selection.control_build_id != std::string(32, '0');
    }
    NativeResult ProgramStatic(const Artifact& base, const Artifact& persona,
                               const De25StaticSelection& selection, Mmio* injected,
                               std::uint64_t deadline) {
        using namespace generated;
        if (!ValidSelectionStrings(selection) ||
            (selection.persona_id != FesDe25PrControlPersonaA && selection.persona_id != FesDe25PrControlPersonaB))
            return {Failure("invalid admitted static expansion selection"), false};
        auto error = Check(deadline);
        if (error.ok() && !static_capable) error = Failure("matched kernel receipt lacks static expansion startup contract");
        if (error.ok()) error = ValidateArtifact(base);
        if (error.ok()) error = ValidateArtifact(persona);
        if (error.ok()) error = PersonaFallbacks();
        std::string digest;
        if (error.ok()) error = HashOpenedArtifact(base, &digest);
        if (error.ok() && digest != selection.base_sha256) error = Failure("base differs from selected payload");
        if (error.ok()) error = HashOpenedArtifact(persona, &digest);
        if (error.ok() && digest != selection.persona_sha256) error = Failure("persona differs from selected payload");
        if (error.ok()) error = Check(deadline);
        if (error.ok()) error = EnsureConfigfs();
        if (!error.ok()) return {error, false};
        if (mkdir(firmware.c_str(), 0700) && errno != EEXIST)
            return {SystemError("create firmware directory"), false};
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{}, staged{};
        if (fw.n < 0 || fstat(fw.n, &directory) || directory.st_uid != geteuid() ||
            (directory.st_mode & 07777) != 0700)
            return {Failure("firmware staging directory ownership/permissions differ"), false};
        if (!persona_known && (!fstatat(fw.n, kPersonaFirmware, &staged, AT_SYMLINK_NOFOLLOW) || errno != ENOENT))
            return {Failure("persona staging belongs to an earlier or unknown context"), false};
        // This is a new launch, never an in-place persona replacement. The
        // existing kernel lease/drain veto applies to outgoing configurations.
        const auto released = ReleaseConfiguration(deadline);
        if (!released.error.ok()) return released;
        bool attempted = released.mutation_attempted, copied = false;
        auto fail = [&](Error failure) -> NativeResult {
            if (attempted) poisoned = true;
            if (!poisoned && copied && unlinkat(fw.n, kPersonaFirmware, 0)) poisoned = true;
            return {Failure(failure.message), attempted};
        };
        error = CopyFirmware(fw.n, kPersonaFirmware, persona, deadline, selection.persona_sha256,
                             &persona_digest, &copied);
        if (!error.ok()) return fail(error);
        persona_size = persona.size();
        const auto loaded = Program(base, ProgrammingProfile::de25_linux_computer_v1, deadline,
                                    De25OverlayProfile::static_expansion_base, selection.base_sha256);
        attempted = attempted || loaded.mutation_attempted;
        if (!loaded.error.ok()) return fail(loaded.error);
        const auto expected_base = De25ProgrammingOverlay(De25OverlayProfile::static_expansion_base);
        error = RunWithStartupMmio(expected_base, injected, deadline, [&](Mmio& registers) {
            if (!static_capable)
                return Failure("startup registers lack static expansion kernel contract");
            De25PrControl controller(registers, clock);
            De25PrIdentity identity;
            Error step = controller.Identify(selection.control_build_id, deadline, &identity);
            if (step.ok() && (!identity.frozen || identity.completed_sequence || identity.persona_id))
                step = Failure("new static base is not in its untouched cold frozen state");
            if (step.ok())
                step = controller.Reconfigure(selection.persona_id,
                    [&] { return ApplyInitialPersona(deadline); }, deadline);
            return step;
        });
        if (!error.ok()) return fail(error);
        return {{}, attempted};
    }
    NativeResult FreezeTwoTierSlot(Mmio* injected, std::uint64_t deadline) {
        if (!persistent_shell_active || !configuration_known || !persona_known)
            return {Failure("freeze requires an active persistent HDMI+PR shell"), false};
        if (active_slot_frozen) return {{}, false};
        auto error = Check(deadline);
        if (!error.ok()) return {error, false};
        const auto expected_base = De25ProgrammingOverlay(De25OverlayProfile::persistent_hdmi_pr_base);
        bool froze = false;
        error = RunWithStartupMmio(expected_base, injected, deadline, [&](Mmio& registers) {
            De25PrControl controller(registers, clock, /*allow_core_personas=*/true);
            De25PrIdentity identity;
            Error step = controller.Identify(active_control_build_id, deadline, &identity);
            if (step.ok() && (identity.frozen != active_slot_frozen || identity.persona_id != active_persona_id))
                step = Failure("persistent shell slot state drifted before freeze");
            if (step.ok()) {
                froze = true;
                step = controller.Freeze(deadline);
            }
            return step;
        });
        if (!error.ok()) {
            if (froze) poisoned = true;
            return {Failure(error.message), froze};
        }
        active_slot_frozen = true;
        return {{}, true};
    }
    NativeResult ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
                                    const De25StaticSelection& selection,
                                    const std::function<Error()>& before_resume,
                                    Mmio* injected, std::uint64_t deadline) {
        if (!ValidSelectionStrings(selection) || selection.persona_id == 0)
            return {Failure("invalid two-tier persistent shell selection"), false};
        auto error = Check(deadline);
        if (error.ok() && !persistent_shell_capable)
            error = Failure("matched kernel receipt lacks persistent HDMI+PR shell contract");
        if (error.ok()) error = ValidateArtifact(base);
        if (error.ok()) error = ValidateArtifact(persona);
        if (error.ok()) error = PersonaFallbacks();
        std::string digest;
        if (error.ok()) error = HashOpenedArtifact(base, &digest);
        if (error.ok() && digest != selection.base_sha256) error = Failure("base differs from selected payload");
        if (error.ok()) error = HashOpenedArtifact(persona, &digest);
        if (error.ok() && digest != selection.persona_sha256) error = Failure("persona differs from selected payload");
        if (error.ok()) error = Check(deadline);
        if (error.ok()) error = EnsureConfigfs();
        if (!error.ok()) return {error, false};

        const auto expected_base = De25ProgrammingOverlay(De25OverlayProfile::persistent_hdmi_pr_base);
        const bool can_hot_swap = configuration_known && persistent_shell_active && persona_known &&
            configured_overlay == expected_base &&
            active_base_sha256 == selection.base_sha256 &&
            active_control_build_id == selection.control_build_id;
        if (can_hot_swap) {
            bool frozen_or_mutated = false;
            error = RunWithStartupMmio(expected_base, injected, deadline, [&](Mmio& registers) {
                De25PrControl controller(registers, clock, /*allow_core_personas=*/true);
                De25PrIdentity identity;
                Error step = controller.Identify(selection.control_build_id, deadline, &identity);
                if (step.ok() && (identity.frozen != active_slot_frozen || identity.persona_id != active_persona_id))
                    step = Failure("persistent shell slot state drifted before hot-swap");
                if (step.ok()) {
                    frozen_or_mutated = true;
                    step = controller.Reconfigure(selection.persona_id, [&] {
                        Error cfg = HotSwapPersona(persona, selection.persona_sha256, deadline);
                        if (cfg.ok() && before_resume) cfg = before_resume();
                        return cfg;
                    }, deadline);
                }
                return step;
            });
            if (!error.ok()) {
                if (frozen_or_mutated) poisoned = true;
                return {Failure(error.message), frozen_or_mutated};
            }
            active_slot_frozen = false;
            active_persona_id = selection.persona_id;
            ++hot_swap_count;
            return {{}, true};
        }

        if (mkdir(firmware.c_str(), 0700) && errno != EEXIST)
            return {SystemError("create firmware directory"), false};
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{}, staged{};
        if (fw.n < 0 || fstat(fw.n, &directory) || directory.st_uid != geteuid() ||
            (directory.st_mode & 07777) != 0700)
            return {Failure("firmware staging directory ownership/permissions differ"), false};
        if (!persona_known && (!fstatat(fw.n, kPersonaFirmware, &staged, AT_SYMLINK_NOFOLLOW) || errno != ENOENT))
            return {Failure("persona staging belongs to an earlier or unknown context"), false};
        const auto released = ReleaseConfiguration(deadline);
        if (!released.error.ok()) return released;
        bool attempted = released.mutation_attempted, copied = false;
        auto fail = [&](Error failure) -> NativeResult {
            if (attempted) poisoned = true;
            if (!poisoned && copied && unlinkat(fw.n, kPersonaFirmware, 0)) poisoned = true;
            return {Failure(failure.message), attempted};
        };
        error = CopyFirmware(fw.n, kPersonaFirmware, persona, deadline, selection.persona_sha256,
                             &persona_digest, &copied);
        if (!error.ok()) return fail(error);
        persona_size = persona.size();
        const auto loaded = Program(base, ProgrammingProfile::de25_linux_computer_v1, deadline,
                                    De25OverlayProfile::persistent_hdmi_pr_base, selection.base_sha256);
        attempted = attempted || loaded.mutation_attempted;
        if (!loaded.error.ok()) return fail(loaded.error);
        error = RunWithStartupMmio(expected_base, injected, deadline, [&](Mmio& registers) {
            De25PrControl controller(registers, clock, /*allow_core_personas=*/true);
            De25PrIdentity identity;
            Error step = controller.Identify(selection.control_build_id, deadline, &identity);
            if (step.ok() && (!identity.frozen || identity.completed_sequence || identity.persona_id))
                step = Failure("new persistent HDMI+PR base is not in its untouched cold frozen state");
            if (step.ok()) {
                step = controller.Reconfigure(selection.persona_id, [&] {
                    Error cfg = ApplyInitialPersona(deadline);
                    if (cfg.ok() && before_resume) cfg = before_resume();
                    return cfg;
                }, deadline);
            }
            return step;
        });
        if (!error.ok()) return fail(error);
        persistent_shell_active = true;
        active_slot_frozen = false;
        active_base_sha256 = selection.base_sha256;
        active_control_build_id = selection.control_build_id;
        active_persona_id = selection.persona_id;
        hot_swap_count = 0;
        return {{}, attempted};
    }
    NativeResult Program(const Artifact& artifact, ProgrammingProfile profile, std::uint64_t deadline,
                         De25OverlayProfile selected, const std::string& expected_digest) {
        if (profile != ProgrammingProfile::de25_hps_first_v1 &&
            profile != ProgrammingProfile::de25_linux_menu_v1 &&
            profile != ProgrammingProfile::de25_linux_dreamcast_v1 &&
            profile != ProgrammingProfile::de25_linux_computer_v1 &&
            profile != ProgrammingProfile::de25_mister_shell_v1 &&
            profile != ProgrammingProfile::de25_core_v2)
            return {Failure("programming profile is not DE25 HPS-first"), false};
        const auto normal = AllocatedScanout(profile) ?
            De25OverlayProfile::allocated_scanout : De25OverlayProfile::firmware_only;
        if (selected != normal &&
            !(selected == De25OverlayProfile::allocated_scanout_window &&
              (profile == ProgrammingProfile::de25_linux_computer_v1 ||
               profile == ProgrammingProfile::de25_linux_dreamcast_v1 ||
               profile == ProgrammingProfile::de25_mister_shell_v1 ||
               profile == ProgrammingProfile::de25_core_v2)) &&
            !((selected == De25OverlayProfile::static_expansion_base ||
               selected == De25OverlayProfile::persistent_hdmi_pr_base) &&
              profile == ProgrammingProfile::de25_linux_computer_v1))
            return {Failure("invalid DE25 full-load overlay selection"), false};
        const auto blob = De25ProgrammingOverlay(selected);
        if (blob.empty()) return {Failure("invalid DE25 overlay ownership profile"), false};
        auto error = Check(deadline); if (!error.ok()) return {error, false};
        error = ValidateArtifact(artifact); if (!error.ok()) return {error, false};
        error = EnsureConfigfs(); if (!error.ok()) return {error, false};
        Fd overlays(open((config + "/device-tree/overlays").c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        bool exists = false;
        if (overlays.n < 0 || !DirectoryIsExclusive(overlays.n, &exists, persona_known))
            return {Failure("configuration directory unavailable or owned by another loader"), false};
        std::string manager;
        if (!Text(state, &manager) || (manager != "unknown" && manager != "operating"))
            return {Failure("FPGA manager is not in a known programming state"), false};
        bool attempted = false, copied = false, created = false;
        if (exists && !configuration_known) {
            const auto recovered = Recover(overlays.n, deadline);
            if (!recovered.error.ok()) return recovered;
            exists = false; attempted = recovered.mutation_attempted;
        }
        if (mkdir(firmware.c_str(), 0700) && errno != EEXIST)
            return {SystemError("create firmware directory"), false};
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat directory{};
        if (fw.n < 0 || fstat(fw.n, &directory) || !S_ISDIR(directory.st_mode) ||
            directory.st_uid != geteuid() || (directory.st_mode & 07777) != 0700)
            return {Failure("firmware staging directory ownership/permissions differ"), false};
        if (persona_known) {
            const auto released = ReleaseConfiguration(deadline);
            if (!released.error.ok()) return released;
            attempted = released.mutation_attempted; exists = false;
        }
        auto fail = [&](Error e) -> NativeResult {
            if (attempted) poisoned = true;
            else {
                if (search_owned && !RestoreSearch().ok()) poisoned = true;
                if (poisoned) return {e, false};
                if (created && Remove(overlays.n, kOverlay)) poisoned = true;
                if (!poisoned && copied && unlinkat(fw.n, kFirmware, 0)) poisoned = true;
            }
            return {e, attempted};
        };
        if (exists) {
            if (!configuration_known)
                return {Failure("configuration belongs to an earlier context; external recovery required"), false};
            const auto released = ReleaseConfiguration(deadline);
            if (!released.error.ok()) return released;
            attempted = released.mutation_attempted;
            exists = false;
        }
        std::array<std::uint8_t,32> copied_digest{};
        error = CopyFirmware(fw.n, kFirmware, artifact, deadline, expected_digest, &copied_digest, &copied);
        if (!error.ok()) return fail(error);
        // firmware_class checks its explicit path before the immutable
        // /lib/firmware search paths. Keep the override and retained bytes
        // available if submission becomes uncertain or completes late.
        error = SetSearch(firmware);
        if (!error.ok()) {
            if (!SetSearch("").ok()) poisoned = true;
            return fail(error);
        }
        search_owned = true;
        if (Create(overlays.n, kOverlay)) return fail(SystemError("create configuration"));
        created = true;
        Fd dir(openat(overlays.n, kOverlay, O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        Fd dtbo(dir.n < 0 ? -1 : openat(dir.n, "dtbo", O_WRONLY | O_CLOEXEC | O_NOFOLLOW));
        if (dtbo.n < 0) return fail(SystemError("open configuration attribute"));
        error = Check(deadline); if (!error.ok()) return fail(error);
        // A short/error/late configfs write may already have reached SDM. Never
        // retry, remove the object, unlink firmware or treat close as a drain.
        const auto submitted = Submit(dtbo, blob, deadline);
        attempted = attempted || submitted.mutation_attempted;
        if (!submitted.error.ok()) return fail(submitted.error);
        if (!Exact(config + "/device-tree/overlays/" + kOverlay + "/status", "applied") || !Exact(state, "operating"))
            return fail(Failure("configuration completion/status is uncertain"));
        error = RestoreSearch(); if (!error.ok()) return fail(error);
        configuration_known = true;
        configured_overlay = blob;
        programmed_digest = copied_digest;
        programmed_size = artifact.size();
        persistent_shell_active = false;
        active_slot_frozen = false;
        active_base_sha256.clear();
        active_control_build_id.clear();
        active_persona_id = 0;
        hot_swap_count = 0;
        return {{}, true};
    }

    NativeResult ReleaseConfiguration(std::uint64_t deadline) {
        auto error = Check(deadline); if (!error.ok()) return {error, false};
        Fd overlays(open((config + "/device-tree/overlays").c_str(),
            O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        bool exists = false;
        if (overlays.n < 0 || !DirectoryIsExclusive(overlays.n, &exists, persona_known))
            return {Failure("configuration directory unavailable or owned by another loader"), false};
        Fd fw(open(firmware.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW));
        struct stat staged{};
        const bool staged_exists = fw.n >= 0 && !fstatat(fw.n, kFirmware, &staged, AT_SYMLINK_NOFOLLOW);
        if (!configuration_known) {
            if (exists || staged_exists)
                return {Failure("configuration belongs to an earlier context; external recovery required"), false};
            return {{}, false};
        }
        if (!exists || !staged_exists) return {Failure("owned configuration or firmware is missing"), false};
        struct stat staging_directory{};
        if (fstat(fw.n, &staging_directory) || staging_directory.st_uid != geteuid() ||
            (staging_directory.st_mode & 07777) != 0700)
            return {Failure("firmware staging directory ownership/permissions differ"), false};
        error = VerifyOwned(overlays.n, fw.n, kOverlay, kFirmware, configured_overlay,
                            programmed_size, programmed_digest, deadline);
        if (error.ok() && persona_known)
            error = VerifyOwned(overlays.n, fw.n, kPersonaOverlay, kPersonaFirmware,
                                De25ProgrammingOverlay(De25OverlayProfile::static_expansion_persona),
                                persona_size, persona_digest, deadline);
        if (!error.ok()) return {error, false};
        error = Check(deadline); if (!error.ok()) return {error, false};
        if (!recovery_memory && configured_overlay !=
                De25ProgrammingOverlay(De25OverlayProfile::firmware_only))
            return {{ErrorCode::unsupported_interface, "DE25 owner idle authority is unavailable", "recovery"}, false};
        if (recovery_memory) {
            bool idle = false;
            error = recovery_memory->OwnerIdle(deadline, &idle);
            if (!error.ok()) return {error, false};
            if (!idle) return {{ErrorCode::busy, "DE25 owner still has a peer or mapping", "recovery"}, false};
        }
        // The owner idle query is the userspace preflight. The kernel notifier
        // remains the final authority and refuses removal while suppliers are busy.
        bool mutation = false;
        if (persona_known && Remove(overlays.n, kPersonaOverlay)) {
            if (errno == EBUSY && !mutation)
                return {{ErrorCode::busy, "release owned persona configuration: " + std::string(std::strerror(errno)), "recovery"}, false};
            poisoned = true; return {SystemError("release owned persona configuration"), true};
        }
        if (persona_known) {
            mutation = true;
            error = Check(deadline);
            if (!error.ok()) { poisoned = true; return {error, true}; }
        }
        if (Remove(overlays.n, kOverlay)) {
            if (errno == EBUSY && !mutation)
                return {{ErrorCode::busy, "release owned configuration: " + std::string(std::strerror(errno)), "recovery"}, false};
            poisoned = true; return {SystemError("release owned configuration"), true};
        }
        mutation = true;
        error = Check(deadline);
        if (!error.ok()) { poisoned = true; return {error, true}; }
        if (persona_known && unlinkat(fw.n, kPersonaFirmware, 0)) {
            poisoned = true; return {SystemError("release owned persona firmware"), true};
        }
        if (unlinkat(fw.n, kFirmware, 0)) {
            poisoned = true; return {SystemError("release owned firmware"), true};
        }
        configuration_known = false; configured_overlay.clear(); programmed_size = 0;
        persona_known = false; persona_size = 0;
        persistent_shell_active = false; active_slot_frozen = false;
        active_base_sha256.clear(); active_control_build_id.clear();
        active_persona_id = 0; hot_swap_count = 0;
        return {{}, true};
    }
};
LinuxDe25FpgaManager::LinuxDe25FpgaManager(Clock& c, int fd): impl_(new Impl(c, fd)) {}
LinuxDe25FpgaManager::LinuxDe25FpgaManager(Clock& c): impl_(new Impl(c)) {}
LinuxDe25FpgaManager::LinuxDe25FpgaManager(Clock& c,MenuMemory& memory,
        std::vector<std::string> roots,De25RecoveryGuard guard): impl_(new Impl(c)) {
    impl_->recovery_memory = &memory; impl_->package_roots = std::move(roots);
    impl_->recovery_guard = std::move(guard);
}
#if defined(MISTER_RUNTIME_TESTING)
LinuxDe25FpgaManager::LinuxDe25FpgaManager(Clock& c, int fd, const De25FpgaTestPaths& p,
        De25FpgaTestOperations& ops,MenuMemory* memory,De25RecoveryGuard guard): impl_(new Impl(c, fd)) {
    impl_->config = p.config; impl_->firmware = p.firmware; impl_->state = p.state;
    impl_->search = p.search; impl_->lease_path = p.lease; impl_->test = &ops;
    impl_->record = p.record; impl_->notes = p.notes;
    impl_->default_firmware = p.default_firmware;
    impl_->package_roots = p.package_roots; impl_->recovery_memory = memory;
    impl_->recovery_guard = std::move(guard);
}
#endif
LinuxDe25FpgaManager::~LinuxDe25FpgaManager() = default;
NativeResult LinuxDe25FpgaManager::Program(const Artifact& a, ProgrammingProfile p, std::uint64_t d) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    const auto selected = AllocatedScanout(p) ?
        De25OverlayProfile::allocated_scanout : De25OverlayProfile::firmware_only;
    return impl_->Program(a, p, d, selected, "");
}
NativeResult LinuxDe25FpgaManager::ProgramWindowMachine(const Artifact& a, ProgrammingProfile p, std::uint64_t d) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    if (p != ProgrammingProfile::de25_linux_computer_v1 &&
        p != ProgrammingProfile::de25_linux_dreamcast_v1 &&
        p != ProgrammingProfile::de25_mister_shell_v1 &&
        p != ProgrammingProfile::de25_core_v2)
        return {{ErrorCode::unsupported_programming_profile, "profile has no DE25 allocated capture window", "admission"}, false};
    return impl_->Program(a, p, d, De25OverlayProfile::allocated_scanout_window, "");
}
NativeResult LinuxDe25FpgaManager::ProgramStatic(const Artifact& base, const Artifact& persona,
        const CoreStaticComposition& selected, std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    if (!De25StaticEnabled())
        return {{ErrorCode::unsupported_programming_profile, "static startup is disabled in this build", "admission"}, false};
    De25StaticSelection selection;
    selection.base_sha256=selected.base_sha256;
    selection.persona_sha256=selected.persona_sha256;
    selection.control_build_id=selected.control_build_id;
    selection.persona_id=selected.hardware_id;
    return impl_->ProgramStatic(base,persona,selection,nullptr,deadline);
}
bool LinuxDe25FpgaManager::SupportsStaticComposition() const {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return De25StaticEnabled() && impl_->kernel_known && impl_->static_capable && !impl_->poisoned;
}
NativeResult LinuxDe25FpgaManager::ProgramStatic(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->ProgramStatic(base, persona, selection, nullptr, deadline);
}
#if defined(MISTER_RUNTIME_TESTING)
NativeResult LinuxDe25FpgaManager::ProgramStatic(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, Mmio& registers, std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->ProgramStatic(base, persona, selection, &registers, deadline);
}
NativeResult LinuxDe25FpgaManager::ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, Mmio& registers, std::uint64_t deadline) {
    return ProgramTwoTierSlot(base, persona, selection, {}, registers, deadline);
}
NativeResult LinuxDe25FpgaManager::ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, const std::function<Error()>& before_resume,
        Mmio& registers, std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->ProgramTwoTierSlot(base, persona, selection, before_resume, &registers, deadline);
}
NativeResult LinuxDe25FpgaManager::FreezeTwoTierSlot(Mmio& registers, std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->FreezeTwoTierSlot(&registers, deadline);
}
#endif
bool LinuxDe25FpgaManager::SupportsPersistentHdmiPrShell() const {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->kernel_known && impl_->persistent_shell_capable && !impl_->poisoned;
}
NativeResult LinuxDe25FpgaManager::ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, std::uint64_t deadline) {
    return ProgramTwoTierSlot(base, persona, selection, {}, deadline);
}
NativeResult LinuxDe25FpgaManager::ProgramTwoTierSlot(const Artifact& base, const Artifact& persona,
        const De25StaticSelection& selection, const std::function<Error()>& before_resume,
        std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->ProgramTwoTierSlot(base, persona, selection, before_resume, nullptr, deadline);
}
NativeResult LinuxDe25FpgaManager::FreezeTwoTierSlot(std::uint64_t deadline) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->FreezeTwoTierSlot(nullptr, deadline);
}
De25TwoTierStatus LinuxDe25FpgaManager::TwoTierStatus() const {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return {impl_->persistent_shell_active, impl_->active_slot_frozen, impl_->active_base_sha256,
            impl_->active_control_build_id, impl_->active_persona_id, impl_->hot_swap_count};
}
NativeResult LinuxDe25FpgaManager::ReleaseConfiguration(std::uint64_t d) {
    std::lock_guard<std::mutex> lock(impl_->mutex);
    return impl_->ReleaseConfiguration(d);
}
Error LinuxDe25FpgaManager::ReleaseHpsDdrPorts(std::uint64_t) { return {ErrorCode::unsupported_interface, "Cyclone V DDR port release is unavailable on DE25"}; }
bool LinuxDe25FpgaManager::Poisoned() const { std::lock_guard<std::mutex> lock(impl_->mutex); return impl_->poisoned; }
Error LinuxDe25FpgaManager::CheckPlatform(std::uint64_t d) {
    std::lock_guard<std::mutex> lock(impl_->mutex); return impl_->Check(d);
}
} }
