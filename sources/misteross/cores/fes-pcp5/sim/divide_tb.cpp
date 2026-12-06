// SPDX-License-Identifier: MIT
#include "Vpcp5_divide.h"
#include <cstdint>
#include <iostream>
#include <random>
#include <stdexcept>

using Wide = __int128;
static Wide integer(uint64_t value, unsigned bits, bool is_signed) {
    const Wide modulus=Wide(1)<<bits;
    Wide result=Wide(value) & (modulus-1);
    return is_signed && result >= modulus/2 ? result-modulus : result;
}

struct Test {
    Vpcp5_divide rtl;
    unsigned normal=0, exceptions=0;
    void tick() { rtl.clk=0; rtl.eval(); rtl.clk=1; rtl.eval(); }
    void reset() { rtl.reset=1; rtl.start=0; tick(); rtl.reset=0; }
    void run(unsigned size, bool is_signed, uint64_t numerator, uint32_t denominator) {
        const unsigned bits=8<<size;
        const Wide modulus=Wide(1)<<bits;
        const Wide n=integer(numerator,2*bits,is_signed), d=integer(denominator,bits,is_signed);
        const Wide q=d ? n/d : 0, r=d ? n%d : 0;
        const bool fault=!d || (is_signed ? q < -modulus/2 || q >= modulus/2 : q >= modulus);
        rtl.start=1; rtl.width=size; rtl.signed_op=is_signed; rtl.dividend=numerator; rtl.divisor=denominator; tick();
        if (!rtl.busy || rtl.done) throw std::runtime_error("start handshake");
        rtl.start=0; rtl.dividend=~numerator; rtl.divisor=~denominator; rtl.signed_op=!is_signed; rtl.width=0;
        for (unsigned i=0; i<bits+5 && !rtl.done; ++i) tick();
        if (!rtl.done || rtl.busy || bool(rtl.fault)!=fault || (!fault &&
            (rtl.quotient!=uint32_t(q & (modulus-1)) || rtl.remainder!=uint32_t(r & (modulus-1))))) {
            std::cerr<<"size="<<bits<<" signed="<<is_signed<<" numerator="<<numerator<<" divisor="<<denominator<<'\n';
            throw std::runtime_error("divide result");
        }
        fault ? ++exceptions : ++normal;
    }
};

int main() {
    try {
        Test t; t.reset();
        std::mt19937_64 rng(0x4935444956ULL);
        for (unsigned size=0; size<3; ++size) {
            const unsigned bits=8<<size;
            const uint64_t sign=uint64_t(1)<<(bits-1), high_sign=uint64_t(1)<<(2*bits-1);
            for (bool is_signed : {false,true}) {
                for (uint64_t n : {uint64_t(0),sign-1,sign,high_sign,high_sign-1,~uint64_t(0)})
                    for (uint64_t d : {uint64_t(0),uint64_t(1),sign-1,sign,2*sign-1})
                        t.run(size,is_signed,n,uint32_t(d));
                for (unsigned i=0; i<8192; ++i) t.run(size,is_signed,rng(),uint32_t(rng()));
            }
        }
        t.rtl.start=1; t.rtl.width=2; t.rtl.dividend=0xfedcba98; t.rtl.divisor=5; t.tick();
        t.rtl.start=0; for (int i=0;i<8;++i) t.tick();
        t.reset(); if (t.rtl.busy || t.rtl.done) throw std::runtime_error("reset failed to cancel divide");
        t.run(2,true,42,5); t.tick(); if (t.rtl.done) throw std::runtime_error("sticky completion");
        std::cout<<"PASS integer divide: "<<t.normal<<" results, "<<t.exceptions<<" divide errors\n";
    } catch (const std::exception& e) { std::cerr<<e.what()<<'\n';return 1; }
}
