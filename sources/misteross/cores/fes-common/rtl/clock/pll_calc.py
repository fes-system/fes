#!/usr/bin/env python3
"""Rational solver for Agilex 5 integer IOPLL cascading and DPS fractional pull."""
from __future__ import annotations

import argparse
from fractions import Fraction
import math

PFD_MIN_HZ = 10_000_000.0
PFD_MAX_HZ = 325_000_000.0
VCO_MIN_HZ = 600_000_000.0
VCO_MAX_HZ = 2_400_000_000.0
N_MAX = 110
M_MIN, M_MAX = 4, 320
C_MIN, C_MAX = 1, 510


def best_single(target_hz: float, ref_hz: float = 50_000_000.0) -> dict:
    """Return the lowest-error single Agilex 5 integer IOPLL configuration."""
    best = None
    for n in range(1, N_MAX + 1):
        pfd = ref_hz / n
        if not (PFD_MIN_HZ <= pfd <= PFD_MAX_HZ):
            continue
        m_lo = max(M_MIN, math.ceil(VCO_MIN_HZ / pfd))
        m_hi = min(M_MAX, math.floor(VCO_MAX_HZ / pfd))
        for m in range(m_lo, m_hi + 1):
            vco = pfd * m
            c = round(vco / target_hz)
            if not (C_MIN <= c <= C_MAX):
                continue
            fout = vco / c
            err_ppm = (fout - target_hz) / target_hz * 1e6
            cand = (abs(err_ppm), n, m, c, vco, fout, err_ppm)
            if best is None or cand[0] < best[0]:
                best = cand
    if best is None:
        raise ValueError(f"No single IOPLL configuration reaches {target_hz} Hz from {ref_hz} Hz")
    _, n, m, c, vco, fout, err_ppm = best
    return {
        "n": n, "m": m, "c": c,
        "pfd_hz": ref_hz / n, "vco_hz": vco,
        "out_hz": fout, "err_ppm": err_ppm,
    }


def best_cascade(target_hz: float, ref_hz: float = 50_000_000.0,
                 max_c_mid: int = 240, max_n1: int = 5, max_n2: int = 110) -> dict:
    """Return the lowest-error two-stage cascaded Agilex 5 integer IOPLL configuration."""
    # Deduplicate intermediate rational ratios m1/(n1*c_mid) and PFD2 fractions m1/(n1*c_mid*n2).
    seen_mid: dict[tuple[int, int], tuple[int, int, int]] = {}
    for n1 in range(1, max_n1 + 1):
        pfd1 = ref_hz / n1
        if not (PFD_MIN_HZ <= pfd1 <= PFD_MAX_HZ):
            continue
        m1_lo = max(M_MIN, math.ceil(VCO_MIN_HZ / pfd1))
        m1_hi = min(M_MAX, math.floor(VCO_MAX_HZ / pfd1))
        for m1 in range(m1_lo, m1_hi + 1):
            vco1 = pfd1 * m1
            c_mid_lo = max(C_MIN, math.ceil(vco1 / PFD_MAX_HZ))
            c_mid_hi = min(max_c_mid, math.floor(vco1 / PFD_MIN_HZ))
            for c_mid in range(c_mid_lo, c_mid_hi + 1):
                den = n1 * c_mid
                g = math.gcd(m1, den)
                key = (m1 // g, den // g)
                if key not in seen_mid:
                    seen_mid[key] = (n1, m1, c_mid)

    seen_pfd2: dict[tuple[int, int], tuple[int, int, int, int, float]] = {}
    for (rm, rd), (n1, m1, c_mid) in seen_mid.items():
        f_mid = ref_hz * rm / rd
        for n2 in range(1, min(max_n2, math.floor(f_mid / PFD_MIN_HZ)) + 1):
            pfd2 = f_mid / n2
            if not (PFD_MIN_HZ <= pfd2 <= PFD_MAX_HZ):
                continue
            den2 = rd * n2
            g2 = math.gcd(rm, den2)
            k2 = (rm // g2, den2 // g2)
            if k2 not in seen_pfd2:
                seen_pfd2[k2] = (n1, m1, c_mid, n2, pfd2)

    c2_lo = max(C_MIN, math.ceil(VCO_MIN_HZ / target_hz))
    c2_hi = min(C_MAX, math.floor(VCO_MAX_HZ / target_hz))
    best = None
    for n1, m1, c_mid, n2, pfd2 in seen_pfd2.values():
        f_mid = ref_hz * m1 / (n1 * c_mid)
        vco1 = ref_hz * m1 / n1
        for c2 in range(c2_lo, c2_hi + 1):
            m2 = round(c2 * target_hz / pfd2)
            if not (M_MIN <= m2 <= M_MAX):
                continue
            vco2 = pfd2 * m2
            if not (VCO_MIN_HZ <= vco2 <= VCO_MAX_HZ):
                continue
            fout = vco2 / c2
            err_ppm = (fout - target_hz) / target_hz * 1e6
            score = (round(abs(err_ppm), 9), n1, n2, c_mid)
            if best is None or score < best[0]:
                best = (score, n1, m1, c_mid, f_mid, vco1, n2, m2, c2, vco2, fout, err_ppm)
                if abs(err_ppm) < 1e-6:
                    break
        if best is not None and abs(best[11]) < 1e-6:
            break
    if best is None:
        raise ValueError(f"No cascaded IOPLL configuration reaches {target_hz} Hz from {ref_hz} Hz")
    _, n1, m1, c_mid, f_mid, vco1, n2, m2, c2, vco2, fout, err_ppm = best
    return {
        "n1": n1, "m1": m1, "c_mid": c_mid, "mid_hz": f_mid, "vco1_hz": vco1,
        "n2": n2, "m2": m2, "c2": c2, "vco2_hz": vco2,
        "out_hz": fout, "err_ppm": err_ppm,
    }


def dps_params(target_hz: int | float, vco_hz: int | float, c_div: int,
               ctrl_hz: int | float, max_den: int = (1 << 24)) -> dict:
    """Compute exact or bounded rational Bresenham (step_num, step_den, updn) for DPS pulling.

    For f_base = vco_hz / c_div:
      1 / f_target - 1 / f_base = (+1 or -1) * (r_step / r_ctrl) * (1 / (8 * vco_hz)) * (ctrl_hz / ...)
    More precisely, the average output frequency with r_step = (ctrl_hz * step_num / step_den)
    1/8-VCO-period shifts per second satisfies:
      f_base > target_hz (delay, updn=0): r_step = 8 * vco_hz * (f_base - target_hz) / target_hz
      f_base < target_hz (advance, updn=1): r_step = 8 * vco_hz * (target_hz - f_base) / target_hz
    """
    vco_frac = Fraction(vco_hz)
    target_frac = Fraction(target_hz)
    ctrl_frac = Fraction(ctrl_hz)
    f_base = vco_frac / c_div
    if f_base == target_frac:
        return {"updn": 0, "step_num": 0, "step_den": 1,
                "step_rate_hz": 0.0, "achieved_hz": float(f_base), "err_ppm": 0.0}
    updn = 1 if f_base < target_frac else 0
    r_step = 8 * vco_frac * abs(f_base - target_frac) / target_frac
    ratio = r_step / ctrl_frac
    if ratio >= 1:
        raise ValueError(f"Required step rate {float(r_step):.1f} Hz exceeds ctrl_hz {float(ctrl_frac):.1f} Hz")
    approx = ratio.limit_denominator(max_den)
    actual_r_step = ctrl_frac * approx
    # f_out = f_base / (1 +/- actual_r_step / (8 * vco))
    sign = Fraction(-1) if updn else Fraction(1)
    achieved = f_base / (1 + sign * actual_r_step / (8 * vco_frac))
    err_ppm = float((achieved - target_frac) / target_frac) * 1e6
    return {
        "updn": updn,
        "step_num": approx.numerator,
        "step_den": approx.denominator,
        "step_rate_hz": float(actual_r_step),
        "step_ps": 1e12 / (8.0 * float(vco_frac)),
        "achieved_hz": float(achieved),
        "err_ppm": err_ppm,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target-hz", type=float, required=True)
    parser.add_argument("--ref-hz", type=float, default=50_000_000.0)
    parser.add_argument("--ctrl-hz", type=float, default=51_000_000.0)
    args = parser.parse_args(argv)
    single = best_single(args.target_hz, args.ref_hz)
    casc = best_cascade(args.target_hz, args.ref_hz)
    dps = dps_params(int(round(args.target_hz)), int(round(single["vco_hz"])), single["c"], int(round(args.ctrl_hz)))
    print("Single:", single)
    print("Cascade:", casc)
    print("DPS:", dps)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
