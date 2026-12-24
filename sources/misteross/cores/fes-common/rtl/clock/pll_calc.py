#!/usr/bin/env python3
"""Rational solver for Agilex 5 integer IOPLL cascading and DPS fractional pull."""
from __future__ import annotations

import argparse
from fractions import Fraction
import functools
import math

PFD_MIN_HZ = 10_000_000.0
PFD_MAX_HZ = 325_000_000.0
VCO_MIN_HZ = 600_000_000.0
VCO_MAX_HZ = 2_400_000_000.0
VCO_MAX_SG4_HZ = 1_600_000_000.0
N_MAX = 110
M_MIN, M_MAX = 4, 320
C_MIN, C_MAX = 1, 510


def _eval_targets(vco_hz: float, targets_hz: list[float] | tuple[float, ...]):
    """Compute per-output integer C dividers and ppm errors for a fixed VCO."""
    c_divs, outs, errs = [], [], []
    for target in targets_hz:
        c = max(C_MIN, min(C_MAX, round(vco_hz / target)))
        fout = vco_hz / c
        c_divs.append(c)
        outs.append(fout)
        errs.append((fout - target) / target * 1e6)
    max_err = max(abs(e) for e in errs)
    mean_err = sum(abs(e) for e in errs) / len(errs)
    return c_divs, outs, errs, max_err, mean_err


def best_single_multi(targets_hz: list[float] | tuple[float, ...],
                      ref_hz: float = 50_000_000.0,
                      vco_max_hz: float = VCO_MAX_SG4_HZ) -> dict:
    """Return the lowest-error single integer Agilex 5 IOPLL for one or more outputs."""
    targets = tuple(float(t) for t in targets_hz)
    if not targets:
        raise ValueError("best_single_multi requires at least one target frequency")
    best = None
    for n in range(1, N_MAX + 1):
        pfd = ref_hz / n
        if not (PFD_MIN_HZ <= pfd <= PFD_MAX_HZ):
            continue
        m_lo = max(M_MIN, math.ceil(VCO_MIN_HZ / pfd))
        m_hi = min(M_MAX, math.floor(vco_max_hz / pfd))
        for m in range(m_lo, m_hi + 1):
            vco = pfd * m
            c_divs, outs, errs, max_err, mean_err = _eval_targets(vco, targets)
            score = (round(max_err, 9), round(mean_err, 9), n, m)
            if best is None or score < best[0]:
                best = (score, n, m, vco, c_divs, outs, errs, max_err)
    if best is None:
        raise ValueError(f"No single IOPLL configuration reaches {targets} Hz from {ref_hz} Hz")
    _, n, m, vco, c_divs, outs, errs, max_err = best
    return {
        "n": n, "m": m, "pfd_hz": ref_hz / n, "vco_hz": vco,
        "c_divs": c_divs, "out_hz": outs, "err_ppm": errs, "max_err_ppm": max_err,
    }


def _anchor_counters(anchor, vco_max_hz):
    return range(max(C_MIN, math.ceil(VCO_MIN_HZ / anchor)), min(C_MAX, math.floor(vco_max_hz / anchor)) + 1)


def _best_single_from(targets, ref_hz, vco_max_hz, anchor_c=None):
    """best_single_multi's search, anchored on the fastest output so it stays
    cheap enough to run for every candidate reference. anchor_c fixes that
    output's C counter."""
    anchor = max(targets)
    best = None
    for n in range(1, N_MAX + 1):
        pfd = ref_hz / n
        if pfd < PFD_MIN_HZ:
            break
        if pfd > PFD_MAX_HZ:
            continue
        for c in _anchor_counters(anchor, vco_max_hz) if anchor_c is None else (anchor_c,):
            m_base = round(c * anchor / pfd)
            for m in (m_base - 1, m_base, m_base + 1):
                if not (M_MIN <= m <= M_MAX):
                    continue
                vco = pfd * m
                if not (VCO_MIN_HZ <= vco <= vco_max_hz):
                    continue
                c_divs, outs, errs, max_err, mean_err = _eval_targets(vco, targets)
                score = (round(max_err, 9), round(mean_err, 9), n, m)
                if best is None or score < best[0]:
                    best = (score, {"n": n, "m": m, "pfd_hz": pfd, "vco_hz": vco, "c_divs": c_divs,
                                    "out_hz": outs, "err_ppm": errs, "max_err_ppm": max_err})
    return None if best is None else best[1]


def best_retune_cascade(target_sets, ref_hz: float = 50_000_000.0,
                        vco_max_hz: float = VCO_MAX_SG4_HZ,
                        max_mid_hz: float = 100_000_000.0,
                        mid_divider: int = 1,
                        common_c: bool = False) -> dict:
    """A fixed first IOPLL and, for each target set, the second IOPLL's N, M and
    C counters from that first stage's output: a core whose second PLL retunes
    between the sets (NTSC and PAL, say) keeps every set close without
    retuning the first stage. Chosen for the lowest worst error over all sets,
    then the slower intermediate clock. With mid_divider, the first stage's C
    counter is a multiple of it: the first IOPLL runs mid_divider times faster
    and a divider outside it makes the intermediate clock. With common_c, every
    set uses the same C counters, so a retune moves only the VCO: every output,
    and every phase set in whole and eighth VCO periods, keeps its proportions."""
    sets = [tuple(float(t) for t in targets) for targets in target_sets]
    if not sets:
        raise ValueError("best_retune_cascade requires at least one target set")
    mids: dict[tuple[int, int], tuple[int, int, int]] = {}
    for n1 in range(1, N_MAX + 1):
        pfd1 = ref_hz / n1
        if pfd1 < PFD_MIN_HZ:
            break
        if pfd1 > PFD_MAX_HZ:
            continue
        for m1 in range(max(M_MIN, math.ceil(VCO_MIN_HZ / pfd1)), min(M_MAX, math.floor(vco_max_hz / pfd1)) + 1):
            vco1 = pfd1 * m1
            for c_mid in range(max(C_MIN, math.ceil(vco1 / max_mid_hz)), min(C_MAX, math.floor(vco1 / PFD_MIN_HZ)) + 1):
                if c_mid % mid_divider:
                    continue
                g = math.gcd(m1, n1 * c_mid)
                mids.setdefault((m1 // g, n1 * c_mid // g), (n1, m1, c_mid))
    best = None
    for (num, den), (n1, m1, c_mid) in mids.items():
        mid = ref_hz * num / den
        for anchor_c in _anchor_counters(max(map(max, sets)), vco_max_hz) if common_c else (None,):
            stages = []
            for targets in sets:
                stage = _best_single_from(targets, mid, vco_max_hz, anchor_c)
                if stage is None or (best is not None and stage["max_err_ppm"] > best[0][0]) or (
                        common_c and stages and stage["c_divs"] != stages[0]["c_divs"]):
                    break
                stages.append(stage)
            if len(stages) != len(sets):
                continue
            score = (round(max(stage["max_err_ppm"] for stage in stages), 6), mid)
            if best is None or score < best[0]:
                best = (score, {"n1": n1, "m1": m1, "c_mid": c_mid, "mid_hz": mid,
                                "vco1_hz": ref_hz / n1 * m1}, stages)
    if best is None:
        raise ValueError(f"No retunable cascade reaches {sets} from {ref_hz} Hz")
    score, stage1, stages = best
    return {"stage1": stage1, "stages": stages, "max_err_ppm": score[0]}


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

    For f_base = vco_hz / c_div, each 1/8-VCO-period phase step shifts output
    phase by +/- 1 / (8 * c_div) output cycles, so at fixed control-clock rate
    r_step = ctrl_hz * step_num / step_den steps/s:
      f_out = f_base +/- r_step / (8 * c_div)
    Therefore:
      f_base > target_hz (delay, updn=0): r_step = 8 * c_div * (f_base - target_hz)
      f_base < target_hz (advance, updn=1): r_step = 8 * c_div * (target_hz - f_base)
    """
    vco_frac = Fraction(vco_hz)
    target_frac = Fraction(target_hz)
    ctrl_frac = Fraction(ctrl_hz)
    f_base = vco_frac / c_div
    if f_base == target_frac:
        return {"updn": 0, "step_num": 0, "step_den": 1,
                "step_rate_hz": 0.0, "achieved_hz": float(f_base), "err_ppm": 0.0}
    updn = 1 if f_base < target_frac else 0
    r_step = 8 * c_div * abs(f_base - target_frac)
    ratio = r_step / ctrl_frac
    if ratio >= 1:
        raise ValueError(f"Required step rate {float(r_step):.1f} Hz exceeds ctrl_hz {float(ctrl_frac):.1f} Hz")
    approx = ratio.limit_denominator(max_den)
    actual_r_step = ctrl_frac * approx
    # f_out = f_base +/- actual_r_step / (8 * c_div)
    sign = Fraction(1) if updn else Fraction(-1)
    achieved = f_base + sign * actual_r_step / (8 * c_div)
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


@functools.lru_cache(maxsize=8)
def _cascade_pfd2_candidates(ref_hz: float, vco_max_hz: float,
                             max_c_mid: int, max_n1: int, max_n2: int):
    """Deduplicated second-stage PFD rational candidates for two-stage cascades."""
    seen_mid: dict[tuple[int, int], tuple[int, int, int]] = {}
    for n1 in range(1, max_n1 + 1):
        pfd1 = ref_hz / n1
        if not (PFD_MIN_HZ <= pfd1 <= PFD_MAX_HZ):
            continue
        m1_lo = max(M_MIN, math.ceil(VCO_MIN_HZ / pfd1))
        m1_hi = min(M_MAX, math.floor(vco_max_hz / pfd1))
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
    return seen_pfd2


def best_cascade_multi(targets_hz: list[float] | tuple[float, ...],
                       ref_hz: float = 50_000_000.0,
                       vco_max_hz: float = VCO_MAX_SG4_HZ,
                       max_c_mid: int = 240, max_n1: int = 5, max_n2: int = 110) -> dict:
    """Return the lowest-error two-stage cascaded Agilex 5 IOPLL for one or more outputs."""
    targets = tuple(float(t) for t in targets_hz)
    if not targets:
        raise ValueError("best_cascade_multi requires at least one target frequency")
    seen_pfd2 = _cascade_pfd2_candidates(ref_hz, vco_max_hz, max_c_mid, max_n1, max_n2)
    anchor = max(targets)
    c_lo = max(C_MIN, math.ceil(VCO_MIN_HZ / anchor))
    c_hi = min(C_MAX, math.floor(vco_max_hz / anchor))
    best = None
    for n1, m1, c_mid, n2, pfd2 in seen_pfd2.values():
        f_mid = ref_hz * m1 / (n1 * c_mid)
        vco1 = ref_hz * m1 / n1
        for c_anchor in range(c_lo, c_hi + 1):
            m2_base = round(c_anchor * anchor / pfd2)
            for dm in (0, -1, 1):
                m2 = m2_base + dm
                if not (M_MIN <= m2 <= M_MAX):
                    continue
                vco2 = pfd2 * m2
                if not (VCO_MIN_HZ <= vco2 <= vco_max_hz):
                    continue
                c_divs, outs, errs, max_err, mean_err = _eval_targets(vco2, targets)
                score = (round(max_err, 9), round(mean_err, 9), n1, n2, c_mid)
                if best is None or score < best[0]:
                    best = (score, n1, m1, c_mid, f_mid, vco1, n2, m2, c_divs, vco2, outs, errs, max_err)
                    if max_err < 1e-6:
                        break
            if best is not None and best[12] < 1e-6:
                break
        if best is not None and best[12] < 1e-6:
            break
    if best is None:
        raise ValueError(f"No cascaded IOPLL configuration reaches {targets} Hz from {ref_hz} Hz")
    _, n1, m1, c_mid, f_mid, vco1, n2, m2, c_divs, vco2, outs, errs, max_err = best
    return {
        "n1": n1, "m1": m1, "c_mid": c_mid, "mid_hz": f_mid, "vco1_hz": vco1,
        "n2": n2, "m2": m2, "c_divs": c_divs, "vco2_hz": vco2,
        "out_hz": outs, "err_ppm": errs, "max_err_ppm": max_err,
    }


def hvio_cdiv_params(target_hz: int | float, vco_hz: int | float, c_base: int,
                     c_ctrl: int, min_slot_cycles: int = 16, max_slot_cycles: int = 64,
                     max_den: int = 65535) -> dict:
    """Compute exact or bounded Bresenham C <-> C+1 modulation params for fes_hvio_cdiv_mod.

    Alternating between C_base (low period fraction 1-p) and C_base+1 (duty p) over
    VCO-aligned slots of duration T_slot = slot_cycles * c_ctrl / vco_hz gives:
      p = (c_base + 1) * (vco_hz - c_base * target_hz) / vco_hz.
    """
    vco_frac = Fraction(vco_hz)
    target_frac = Fraction(target_hz)
    f_lo = vco_frac / c_base
    f_hi = vco_frac / (c_base + 1)
    if not (f_hi < target_frac < f_lo):
        raise ValueError(f"target_hz {float(target_frac)} must lie strictly between vco/(C+1) and vco/C")
    duty = (c_base + 1) * (vco_frac - c_base * target_frac) / vco_frac
    approx = duty.limit_denominator(max_den)
    achieved = approx * f_hi + (1 - approx) * f_lo
    err_ppm = float((achieved - target_frac) / target_frac) * 1e6
    unit_slots = (c_base + 1) // math.gcd(c_base + 1, c_ctrl)
    aligned = unit_slots * max(1, math.ceil(min_slot_cycles / unit_slots)) if unit_slots <= max_slot_cycles else 0
    vco_aligned = min_slot_cycles <= aligned <= max_slot_cycles
    slot_cycles = aligned if vco_aligned else min_slot_cycles
    return {
        "c_base": c_base,
        "c_ctrl": c_ctrl,
        "ctrl_hz": float(vco_frac / c_ctrl),
        "slot_cycles": slot_cycles,
        "vco_aligned": vco_aligned,
        "mod_num": approx.numerator,
        "mod_den": approx.denominator,
        "achieved_hz": float(achieved),
        "err_ppm": err_ppm,
    }


def best_hvio_cdiv(target_hz: float, ref_hz: float = 50_000_000.0,
                   vco_max_hz: float = VCO_MAX_SG4_HZ) -> dict:
    """Search for the best single HVIO IOPLL + C <-> C+1 divider modulation configuration."""
    target_frac = Fraction(round(target_hz) if abs(target_hz - round(target_hz)) < 1e-6 else target_hz).limit_denominator(1_000_000)
    best = None
    for n in range(1, 11):
        pfd = Fraction(round(ref_hz)) / n
        if not (PFD_MIN_HZ <= float(pfd) <= PFD_MAX_HZ):
            continue
        m_lo = max(M_MIN, math.ceil(VCO_MIN_HZ / float(pfd)))
        m_hi = min(M_MAX, math.floor(vco_max_hz / float(pfd)))
        for m in range(m_lo, m_hi + 1):
            vco = pfd * m
            c_base = math.floor(vco / target_frac)
            if not (2 <= c_base < C_MAX) or vco / c_base <= target_frac or vco / (c_base + 1) >= target_frac:
                continue
            ctrl_lo = max(C_MIN, math.ceil(float(vco) / 100_000_000.0))
            ctrl_hi = min(C_MAX, math.floor(float(vco) / 25_000_000.0))
            if ctrl_lo > ctrl_hi:
                continue
            aligned_ctrl = None
            for c_ctrl in range(ctrl_lo, ctrl_hi + 1):
                unit = (c_base + 1) // math.gcd(c_base + 1, c_ctrl)
                slots = unit * max(1, math.ceil(16 / unit)) if unit <= 64 else 0
                if 16 <= slots <= 64:
                    aligned_ctrl = c_ctrl
                    break
            c_ctrl = aligned_ctrl if aligned_ctrl is not None else ctrl_lo
            params = hvio_cdiv_params(target_frac, vco, c_base, c_ctrl)
            score = (round(abs(params["err_ppm"]), 9), 0 if params["vco_aligned"] else 1, params["mod_den"], n, m)
            if best is None or score < best[0]:
                best = (score, n, m, float(vco), params)
    if best is None:
        raise ValueError(f"No HVIO C-div configuration reaches {target_hz} Hz from {ref_hz} Hz")
    _, n, m, vco_f, params = best
    return {"n": n, "m": m, "pfd_hz": ref_hz / n, "vco_hz": vco_f, **params}


def choose_mister_pll_plan(targets_hz: list[float] | tuple[float, ...],
                           ref_hz: float = 50_000_000.0,
                           single_tol_ppm: float = 50.0,
                           mode: str = "auto",
                           vco_max_hz: float = VCO_MAX_SG4_HZ) -> dict:
    """Choose integer-N single, two-stage cascade, or HVIO C-div modulation for MiSTer shell."""
    targets = tuple(float(t) for t in targets_hz)
    if mode not in ("auto", "single", "cascade", "hvio-cdiv"):
        raise ValueError(f"unknown PLL mode: {mode!r}")
    if mode == "single":
        return {"mode": "single", "single": best_single_multi(targets, ref_hz, vco_max_hz)}
    if mode == "cascade":
        return {"mode": "cascade", "cascade": best_cascade_multi(targets, ref_hz, vco_max_hz)}
    if mode == "hvio-cdiv":
        if len(targets) != 1:
            raise ValueError("hvio-cdiv mode supports a single output clock; use cascade for multiple outputs")
        return {"mode": "hvio-cdiv", "hvio_cdiv": best_hvio_cdiv(targets[0], ref_hz, vco_max_hz)}

    single = best_single_multi(targets, ref_hz, vco_max_hz)
    if single["max_err_ppm"] <= single_tol_ppm:
        return {"mode": "single", "single": single}
    cascade = best_cascade_multi(targets, ref_hz, vco_max_hz)
    if len(targets) == 1 and cascade["max_err_ppm"] > single_tol_ppm:
        cdiv = best_hvio_cdiv(targets[0], ref_hz, vco_max_hz)
        if abs(cdiv["err_ppm"]) < cascade["max_err_ppm"]:
            return {"mode": "hvio-cdiv", "single": single, "cascade": cascade, "hvio_cdiv": cdiv}
    if cascade["max_err_ppm"] < single["max_err_ppm"]:
        return {"mode": "cascade", "single": single, "cascade": cascade}
    return {"mode": "single", "single": single, "cascade": cascade}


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
