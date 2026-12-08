// Included only by the P5 Quake system bench. The guest owns every disk
// write and the ordinary mailbox/keyboard paths. The host reads a private
// image between simulated clock edges to observe FAT files using mtools.
std::unique_ptr<FILE, decltype(&std::fclose)> quake_disk{nullptr, &std::fclose};
uint64_t quake_next=0, quake_window_start=0, quake_energy=0;
uint32_t quake_samples=0, quake_sample_counter=0, quake_window_dma=0;
uint8_t quake_window_mode=0;
bool quake_audio_enabled=false;

void quake_open() {
    const char *path=std::getenv("FES_PCP5_QUAKE_DISK_OUT");
    if (path) quake_disk.reset(std::fopen(path,"wbx"));
    if (!quake_disk)
        throw std::runtime_error("quake bench requires a fresh, exclusive disk output");
    if (std::fwrite(image.data(),1,image.size(),quake_disk.get())!=image.size())
        throw std::runtime_error("could not initialize the private Quake disk");
    quake_next=clock_hz;
}

void quake_sync() {
    // The DE25 window holds one ATA transfer sector. Keep the Stop baseline
    // and dirty bitmap intact, including chunks the guest later restores.
    for (size_t chunk = 0; chunk < paged_dirty.size(); ++chunk) {
        if (!paged_dirty[chunk]) continue;
        const size_t offset = chunk * CHUNK;
        const size_t n = std::min<size_t>(CHUNK, paged_image.size() - offset);
        if (std::fseek(quake_disk.get(), long(offset), SEEK_SET) ||
            std::fwrite(paged_image.data() + offset, 1, n, quake_disk.get()) != n)
            throw std::runtime_error("failed writing the guest disk");
    }
    if (std::fflush(quake_disk.get())) throw std::runtime_error("failed flushing the guest disk");
}

void quake_audio() {
    if (!quake_audio_enabled) return;
    const uint32_t count=uint32_t(status(4)>>32);
    if (count==quake_sample_counter) return;
    quake_sample_counter=count;
    if (!quake_samples) {
        quake_window_start=cycles;
        quake_window_dma=uint32_t(status(5));
        quake_window_mode=window.byte(pc386::GUEST_OFFSET+0x449);
    }
    const int32_t pcm=int16_t(top.sample);
    quake_energy+=uint64_t(pcm*pcm);
    if (++quake_samples==4800) {
        std::printf("QUAKE-PCM %llu %llu %u %llu %u %u\n", (unsigned long long)quake_window_start,
                    (unsigned long long)cycles,uint32_t(status(5))-quake_window_dma,(unsigned long long)quake_energy,
                    unsigned(quake_window_mode),unsigned(window.byte(pc386::GUEST_OFFSET+0x449)));
        quake_energy=0;
        quake_samples=0;
    }
}

void quake_poll() {
    quake_next=cycles+clock_hz/4;
    const uint64_t pc=status(1);
    std::printf("QUAKE-PC %04x:%08x retired=%u\n",unsigned(pc&0xffff),unsigned(pc>>32),unsigned(status(0)>>32));
    quake_sync();
    if (debug_seen(" DPMI")) {
        quake_audio_enabled=true;
        save_raster(std::getenv("FES_PCP5_QUAKE_LIVE_FRAME"));
    }
    std::printf("QUAKE-POLL %llu %u\n",(unsigned long long)cycles,uint32_t(status(5)));
    char line[32]{};
    if (!std::fgets(line,sizeof(line),stdin)) throw std::runtime_error("Quake controller disconnected");
    const std::string action(line);
    if (action=="WAIT\n") return;
    if (action=="QUIT\n") {
        // Discard a partial command or confirmation before each attempt.
        for (int i=0;i<5;i++) if (!tap(0x2a,false)) return; // HID Backspace
        if (type("quit\n") && run_until(0.25)) type("y");
    } else if (action=="MENU_QUIT\n") {
        // Original Quake intercepts console keys during playback. Its main
        // menu opens on Escape, and Up wraps from its first item to Quit.
        for (const uint8_t usage : {0x29, 0x52, 0x28, 0x1c}) {
            if (!tap(usage,false) || !run_until(0.75)) return;
        }
    } else if (action=="FINISH_DOS\n") {
        if (!debug_seen(" EXIT")) throw std::runtime_error("missing guest return to DOS");
        const std::string dos_prompt = R"(C:\MARKS\QUAKES>)";
        if (!run_until(2, [&] { return last_row() == dos_prompt; })) {
            if (reason.empty()) reason="missing-dos-prompt";
            return;
        }
        std::printf("QUAKE-DOS-PROMPT %llu %s\n",(unsigned long long)cycles,dos_prompt.c_str());
        reason="quake-finished";
    } else if (action=="FINISH\n") {
        if (!debug_seen(" EXIT")) throw std::runtime_error("missing guest return to DOS");
        reason="quake-finished";
    } else {
        throw std::runtime_error("unknown Quake controller action");
    }
}


void quake_frontier() {
    const uint64_t pc=status(1);
    const uint32_t cs=uint32_t(pc&0xffff), ip=uint32_t(pc>>32);
    // This address interpretation is valid for real-mode conventional RAM.
    // A protected-mode offset requires the CPU's descriptor and page tables.
    if (ip>0xffff || (cs<<4)+ip+16>0xa0000) return;
    const uint32_t addr=(cs<<4)+ip;
    std::printf("QUAKE-REAL-ADDRESS %05x ",addr);
    for (unsigned i=0;i<16;++i) std::printf("%02x",unsigned(window.byte(pc386::GUEST_OFFSET+addr+i)));
    std::puts("");
}
