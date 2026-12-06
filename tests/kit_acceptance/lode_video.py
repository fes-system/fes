"""Verify the Lode Runner milestones from sampled HDMI frames."""

import numpy as np

DIGITS = {
    bytes.fromhex(glyph): str(value)
    for value, glyph in enumerate((
        'ffc3c3c3cfcfcfff', '3c3c0c0c0c0c3f3f', 'ffc303ffc0c0cfff', 'ffc3033f0303c3ff',
        'f3f3f3ff03030303', 'ffc0c0ff0f0f0fff', 'ffc3c0c0ffcfcfff', 'ff0f0f0f3c303030',
        '3f3333ffc3c3c3ff', 'ffc3c3ff0f0f0f0f',
    ))
}


def number(image, left, length):
    digits = []
    for x in range(left, left + length * 10, 10):
        cell = image[234:242, x:x + 8]
        mask = (cell[:, :, 1] > cell[:, :, 0]) & (cell[:, :, 1] > cell[:, :, 2])
        digits.append(DIGITS.get(np.packbits(mask).tobytes(), '?'))
    value = ''.join(digits)
    return int(value) if value.isdecimal() else None


def observe(rgb, timestamp, index):
    men = number(rgb, 316, 3)
    level = number(rgb, 406, 3)
    if men is not None and level is not None:
        return dict(
            t=timestamp, frame=index, score=number(rgb, 206, 7), men=men, level=level,
            board=int(np.any(rgb[51:225, 154:437] > 55, axis=2).sum()),
        )
    return None


def stable(rows, start, end, predicate):
    previous = None
    for row in rows:
        t = row['t']
        if not start <= t < end or not predicate(row):
            previous = None
            continue
        if previous is not None and t - previous <= .9:
            return row
        previous = t
    return None


def restart_evidence(rows, start):
    score = last_life = zero = previous_full = None
    wiped = False
    for row in rows:
        if row['t'] < start:
            continue
        if score is None and row['score'] and row['board'] >= 2500:
            score = row
        if zero is None:
            if row['men'] == 1 and row['board'] >= 2500:
                last_life = row
            if (last_life and row['men'] == 0 and row['board'] >= 2500
                    and row['level'] == last_life['level'] and row['t'] - last_life['t'] < 3):
                zero = row
        if zero is None:
            continue
        if (row['score'], row['men'], row['level']) != (0, 5, 1):
            previous_full = None
            continue
        if row['board'] <= 2000:
            wiped = True
        if not wiped or row['board'] < 9800:
            previous_full = None
            continue
        if previous_full and row['t'] - previous_full['t'] <= 1.2:
            return score, {'last_life': last_life, 'zero_lives': zero, 'restart': row}
        previous_full = row
    return score, None


def verify_rows(rows, actions, *, freeze=None, transition_only=False):
    forever = float('inf')

    def when(op, field=None, choices=(), default=forever):
        return next((row['t'] for row in actions
                     if row['op'] == op and (field is None or row.get(field) in choices)), default)

    fire = when('joy', 'dirs', ('F',))
    abort = when('key', 'name', ('a',))
    advance = when('key', 'name', ('u', 'q'))
    play = when('wander')
    stop = when('end-wander', default=0)
    def zero_score_level_two(row):
        return (row['score'], row['men'], row['level']) == (0, 4, 2)

    transition = stable(rows, advance, advance + 35,
                        lambda r: r['board'] >= 2500 and zero_score_level_two(r))
    redraw = stable(rows, transition['t'], transition['t'] + 14,
                    lambda r: r['board'] >= 11000 and zero_score_level_two(r)) if transition else None
    milestones = {
        'attract': stable(rows, 0, fire, lambda r: r['board'] >= 2500 and (r['score'], r['men'], r['level']) == (2125, 5, 1)),
        'start': stable(rows, fire, abort, lambda r: r['board'] >= 2500 and (r['score'], r['men'], r['level']) == (0, 5, 1)),
        'abort': stable(rows, abort, advance, lambda r: r['board'] >= 2500 and (r['men'], r['level']) == (4, 1)),
        'advance': redraw,
    }
    if transition_only:
        return dict(verdict='PASS' if all(milestones.values()) else 'WITHHELD',
                    frozen_source_frame=freeze, milestones=milestones, level_two_transition=transition)
    # The first visible score and the first verified restart may be in either order.
    first_score, restart = restart_evidence(rows, max(play, milestones['advance']['t']) if milestones['advance'] else forever)
    if restart and first_score is None:
        first_score = next((row for row in rows if row['t'] >= restart['restart']['t']
                            and row['score'] and row['board'] >= 2500), None)
    duration = max(0, stop - play)
    passed = all(milestones.values()) and first_score and restart and duration >= 599.95
    return dict(
        verdict='PASS' if passed else 'WITHHELD', frozen_source_frame=freeze,
        milestones=milestones, level_two_transition=transition, play_seconds=round(duration, 2), score=first_score,
        restart=restart,
    )
