#pragma once

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fcntl.h>
#include <memory>
#include <sys/stat.h>
#include <unistd.h>
#include <iterator>
#include <limits>
#include <sstream>
#include <string>
#include <utility>
#include <vector>

// Media geometry shared by the flat diagnostic images and GDI track files.
class BiosGdromMedia {
public:
    static constexpr unsigned first_fad = 150, sector_size = 2048;
    using Sector = std::array<uint8_t, sector_size>;
    using AudioSector = std::array<uint8_t, 2352>;
    static constexpr unsigned stereo_frames = sizeof(AudioSector) / 4;

    struct Track {
        uint32_t start, end; // FAD, with an exclusive end.
        unsigned control, stride;
        unsigned file;
        uint64_t offset;

        bool data() const { return (control & 4) != 0; }
        uint8_t control_adr() const { return uint8_t((control << 4) | 1); }
    };

private:
    static constexpr unsigned raw_size = sizeof(AudioSector), max_fad = 0xffffff;
    static constexpr unsigned high_fad = 45150, audio_fad = 600, low_leadout = 1350;

    struct CloseStream { void operator()(std::FILE* p) const { std::fclose(p); } };
    using Stream = std::unique_ptr<std::FILE, CloseStream>;
    struct File {
        std::string path;
        Stream stream;
        uint64_t size;
    };

    std::vector<Track> tracks_;
    std::vector<File> files_;
    bool gd_ = false, flat_ = false;

    struct Directory {
        int fd = AT_FDCWD;
        ~Directory() { if (fd >= 0) close(fd); }
    };

    static Stream open_readonly(const std::string& path, int directory, uint64_t& size) {
        const int flags = O_RDONLY | O_CLOEXEC | O_NONBLOCK | (directory == AT_FDCWD ? 0 : O_NOFOLLOW);
        const int fd = openat(directory, path.c_str(), flags);
        if (fd < 0)
            return {};
        struct stat st {};
        if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size <= 0) {
            close(fd);
            return {};
        }
        size = uint64_t(st.st_size);
        auto* stream = fdopen(fd, "rb");
        if (!stream)
            close(fd);
        return Stream(stream);
    }

    bool open_file(std::string path, unsigned& index, int directory = AT_FDCWD) {
        if (directory == AT_FDCWD) {
            std::unique_ptr<char, decltype(&std::free)> resolved(realpath(path.c_str(), nullptr), std::free);
            if (!resolved)
                return false;
            path = resolved.get();
        }
        const auto existing = std::find_if(files_.begin(), files_.end(),
            [&](const File& file) { return file.path == path; });
        index = existing - files_.begin();
        if (existing != files_.end())
            return true;
        uint64_t size;
        auto stream = open_readonly(path, directory, size);
        if (!stream)
            return false;
        files_.push_back({std::move(path), std::move(stream), size});
        return true;
    }

    bool mount_flat(const std::string& path, bool gd) {
        unsigned file;
        if (!open_file(path, file))
            return false;
        const auto size = files_[file].size;
        if (size % sector_size || size / sector_size > max_fad - first_fad)
            return false;
        const auto end = uint32_t(first_fad + size / sector_size);
        if (gd && end <= high_fad)
            return false;
        tracks_.push_back({first_fad, gd ? audio_fad : end, 4, sector_size, file, 0});
        if (gd) {
            tracks_.push_back({audio_fad, low_leadout, 0, raw_size, file, 0});
            tracks_.push_back({high_fad, end, 4, sector_size, file,
                               uint64_t(high_fad - first_fad) * sector_size});
        }
        gd_ = gd;
        flat_ = true;
        return true;
    }

    static bool line_end(std::istream& line) { return (line >> std::ws).eof(); }

    bool mount_gdi(const std::string& path, bool strict) {
        const auto slash = path.find_last_of('/');
        const auto directory = slash == std::string::npos ? std::string() : path.substr(0, slash + 1);
        Directory parent;
        if (strict) {
            parent.fd = open(directory.empty() ? "." : directory.c_str(), O_RDONLY | O_CLOEXEC | O_DIRECTORY);
            if (parent.fd < 0)
                return false;
        }
        uint64_t size;
        auto input = open_readonly(strict && slash != std::string::npos ? path.substr(slash + 1) : path,
                                   parent.fd, size);
        if (!input || size > 65536)
            return false;
        std::string body(size, '\0');
        if (std::fread(&body[0], 1, body.size(), input.get()) != body.size() ||
            body.find('\0') != std::string::npos)
            return false;
        std::istringstream descriptor(body);
        std::string text;
        if (!std::getline(descriptor, text))
            return false;
        int count;
        std::istringstream header(text);
        if (!(header >> count) || count < 3 || count > 99 || !line_end(header))
            return false;

        for (int i = 0; i < count; ++i) {
            if (!std::getline(descriptor, text))
                return false;
            std::istringstream row(text);
            Track track{};
            int number, lba, control, stride;
            if (!(row >> number >> lba >> control >> stride) ||
                number != i + 1 || lba < 0 || lba > int(max_fad - first_fad) ||
                (control != 0 && control != 4) ||
                (stride != raw_size && !(control == 4 && stride == sector_size)))
                return false;
            track.start = lba + first_fad;
            track.control = control;
            track.stride = stride;
            // A GD-ROM's first two tracks belong to the single-density area.
            if ((i && track.start <= tracks_.back().start) ||
                (i == 0 && (!track.data() || lba != 0)) ||
                (i == 1 && (track.data() || track.start >= high_fad)) ||
                (i == 2 && (!track.data() || track.start != high_fad)))
                return false;

            std::string name;
            if ((row >> std::ws).peek() == '"') {
                row.get();
                if (!std::getline(row, name, '"'))
                    return false;
            } else {
                row >> name;
            }
            int64_t offset;
            if (name.empty() || !(row >> offset) || offset < 0 || !line_end(row) ||
                (strict && (name == "." || name == ".." || name.find_first_of("/\\") != std::string::npos)) ||
                !open_file(strict ? name : directory + name, track.file, parent.fd))
                return false;
            track.offset = offset;
            tracks_.push_back(track);
        }
        if (!line_end(descriptor) || descriptor.bad())
            return false;

        for (int i = 0; i < count; ++i) {
            auto& track = tracks_[i];
            uint64_t end_offset = files_[track.file].size;
            // A file can contain several tracks at distinct byte offsets.
            for (const auto& other : tracks_) {
                if (&track == &other || track.file != other.file)
                    continue;
                if (other.offset == track.offset)
                    return false;
                if (other.offset > track.offset)
                    end_offset = std::min(end_offset, other.offset);
            }
            if (end_offset <= track.offset)
                return false;
            const auto bytes = end_offset - track.offset;
            const auto boundary = i + 1 < count ? tracks_[i + 1].start : max_fad;
            if (bytes % track.stride || bytes / track.stride > boundary - track.start)
                return false;
            track.end = track.start + bytes / track.stride;
        }
        gd_ = true;
        return true;
    }

public:
    // The FESGDI1 image places the BIOS, flash and each track immediately
    // after a 4 KiB table. Keep a single file open for the entire session.
    bool mount_image(const std::string& path, std::vector<uint8_t>& firmware) {
        if (firmware.size() != 0x220000 || path.empty() || path.front() != '/')
            return false;
        uint64_t size;
        auto file = open_readonly(path, AT_FDCWD, size);
        std::array<uint8_t, 4096> header;
        const uint8_t magic[] = {'F','E','S','G','D','I','1',0};
        if (!file || size > (uint64_t(2) << 30) || (size & 511) ||
            std::fread(header.data(), 1, header.size(), file.get()) != header.size() ||
            !std::equal(std::begin(magic), std::end(magic), header.begin()))
            return false;
        const auto word = [&](unsigned i) {
            const auto* p = &header[i];
            return uint32_t(p[0]) | uint32_t(p[1]) << 8 |
                uint32_t(p[2]) << 16 | uint32_t(p[3]) << 24;
        };
        const unsigned n = word(8);
        if ((n && (n < 3 || n > 99)) || word(12) ||
            std::any_of(header.begin() + 16 * (n + 1), header.end(), [](uint8_t b) { return b != 0; }))
            return false;
        BiosGdromMedia candidate;
        uint64_t offset = header.size() + firmware.size();
        for (unsigned i = 0; i < n; ++i) {
            const unsigned pos = 16 * (i + 1);
            Track t{word(pos), word(pos + 4), word(pos + 8), word(pos + 12), 0, offset};
            if (t.start >= t.end || t.end > max_fad || (t.control != 0 && t.control != 4) ||
                (t.stride != raw_size && !(t.data() && t.stride == sector_size)) ||
                (i && t.start < candidate.tracks_.back().end) ||
                (i == 0 && (!t.data() || t.start != first_fad)) ||
                (i == 1 && (t.data() || t.start >= high_fad)) ||
                (i == 2 && (!t.data() || t.start != high_fad)))
                return false;
            offset += uint64_t(t.end - t.start) * t.stride;
            candidate.tracks_.push_back(t);
        }
        if (offset > size || size - offset >= 512 ||
            std::fread(firmware.data(), 1, firmware.size(), file.get()) != firmware.size())
            return false;
        candidate.gd_ = n != 0;
        if (n) candidate.files_.push_back({path, std::move(file), size});
        *this = std::move(candidate);
        return true;
    }

    bool mount(const std::string& path, bool gd, bool strict = false) {
        const auto dot = path.find_last_of('.');
        const auto slash = path.find_last_of('/');
        std::string extension = dot != std::string::npos && (slash == std::string::npos || dot > slash)
                              ? path.substr(dot) : std::string();
        for (auto& c : extension)
            if (c >= 'A' && c <= 'Z')
                c += 'a' - 'A';
        BiosGdromMedia candidate;
        if (!(extension == ".gdi" ? candidate.mount_gdi(path, strict) : !strict && candidate.mount_flat(path, gd)))
            return false;
        *this = std::move(candidate);
        return true;
    }

    template<class Hash> uint64_t identity(Hash hash) const {
        uint64_t value = gd_ | (unsigned(flat_) << 1);
        auto mix = [&](uint64_t word) { value = (value ^ word) * 1099511628211ull; };
        for (const auto& track : tracks_) {
            mix(track.start); mix(track.end); mix(track.control); mix(track.stride); mix(track.file); mix(track.offset);
        }
        for (const auto& file : files_) mix(hash(file.path));
        return value;
    }
    bool gd() const { return gd_; }
    unsigned track_count() const { return tracks_.size(); }
    uint32_t leadout() const { return tracks_.empty() ? 0 : tracks_.back().end; }
    const Track& track(unsigned number) const { return tracks_[number - 1]; }

    unsigned track_at(uint32_t fad) const {
        const auto next = std::upper_bound(tracks_.begin(), tracks_.end(), fad,
            [](uint32_t address, const Track& track) { return address < track.start; });
        return next != tracks_.begin() && fad < std::prev(next)->end ? next - tracks_.begin() : 0;
    }

    bool readable(uint32_t fad, uint32_t sectors) const {
        // Validate the whole request before asserting DMARQ or exposing PIO bytes.
        const uint32_t end = fad + std::max(sectors, 1u);
        while (fad < end) {
            const auto number = track_at(fad);
            if (!number || !track(number).data())
                return false;
            fad = track(number).end;
        }
        return true;
    }

    bool read_audio(uint32_t fad, AudioSector& data) {
        const auto number = track_at(fad);
        if (!number || track(number).data())
            return false;
        // Flat BIOS fixtures advertise a silent low-density audio track.
        // Its file only contains data sectors.
        if (flat_) {
            data.fill(0);
            return true;
        }
        const auto& source = track(number);
        auto* file = files_[source.file].stream.get();
        const auto offset = source.offset + uint64_t(fad - source.start) * raw_size;
        std::clearerr(file);
        return fseeko(file, static_cast<off_t>(offset), SEEK_SET) == 0 &&
               std::fread(data.data(), 1, data.size(), file) == data.size();
    }

    bool read_sector(uint32_t fad, Sector& data) {
        const auto& source = track(track_at(fad));
        auto* file = files_[source.file].stream.get();
        const auto offset = source.offset + uint64_t(fad - source.start) * source.stride;
        std::clearerr(file);
        if (fseeko(file, static_cast<off_t>(offset), SEEK_SET) != 0)
            return false;
        if (source.stride == raw_size) {
            constexpr std::array<uint8_t, 12> sync{0, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 0};
            std::array<uint8_t, 16> header;
            if (std::fread(header.data(), 1, header.size(), file) != header.size() ||
                !std::equal(sync.begin(), sync.end(), header.begin()) || header[15] != 1)
                return false;
        }
        return std::fread(data.data(), 1, data.size(), file) == data.size();
    }
};
