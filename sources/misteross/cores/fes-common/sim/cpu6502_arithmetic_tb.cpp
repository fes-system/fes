// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vcpu6502_alu.h"
#include <cstdio>

static int packed(int value) {
    return (value / 10) * 16 + value % 10;
}

int main() {
    Vcpu6502_alu alu;
    unsigned cases = 0;
    for (int decimal : {0, 1})
    for (int sub : {0, 1})
    for (int carry : {0, 1})
    for (int x = 0; x < (decimal ? 100 : 256); ++x)
    for (int y = 0; y < (decimal ? 100 : 256); ++y) {
        const int a = decimal ? packed(x) : x;
        const int b = decimal ? packed(y) : y;
        const int value = sub ? x-y-1+carry : x+y+carry;
        const int expected = decimal ? packed((value+100)%100) : value & 255;
        const int binary = sub ? a-b-1+carry : a+b+carry;
        // NMOS ADC sees the low BCD adjustment before sampling N and V.
        const int flags = decimal && !sub && x%10+y%10+carry >= 10 ? binary+6 : binary;
        const bool overflow = ((a ^ flags) & (a ^ (sub ? b : ~b)) & 128) != 0;
        alu.a = a;
        alu.b = b;
        alu.decimal_mode = decimal;
        alu.subtract = sub;
        alu.carry = carry;
        alu.eval();
        if (alu.result != expected || alu.c != (sub ? value >= 0 : value >= (decimal ? 100 : 256))
            || alu.z != ((binary & 255) == 0) || alu.n != ((flags & 128) != 0)
            || alu.v != overflow) {
            std::printf("Arithmetic mismatch A=%02x B=%02x C=%d D=%d sub=%d\n", a,b,carry,decimal,sub);
            return 1;
        }
        ++cases;
    }
    std::printf("6502 ADC/SBC passed %u binary and valid BCD cases\n", cases);
}
