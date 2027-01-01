// Independent, untimed pixel check for the supported FBI subset. Recompute
// each sample from the vertices and gradients directly with binary fractions.
// No incremental plane walkers, beat packing or simulation signals here.
#include "bench.hpp"
#include <cmath>
#include <iostream>
#include <cstring>

namespace {
struct Point {
    double x, y;
};

struct Plane {
    double start, dx, dy;
};

double parameter(uint32_t data, bool fp, int fraction) {
    double scale = 1 << fraction;
    if (fp) {
        float value;
        static_assert(sizeof(value) == sizeof(data));
        std::memcpy(&value, &data, sizeof(value));
        return std::trunc(value * scale) / scale;
    }
    if (fraction == 18) return int32_t(data) / scale;
    int modulus = fraction == 4 ? 65536 : 16777216;
    int raw = data & (modulus - 1);
    return (raw >= modulus/2 ? raw - modulus : raw) / scale;
}

bool inside(Point p, Point a, Point b) {
    double cross = (b.x-a.x)*(p.y-a.y) - (b.y-a.y)*(p.x-a.x);
    if (cross != 0) return cross > 0;
    return a.y == b.y ? a.x < b.x : a.y > b.y;
}

constexpr int bayer[4][4] = {
    {0, 8, 2, 10}, {12, 4, 14, 6}, {3, 11, 1, 9}, {15, 7, 13, 5}
};

uint16_t pack(uint32_t colour, int x, int y, bool dither) {
    auto channel = [&](int shift, int bits) {
        int component = (colour >> shift) & 255;
        if (dither) {
            unsigned q = component*(1u<<(bits-4)) + bayer[y%4][x%4];
            return int(q - (component>>4) + (component>>(12-bits))) / 16;
        }
        return component >> (8-bits);
    };
    return channel(16, 5)*2048 + channel(8, 6)*32 + channel(0, 5);
}

struct Reference {
    Memory image = Memory(fb_words, untouched);
    Textures texture = Textures(bank, 0xa5);
    unsigned pixels = 0, front = 0, uploads = 0;
    Point v[3]{};
    Plane rgb[3]{}, st[2]{}, z{}, reciprocal{}, opacity{}, tex_w{};
    uint32_t ncc[24]{};
    uint32_t palette[256]{};
    uint32_t regs[256]{};
    uint32_t mode_t = 0, lod = 0, base = 0;

    bool sense = false;
    bool alpha_pair() const { return ((mode_t >> 8) & 15) == 11 || ((mode_t >> 8) & 15) == 14; }
    bool packed() const { return ((mode_t >> 8) & 15) == 10 || alpha_pair(); }

    unsigned address(unsigned level, int x, int y) const {
        int w = 256, h = 256;
        ((lod & (1<<20)) ? h : w) >>= (lod >> 21) & 3;
        unsigned offset = base * 8;
        while (level--) {
            offset += std::max(4,w*h*(packed()?2:1));
            w = std::max(1,w/2);
            h = std::max(1,h/2);
        }
        x = mode_t & 64 ? std::clamp(x, 0, w-1) : x & (w-1);
        y = mode_t & 128 ? std::clamp(y, 0, h-1) : y & (h-1);
        return (offset + (y*w + x)*(packed()?2:1)) % bank;
    }

    int sample(double u, double v, unsigned shift=0) const {
        auto lookup = [&](unsigned addr) -> int {
            auto i = texture[addr];
            if (((mode_t>>8)&15)==1) {
                auto table = ncc + ((mode_t & 32) ? 12 : 0);
                int y = (table[i>>6] >> (8*((i>>4)&3))) & 255;
                auto delta = [&](int pos) {
                    return int(((table[pos] >> (9*(shift/8))) + 256) & 511)-256;
                };
                return std::clamp(y+delta(4+((i>>2)&3))+delta(8+(i&3)),0,255);
            }
            if (alpha_pair()) {
                int upper = texture[addr+1];
                if (((mode_t >> 8)&15) == 14)
                    return shift == 24 ? upper : (palette[i] >> shift) & 255;
                if (shift == 24) return upper >= 128 ? 255 : 0;
                int c = ((i + upper*256) >> (5*(shift/8))) & 31;
                return c*8+c/4;
            }
            if (packed()) {
                unsigned word = i | (texture[addr+1]<<8);
                unsigned bits = shift==8 ? 6 : 5;
                unsigned c = (word >> (shift==16 ? 11 : shift==8 ? 5 : 0)) & ((1<<bits)-1);
                return (c << (8-bits)) | (c >> (2*bits-8));
            }
            return ((mode_t >> 8) & 15) == 5 ? (palette[i] >> shift) & 255 : i;
        };
        unsigned level = (lod >> 2) & 15;
        double q = 1.;
        unsigned format = (mode_t >> 8) & 15;
        if ((mode_t&1) && (format==1 || format==3 || format==5 || alpha_pair())) {
            q = tex_w.start + tex_w.dx*u + tex_w.dy*v;
            double gradient = std::max({std::abs(st[0].dx), std::abs(st[0].dy),
                                         std::abs(st[1].dx), std::abs(st[1].dy)});
            while (level < ((lod>>8)&15) && gradient >= std::ldexp(q,level+1)) ++level;
        }
        auto coordinate = [&](Plane p) {
            return q<=0 ? 0. : (p.start + p.dx*u + p.dy*v) / (q * (1 << level));
        };
        double s = coordinate(st[0]), t = coordinate(st[1]);
        if (!(mode_t & 2)) return lookup(address(level, std::floor(s), std::floor(t)));
        s -= .5;
        t -= .5;
        int x = std::floor(s), y = std::floor(t);
        int a = (s-x) * 16, b = (t-y) * 16;
        if (!alpha_pair()) {
            int sum = 0;
            for (int j=0;j<2;j++) for (int i=0;i<2;i++)
                sum += lookup(address(level,x+i,y+j)) * (i ? a : 16-a) * (j ? b : 16-b);
            return sum / 256;
        }
        auto horizontal = [&](int row) {
            int l=lookup(address(level,x,row)), r=lookup(address(level,x+1,row));
            return (l*(16-a)+r*a) / 16;
        };
        return (horizontal(y)*(16-b)+horizontal(y+1)*b) / 16;
    }

    uint32_t blend_rgb(unsigned colour, int alpha, unsigned old, int x, int y) const {
        unsigned result=0;
        for (int shift : {0,8,16}) {
            int bits=shift==8 ? 6 : 5;
            int dest=(old >> (shift==16 ? 11 : shift==8 ? 5 : 0)) & ((1<<bits)-1);
            int bg=dest << (8-bits);
            if ((regs[0x110/4] & 0x80100)==0x80100) bg+=((15-bayer[y%4][x%4])>>(bits-4));
            int fg=(colour>>shift)&255;
            int factors = (regs[0x10c/4] >> 8) & 255;
            bool paired = alpha_pair() || regs[0x108/4]==9;
            if (!paired && factors!=0x10) {
                bg=(dest << (8-bits)) + (dest >> (2*bits-8));
                if ((regs[0x110/4]&0x80100)==0x80100) bg-=bayer[y%4][x%4]>>(bits-4);
                bg=std::max(0,bg);
            }
            int c = factors==0x10 ? bg*(alpha+1)/256 :
                    factors==0x44 ? std::min(255,fg+bg) : factors==2 ? fg*(bg+1)/256 :
                    !paired ? (fg*(alpha+1)+bg*(256-alpha))/256 :
                    std::min(255,fg*(alpha+1)/256 + bg*(256-alpha)/256);
            result |= c<<shift;
        }
        return result;
    }

    void draw(bool fill, bool reverse) {
        const auto mode = regs[0x110/4], path = regs[0x104/4];
        const unsigned buffer = front ^ ((mode >> 14) & 1);
        int x0 = 0, y0 = 0, x1 = width, y1 = height;
        if (fill || (mode & 1)) {
            x0 = (regs[0x118/4] >> 16) & 1023;
            y0 = (regs[0x11c/4] >> 16) & 1023;
            x1 = std::min<int>(x1, regs[0x118/4] & 1023);
            y1 = std::min<int>(y1, regs[0x11c/4] & 1023);
        }
        bool reverse_y = mode & 0x20000;
        if (reverse_y) {
            int y = y0;
            y0 = height-y1;
            y1 = height-std::min<int>(height,y);
        }
        const auto a = v[0], b = v[reverse ? 2 : 1], c = v[reverse ? 1 : 2];
        if (!fill) {
            x0 = std::max<int>(x0, std::floor(std::min({a.x, b.x, c.x})));
            y0 = std::max<int>(y0, std::floor(std::min({a.y, b.y, c.y})));
            x1 = std::min<int>(x1, std::ceil(std::max({a.x, b.x, c.x})));
            y1 = std::min<int>(y1, std::ceil(std::max({a.y, b.y, c.y})));
        }
        for (int y = y0; y < y1; ++y) {
            for (int x = x0; x < x1; ++x) {
                Point p{x + .5, y + .5};
                if (!fill && !(inside(p,a,b) && inside(p,b,c) && inside(p,c,a))) continue;
                unsigned i = (reverse_y ? height-1-y : y) * width + x;
                if (fill && (mode & 0x400)) {
                    image[2*surface+i] = regs[0x130/4];
                    ++pixels;
                }
                if (!fill && (mode & 2)) {
                    unsigned other = regs[0x148/4] & 0xffffff;
                    if ((path & 3) == 1) {
                        double u = path & (1<<26) ? p.x-a.x : x-std::floor(a.x);
                        double w = path & (1<<26) ? p.y-a.y : y-std::floor(a.y);
                        other = 0;
                        for (unsigned shift : {0,8,16}) other |= sample(u,w,shift)<<shift;
                    }
                    if (other == (regs[0x134/4]&0xffffff)) continue;
                }
                if (!fill && (mode & 16)) {
                    double dx = path & (1<<26) ? p.x-a.x : x-std::floor(a.x);
                    double dy = path & (1<<26) ? p.y-a.y : y-std::floor(a.y);
                    int incoming = std::clamp(z.start+dx*z.dx+dy*z.dy, 0., 65535.);
                    if (mode & 8) {
                        double q = reciprocal.start + dx*reciprocal.dx + dy*reciprocal.dy;
                        if (q<0 || q>=1) incoming=0;
                        else if (q<1./65536) incoming=65535;
                        else {
                            int e;
                            double f=std::frexp(q,&e);
                            incoming = std::min(65535,-e*4096 + 8192 - int(f*8192));
                        }
                    }
                    if (mode & 0x10000)
                        incoming = std::clamp(incoming + int(int16_t(regs[0x130/4])), 0, 65535);
                    auto& stored = image[2*surface+i];
                    bool pass[] = {false, incoming<stored, incoming==stored, incoming<=stored,
                                   incoming>stored, incoming!=stored, incoming>=stored, true};
                    if (!pass[(mode>>5)&7]) continue;
                    if (mode & 0x400) {
                        stored = incoming;
                        ++pixels;
                    }
                }
                if (!(mode & 0x200)) continue;
                bool use_color1 = fill || (path & 0x1ff03) == 2;
                uint32_t colour = regs[(use_color1 ? 0x148 : 0x144)/4];
                if (!fill && (path == 0x0702411a || path == 0x0502413a || path == 0x0c004136)) {
                    // RGB is the local constant. Resolve interpolated fog
                    // independently of the blend factor and alpha inverter.
                    const double u = p.x-a.x, w = p.y-a.y;
                    int amount = std::clamp(opacity.start+u*opacity.dx+w*opacity.dy,0.,255.);
                    int alpha = path & 0x20 ? regs[0x144/4] >> 24 : amount;
                    if (path & (1<<25)) alpha ^= 255;
                    if (regs[0x108/4]==9) {
                        colour = 0;
                        for (unsigned shift : {0,8,16}) {
                            int src = (regs[0x144/4]>>shift)&255;
                            int fog = (regs[0x12c/4]>>shift)&255;
                            colour |= ((src*(255-amount)+fog*(1+amount))/256)<<shift;
                        }
                    }
                    if (regs[0x10c/4] & 16) {
                        if (!alpha && ((regs[0x10c/4]>>8)&255)==0x51) continue;
                        colour = blend_rgb(colour,alpha,image[buffer*surface+i],x,y);
                    }
                } else if (!use_color1 && (path & 0x4010) == 0x4010 && (regs[0x10c/4] & 16)) {
                    int alpha = regs[0x144/4] >> 24;
                    if (!alpha && ((regs[0x10c/4]>>8)&255)==0x51) continue;
                    colour = blend_rgb(colour,alpha,image[buffer*surface+i],x,y);
                } else if (!use_color1 && (path & 0x4010) != 0x4010) {
                    const bool adjust = path & (1 << 26);
                    double u = adjust ? p.x - a.x : x - std::floor(a.x);
                    double w = adjust ? p.y - a.y : y - std::floor(a.y);
                    if (path & (1<<27)) {
                        if (sense && (path & 0x1ffff)==1) colour = 1;
                        else if (((mode_t>>8)&15)!=2) {
                            colour = 0;
                            for (unsigned shift : {0,8,16}) {
                                int c = sample(u,w,shift);
                                if (path & 0x400) {
                                    auto plane = rgb[2-shift/8];
                                    int local = path&16 ? (regs[0x144/4]>>shift)&255 :
                                        int(std::clamp(plane.start+u*plane.dx+w*plane.dy,0.,255.));
                                    c = c*(1+local)/256;
                                }
                                if (regs[0x108/4]==9) {
                                    int weight = 1 + int(std::clamp(opacity.start+u*opacity.dx+w*opacity.dy,0.,255.));
                                    int fog = (regs[0x12c/4]>>shift)&255;
                                    c = (fog*weight + c*(256-weight))/256;
                                }
                                colour |= c << shift;
                            }
                            if (regs[0x10c/4] & 16) {
                                int alpha = alpha_pair() ? sample(u,w,24) :
                                    path&0x20 ? int(regs[0x144/4] >> 24) : path&0x1000000 ? int(std::clamp(opacity.start+u*opacity.dx+w*opacity.dy,0.,255.)) : 255;
                                if (((regs[0x10c/4]>>8)&255)==0x51 && !alpha) continue;
                                colour = blend_rgb(colour,alpha,image[buffer*surface+i],x,y);
                            }
                        } else {
                            int alpha = sample(u,w);
                            colour = 0;
                            for (unsigned shift : {0,8,16}) {
                                int c = alpha;
                                if (path & 0x400) c = c*(1+((regs[0x144/4]>>shift)&255))/256;
                                colour |= c << shift;
                            }
                            if (regs[0x10c/4]&16) {
                                if (!alpha && ((regs[0x10c/4]>>8)&255)==0x51) continue;
                                colour = blend_rgb(colour,alpha,image[buffer*surface+i],x,y);
                            }
                        }
                    } else {
                        colour = 0;
                        for (auto plane : rgb) {
                            auto level = plane.start + u*plane.dx + w*plane.dy;
                            colour = colour * 256 + unsigned(std::clamp(level, 0., 255.));
                        }
                        if (regs[0x10c/4] & 16) {
                            int alpha = std::clamp(opacity.start+u*opacity.dx+w*opacity.dy,0.,255.);
                            if (!alpha && ((regs[0x10c/4]>>8)&255)==0x51) continue;
                            colour = blend_rgb(colour,alpha,image[buffer*surface+i],x,y);
                        }
                    }
                }
                image[buffer*surface+i] = pack(colour, x, y, mode & 0x100);
                ++pixels;
            }
        }
    }

    void write(Write w) {
        if (w.addr >> 21 == 4) {
            int x = ((w.addr & 511) >> ((mode_t >> 31) ? 0 : 1)) & ~3;
            int y = (w.addr >> 9) & 255;
            unsigned level = (w.addr >> 17) & 15;
            if (packed()) x = (w.addr & 511) >> 1;
            unsigned width = std::max(1,256 >> (level + ((lod & (1<<20)) ? 0 : (lod>>21)&3)));
            // Independent, byte-addressed walk for raw paired 16-bit uploads.
            unsigned format = (mode_t >> 8) & 15;
            if (format == 11 || format == 14) {
                unsigned top_w=256, top_h=256;
                if (lod & (1u<<20)) top_h >>= (lod>>21)&3;
                else top_w >>= (lod>>21)&3;
                unsigned byte = base*8;
                for (unsigned j=0;j<level;++j) {
                    unsigned count=std::max(1u,top_w>>j)*std::max(1u,top_h>>j);
                    byte+=2*std::max(4u,count);
                }
                unsigned index = unsigned(y)*width + ((w.addr & 511)/2);
                check(level<=7 && width>=2 && index+1<width*std::max(1u,top_h>>level),
                      "reference pair outside mip level");
                for(unsigned j=0;j<4;++j)
                    texture[(byte+2*index+j)%bank]=w.data>>(8*j);
                ++uploads;
                return;
            }
            unsigned dst = address(level,x,y);
            for (unsigned i = 0; i < std::min(4u,width*(packed()?2:1)); ++i)
                texture[dst+i] = w.data >> (8*i);
            ++uploads;
            return;
        }
        if (w.addr >= 0x400000 && w.addr < 0x800000) {
            unsigned pixel = (w.addr - 0x400000) / 2;
            unsigned buffer = front ^ ((regs[0x114/4] >> 4) & 1);
            bool depth = (regs[0x114/4] & 15) == 15;
            unsigned tiles = (regs[0x214/4] >> 4) & 15;
            unsigned pitch = depth && tiles == 13 ? 13*64 : width;
            unsigned i = (depth ? 2 : buffer)*surface + pixel/1024*pitch + pixel%1024;
            auto convert = [&](uint16_t p, unsigned lane) -> uint16_t {
                if (depth || !(regs[0x110/4]&0x100)) return p;
                int r=p>>11, g=(p>>5)&63, b=p&31;
                return pack((((r<<3)|(r>>2))<<16) | (((g<<2)|(g>>4))<<8) | (b<<3) | (b>>2),
                            pixel%1024+lane,pixel/1024,true);
            };
            if (w.halves&1) { image.at(i) = convert(w.data,0); ++pixels; }
            if (w.halves&2) { image.at(i+1) = convert(w.data>>16,1); ++pixels; }
            return;
        }
        if (w.addr >= 0x400000) return;
        unsigned chips = (w.addr >> 10) & 15;
        bool fbi = !chips || (chips & 1), tmu = !chips || (chips & 2);
        unsigned r = w.addr & 0x3ff;
        if (tmu && r>=0x334 && r<=0x350 && (w.data>>31))
            palette[((w.data>>23)&254) + ((r-0x334)/4)%2] = w.data & 0xffffff;
        else if (tmu && r>=0x324 && r<=0x380) ncc[(r-0x324)/4]=w.data;
        if (tmu && r == 0x320) sense = w.data & (1<<18);
        if (tmu && r == 0x300) mode_t = w.data;
        if (tmu && r == 0x304) lod = w.data;
        if (tmu && r == 0x30c) base = w.data;
        if (fbi) {
            regs[r/4] = w.data;
            if (r == 0x128) front ^= 1;
            if (r == 0x124) draw(true, false);
            if (r == 0x80 || r == 0x100) draw(false, w.data >> 31);
        }
        if (r < 8 || r >= 0x100 || (r >= 0x80 && r < 0x88)) return;
        unsigned offset = (r % 128)/4;
        if (offset < 8) {
            if (!fbi) return;
            Point& p = v[(offset-2)/2];
            (offset % 2 ? p.y : p.x) = r>=128 && (w.data>>16)==0x4900 ?
                parameter(w.data,false,4) : parameter(w.data, r >= 128, 4);
            return;
        }
        bool grouped = (w.addr & 0x200000) && (regs[0x21c/4] & 1);
        unsigned index = offset - 8;
        unsigned channel = grouped ? index/3 : index%8;
        unsigned field = grouped ? index%3 : index/8;
        bool is_st = tmu && (channel == 5 || channel == 6);
        if (channel==7 && tmu) {
            double q = r<128 ? int32_t(w.data)/1073741824. : parameter(w.data,true,30);
            (field==0 ? tex_w.start : field==1 ? tex_w.dx : tex_w.dy) = q;
        }
        if (!is_st && (!fbi || (channel>4 && channel!=7))) return;
        Plane& plane = is_st ? st[channel-5] : channel==7 ? reciprocal : channel==4 ? opacity :
                       channel==3 ? z : rgb[channel];
        double value = channel==7 ? (r<128 ? int32_t(w.data)/1073741824. : parameter(w.data,true,30)) :
                       channel==3 && r<128 ? int32_t(w.data)/4096. :
                       parameter(w.data, r >= 128, is_st ? 18 : 12);
        if (channel<=4 && channel!=3 && r>=128)
            value -= 4096.*std::floor((value+2048.)/4096.);
        if (field == 0) plane.start = value;
        if (field == 1) plane.dx = value;
        if (field == 2) plane.dy = value;
    }
};
}

static void compare(const Reference& model, const Bench& b) {
    for (unsigned i = 0; i < model.image.size(); ++i) {
        if (model.image[i] != b.ram.fb[i])
            throw std::runtime_error("surface " + std::to_string(i/surface) + " at (" +
                std::to_string(i%width) + "," + std::to_string((i%surface)/width) +
                ") expected " + hexword(model.image[i]) + ", got " + hexword(b.ram.fb[i]));
    }
    check(model.pixels == b.ram.pixels && b.front() == model.front, "pixel count or displayed buffer");
    check(model.texture == b.ram.texture && model.uploads == b.uploads, "texture data or upload count");
}

void verify_pixels(const Stream& stream, const Bench& b) {
    Reference model;
    for (auto w : stream) model.write(w);
    compare(model,b);
}

// At swap issue the previous draw and all AXI responses have drained.
// Compare both colour buffers, depth and TMU storage before any reuse.
void replay_bar(const Stream& stream, Bench& b, bool stress) {
    Reference model;
    size_t cursor = 0;
    uint64_t cycles = 0;
    unsigned textures = 0, destinations = 0, pixels = 0;
    auto checkpoint = [&] {
        while (cursor < b.issued) model.write(stream.at(cursor++));
        try {
            compare(model,b);
        } catch (const std::exception& e) {
            throw std::runtime_error("after " + std::to_string(cursor) + " writes: " + e.what());
        }
        if (cursor < stream.size() && stream[cursor].addr < 0x400000 &&
            (stream[cursor].addr & 1023)==0x128) {
            uint64_t signature = 14695981039346656037ull;
            for (unsigned i=0;i<surface;i++)
                signature=(signature ^ b.ram.fb[(model.front^1)*surface+i])*1099511628211ull;
            std::cerr << "FRAME " << (stress ? "stalled " : "baseline ") << (cursor+1)
                      << " " << signature << std::endl;
        }
        std::cerr << (stress ? "stalled" : "baseline") << " checked writes=" << cursor
                  << " cycles=" << b.cycles << " interval=" << b.cycles-cycles
                  << " tex_reads=" << b.ram.tex_reads-textures
                  << " dst_reads=" << b.ram.dst_reads-destinations
                  << " pixel_writes=" << b.ram.pixels-pixels
                  << " fast_pairs=" << b.dut.fast_pairs << " pairs=" << b.dut.pair_count << " reused=" << b.dut.reuse_count
                  << " empty=" << b.dut.empty_count << "\n";
        cycles = b.cycles;
        textures = b.ram.tex_reads;
        destinations = b.ram.dst_reads;
        pixels = b.ram.pixels;
    };
    b.before_swap = checkpoint;
    b.run(stream,stress);
    b.before_swap = {};
    b.require_success(stream);
    checkpoint();
}
