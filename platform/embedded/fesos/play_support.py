"""Exercise real tenfoot Play/Back over QEMU USB against its software backend."""
import json
import re


def states(text):
    return [json.loads(line) for line in re.findall(r"FES_PLAY_STATE ([^\r\n]+)\r?\n", text)]


def events(text):
    return [json.loads(line) for line in re.findall(r"FES_MODEL_EVENT ([^\r\n]+)\r?\n", text)]


# Home's GAMES shelf at 1280x720: pages of two rows of five covers, in the
# model backend's title order. Right at the end of a row turns to the next
# page (same row, clamped to its last cover); left at the start of a row
# turns back.
SHELF_COLS, SHELF_ROWS = 5, 2


def shelf_key(current, target):
    per_page = SHELF_COLS * SHELF_ROWS
    if target // per_page != current // per_page:
        return "right" if target > current else "left"
    row, col = divmod(current % per_page, SHELF_COLS)
    want_row, want_col = divmod(target % per_page, SHELF_COLS)
    if want_row != row:
        return "down" if want_row > row else "up"
    return "right" if want_col > col else "left"


def focus_title(guest, order, game_id, timeout):
    """Move Home's shelf focus to game_id, one key per observed step."""
    target = order.index(game_id)
    for _ in range(4 * len(order) + 8):
        guest.wait(lambda t: states(t)[-1]["game"] in order, timeout, "Home focus on a model title")
        current = states(guest.text)[-1]["game"]
        if current == game_id:
            return
        guest.press(shelf_key(order.index(current), target))
        guest.wait(lambda t: states(t)[-1]["game"] in order and states(t)[-1]["game"] != current,
                   timeout, "next model title")
    raise RuntimeError("Home shelf did not reach " + game_id)


def exercise(guest, entries, timeout):
    order = [entry["id"] for entry in entries]
    guest.wait(lambda t: "FES_TENFOOT_READY" in t and bool(states(t)), timeout, "model catalog")
    if "FES_MODEL_BACKEND_READY" not in guest.text or "FES_USB_READY" not in guest.text:
        raise RuntimeError("model backend or USB startup missing")
    guest.wait(lambda t: states(t)[-1]["game"] in order, timeout, "Home focus on a model title")
    shots = [guest.screenshot("catalog")]
    results = []
    for entry in entries:
        focus_title(guest, order, entry["id"], timeout)
        before = states(guest.text)[-1]["backend"]
        guest.press("ret")
        success = entry["check"] in ("return", "retry")
        def completed(text):
            current = states(text)[-1]
            if current["launch_game"] != entry["id"] or current["backend"]["Busy"]:
                return False
            if success:
                return current["session"] == "active" and current["parked"] and current["backend"]["Status"]["State"] == "running_model"
            return current["launch"] in ("error", "host") and current["session"] == "idle" and not current["parked"] and current["backend"]["Status"]["State"] == "idle"
        guest.wait(completed, timeout, "model launch result: " + entry["id"])
        current = states(guest.text)[-1]
        after = current["backend"]
        if success:
            if after["Status"]["Package"]["ActivationReceiptSHA256"] != entry["receipt_sha256"]:
                raise RuntimeError("tenfoot session published a different receipt")
            if entry.get("composition_id") and after["PartsCompositionID"] != entry["composition_id"]:
                raise RuntimeError("tenfoot published a different part composition")
            shots.append(guest.screenshot(entry["id"] + "-playing"))
            input_count = len([e for e in events(guest.text) if e["kind"] == "input" and e.get("game") == "right"])
            guest.press("right")
            guest.wait(lambda t: len([e for e in events(t) if e["kind"] == "input" and e.get("game") == "right"]) > input_count, timeout, "model gameplay input")
            forwarded = [e for e in events(guest.text) if e["kind"] == "input" and e.get("game") == "right"][-1]
            if forwarded.get("error") or forwarded["status"]["CoreGeneration"] != after["Status"]["CoreGeneration"]:
                raise RuntimeError("gameplay input was not authorized for the displayed generation")
            stale_input = guest.text.count("FES_MODEL_STALE_INPUT PASS")
            stale_frame = guest.text.count("FES_MODEL_STALE_FRAME PASS")
            guest.press("esc")
            if entry["check"] == "retry":
                guest.wait(lambda t: states(t)[-1]["retry"] and not states(t)[-1]["backend"]["Busy"], timeout, "save failure retained session")
                failed = states(guest.text)[-1]["backend"]
                if failed["Status"]["Package"] != after["Status"]["Package"] or failed["Status"]["CoreGeneration"] != after["Status"]["CoreGeneration"] or failed["Status"]["InputEnabled"]:
                    raise RuntimeError("failed save changed the active package or restored input")
                shots.append(guest.screenshot("save-retry"))
                guest.press("esc")
            guest.wait(lambda t: states(t)[-1]["session"] == "idle" and not states(t)[-1]["parked"] and not states(t)[-1]["retry"] and not states(t)[-1]["backend"]["Busy"], timeout, "return to launcher")
            guest.wait(lambda t: t.count("FES_MODEL_STALE_INPUT PASS") > stale_input and t.count("FES_MODEL_STALE_FRAME PASS") > stale_frame, timeout, "stale generation rejection")
            guest.wait(lambda t: states(t)[-1]["game"] != "", timeout, "Home focus after return")
            if states(guest.text)[-1]["game"] != entry["id"]:
                raise RuntimeError("return lost the selected title")
        else:
            if entry["check"] == "preserve":
                if before["Status"] != after["Status"] or before["Programs"] != after["Programs"]:
                    raise RuntimeError("pre-admission failure changed the current owner")
            elif after["Status"]["Package"]["PackageID"]:
                raise RuntimeError("failed activation published a package")
            if any(e.get("game") == entry["id"] and e.get("operation") == "release_model" and e["status"]["State"] == "running_model" for e in events(guest.text)):
                raise RuntimeError("failed activation released a model core before recovery")
            # Home shows the refusal over the shelf; B dismisses it.
            shots.append(guest.screenshot(entry["id"] + "-refused"))
            guest.press("esc")
            guest.wait(lambda t: states(t)[-1]["launch"] not in ("error", "host"), timeout, "refusal dismissed")
        shots.append(guest.screenshot(entry["id"] + "-returned"))
        results.append({"id": entry["id"], "check": entry["check"], "outcome": "returned" if success else "rejected", "state": states(guest.text)[-1]})
    # Go through tenfoot's own exit and let its idle release finish before the
    # backend closes. QMP quit afterwards only reaps this runner's process.
    guest.press("q")
    guest.wait(lambda t: "FES_MODEL_CLOSED PASS" in t and "FES_TENFOOT_EXIT PASS" in t, timeout, "tenfoot and model shutdown")
    return results, shots
