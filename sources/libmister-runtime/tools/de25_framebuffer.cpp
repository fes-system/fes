// SPDX-License-Identifier: GPL-3.0-or-later
// Private DE25 diagnostic. Only the runtime can access Dreamcast MMIO.
#include "de25_menu_frame.hpp"
#include "runtime_socket.hpp"
#include <fcntl.h>
#include <iostream>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/stat.h>

namespace {
using namespace runtime_socket;
using namespace mister::native::generated;

void Require(bool ok, const char* message)
{
    if (!ok) throw std::runtime_error(message);
}

bool Flag(const json::Value& v, const char* key)
{
    const auto& value = Field(v, key);
    Require(value.type == json::Type::boolean, "invalid boolean");
    return value.boolean_value;
}

const std::string& Text(const json::Value& v, const char* key)
{
    const auto& value = Field(v, key);
    Require(value.type == json::Type::string && !value.string_value.empty(), "missing identity");
    return value.string_value;
}

const json::Value& Menu(const json::Value& status)
{
    const auto& m = Field(status, "menu_display");
    Require(Text(status, "state") == "idle" && Field(status, "active_package").type == json::Type::null_value &&
        Flag(m, "available") && Flag(m, "frame_mapping") && !Find(m, "session") &&
        Field(m, "error").type == json::Type::null_value && !Number(Field(m, "underflows")) &&
        Number(Field(m, "generation")) && Number(Field(m, "displayed_sequence")) &&
        Number(Field(m, "width")) == FesDe25ScanoutFrameWidth &&
        Number(Field(m, "height")) == FesDe25ScanoutFrameHeight &&
        Number(Field(m, "stride")) == FesDe25ScanoutFrameStride &&
        Number(Field(m, "byte_count")) == FesDe25ScanoutFrameBytes &&
        Number(Field(m, "slots")) == FesDe25ScanoutSlotCount &&
        Number(Field(m, "slot_bytes")) == FesDe25ScanoutSlotBytes &&
        Text(m, "format") == "bgrx8888", "idle DE25 MENU has no healthy frame");
    if (const auto* live = Find(m, "live"))
        Require(Flag(*live, "enabled") && !Flag(*live, "faulted") && !Flag(*live, "quiesced") &&
            Text(*live, "scanout_frame") != "mismatched", "MENU scanout unhealthy");
    return m;
}

const char status_request[] = R"({"protocol":2,"operation":"status"})";

void CaptureMenu(const std::string& socket, const json::Value& status)
{
    const auto& m = Menu(status);
    const auto sequence = Number(Field(m, "displayed_sequence"));
    const auto generation = Number(Field(m, "generation"));
    const auto& package = Text(m, "package_id");
    const auto& instance = Text(status, "runtime_instance");
    std::vector<unsigned char> pixels(FesDe25ScanoutFrameBytes);
    fes_de25_dma_info info{};
    {
        const auto grant = ExchangeFrame(socket,
            R"({"protocol":2,"operation":"menu_frame_grant","frame_mapping":true,"expected_generation":)" +
            std::to_string(generation) + "}");
        const auto response = Response(grant);
        const auto& g = Field(response, "menu_frame");
        Require(grant.fds.size() == 1 && Text(response, "runtime_instance") == instance &&
            Number(Field(g, "generation")) == generation && Flag(g, "frame_mapping") &&
            Number(Field(g, "slots")) == FesDe25ScanoutSlotCount && Text(g, "format") == "bgrx8888" &&
            Number(Field(g, "slot_bytes")) == FesDe25ScanoutSlotBytes, "wrong MENU grant");
        const int fd = grant.fds.front();
        Require(ioctl(fd, FES_DE25_DMA_INFO, &info) == 0 &&
            de25_framebuffer::Displayed(info, sequence), "no completed MENU slot");
        // Poll hardware on both sides of the copy. Never reserve a back slot,
        // publish, or hold the grant while waiting on stdout or another request.
        const auto poll = [&] {
            fes_de25_dma_info live{};
            live.generation = info.generation;
            live.version = info.version;
            Require(ioctl(fd, FES_DE25_DMA_POLL, &live) == 0 &&
                de25_framebuffer::SameFrame(info, live, sequence), "displayed MENU frame changed");
        };
        poll();
        void* mapping = mmap(nullptr, info.allocation_bytes, PROT_READ, MAP_SHARED, fd, 0);
        Require(mapping != MAP_FAILED, "cannot map MENU for readback");
        std::memcpy(pixels.data(), static_cast<unsigned char*>(mapping) + info.displayed_slot * info.slot_bytes,
                    pixels.size());
        Require(munmap(mapping, info.allocation_bytes) == 0, "could not unmap MENU");
        poll();
    }
    const auto after = Exchange(socket, status_request);
    const auto& n = Menu(after);
    Require(Text(after, "runtime_instance") == instance && Text(n, "package_id") == package &&
        Number(Field(n, "generation")) == generation && Number(Field(n, "displayed_sequence")) == sequence,
        "MENU identity or sequence changed");
    std::cerr << R"({"source":"menu","package":)" << Quote(package) << R"(,"instance":)" << Quote(instance)
              << R"(,"generation":)" << generation << R"(,"displayed":)" << sequence
              << R"(,"allocation":)" << info.generation << R"(,"slot":)" << info.displayed_slot
              << R"(,"build":[)" << info.build_id[0] << ',' << info.build_id[1] << ',' << info.build_id[2]
              << ',' << info.build_id[3] << "]}\n";
    for (std::size_t i = 0, j = 0; i < pixels.size(); i += 4) {
        const auto b = pixels[i], g = pixels[i+1], r = pixels[i+2];
        pixels[j++] = r;
        pixels[j++] = g;
        pixels[j++] = b;
    }
    std::cout << "P6\n" << info.width << ' ' << info.height << "\n255\n";
    std::cout.write(reinterpret_cast<const char*>(pixels.data()), pixels.size() / 4 * 3);
}

void CaptureGuest(const std::string& socket, const json::Value& status)
{
    const auto& active = Field(status, "active_package");
    const auto& instance = Text(status, "runtime_instance");
    const auto& package = Text(active, "package_id");
    const auto generation = Number(Field(status, "generation"));
    Require(Text(status, "state") == "running_development" &&
        Text(Field(Field(active, "descriptor"), "core"), "id") == "fes.dreamcast", "no active Dreamcast");
    auto reply = ExchangeFrame(socket, R"({"protocol":2,"operation":"dreamcast_framebuffer","runtime_instance":)" +
        Quote(instance) + R"(,"package_id":)" + Quote(package) + R"(,"expected_generation":)" +
        std::to_string(generation) + "}");
    const auto response = Response(reply);
    Require(reply.fds.size() == 1 && Text(response, "runtime_instance") == instance &&
        Number(Field(response, "generation")) == generation &&
        Text(Field(response, "active_package"), "package_id") == package, "stale Dreamcast reply");
    const int fd = reply.fds.front();
    struct stat st{};
    const int seals = fcntl(fd, F_GET_SEALS);
    const int required = F_SEAL_SEAL | F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_WRITE;
    Require(seals >= 0 && (seals & required) == required && !fstat(fd, &st) &&
        st.st_size > 0 && st.st_size <= 32 + 2048 * 1024 * 3, "invalid Dreamcast copy");
    std::string ppm(st.st_size, '\0');
    Require(pread(fd, &ppm[0], ppm.size(), 0) == st.st_size && ppm.find("P6\n") == 0, "short Dreamcast field");
    std::cerr << R"({"source":"dreamcast","package":)" << Quote(package) << R"(,"instance":)" << Quote(instance)
              << R"(,"generation":)" << generation << "}\n";
    std::cout << ppm;
}
} // namespace

int main(int argc, char** argv)
{
    try {
        Require((argc == 2 || argc == 3) && (std::string(argv[1]) == "menu" || std::string(argv[1]) == "dreamcast"),
                "usage: de25-framebuffer menu|dreamcast [runtime-socket]");
        const std::string socket = argc == 3 ? argv[2] : "/run/mister-runtime.sock";
        const auto status = runtime_socket::Exchange(socket, status_request);
        if (std::string(argv[1]) == "menu") CaptureMenu(socket, status);
        else CaptureGuest(socket, status);
        std::cout.flush();
        Require(std::cout.good(), "framebuffer output failed");
        return 0;
    } catch (const std::exception& e) {
        std::cerr << e.what() << '\n';
        return 1;
    }
}
