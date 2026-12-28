const VALID_MODES = new Set(["auto", "4-3", "native", "16-9", "fill"]);

// Non-square DOS/IBM PC raw VGA, EGA, CGA, and Hercules modes whose CRT
// display aspect ratio is 4:3 (including line-doubled 320x400 Mode 13h / Mode X
// and 720x400 VGA text mode).
const DOS_NON_SQUARE_4_3 = new Set([
  "320x400",
  "360x400",
  "640x400",
  "720x400",
  "320x350",
  "640x350",
  "720x350",
  "720x348",
  "320x200",
  "640x200",
  "320x480",
  "360x480",
]);

function gcd(a, b) {
  let x = Math.abs(Math.round(a));
  let y = Math.abs(Math.round(b));
  while (y !== 0) {
    const t = x % y;
    x = y;
    y = t;
  }
  return x || 1;
}

function formatRatioLabel(w, h) {
  if (w <= 0 || h <= 0) return "4:3";
  const r = w / h;
  if (Math.abs(r - 16 / 9) / (16 / 9) <= 0.02) return "16:9";
  if (Math.abs(r - 4 / 3) / (4 / 3) <= 0.02) return "4:3";
  if (Math.abs(r - 1) <= 0.01) return "1:1";
  const g = gcd(w, h);
  return Math.round(w / g) + ":" + Math.round(h / g);
}

function isPCCore(coreId) {
  const c = String(coreId || "").toLowerCase();
  if (!c) return false;
  return (
    c.includes("pc386") ||
    c.includes("pcp5") ||
    c.includes("pcxt") ||
    c.includes("pc286") ||
    c.includes("ao486")
  );
}

function isGameGearCore(coreId) {
  const c = String(coreId || "").toLowerCase();
  if (!c) return false;
  return c.includes("gamegear") || /(^|[._-])gg($|[._-])/.test(c);
}

function flipRatioLabel(label) {
  const m = /^(\d+):(\d+)$/.exec(label);
  if (!m) return label;
  if (m[1] === m[2]) return label;
  return m[2] + ":" + m[1];
}

/**
 * Resolve the target Display Aspect Ratio (DAR) for a monitor tile.
 *
 * Returns { darW, darH, ratio, label, isFill }.
 */
export function resolveDisplayAspect({
  mode,
  width,
  height,
  source,
  coreId,
  rotation,
} = {}) {
  const m = typeof mode === "string" && VALID_MODES.has(mode) ? mode : "auto";
  const w = Number(width) > 0 ? Number(width) : 0;
  const h = Number(height) > 0 ? Number(height) : 0;
  const src = String(source || "").trim().toLowerCase();
  const swapped = rotation === 90 || rotation === 270;

  let darW = 4;
  let darH = 3;
  let ratio = 4 / 3;
  let label = "4:3";
  let isFill = false;

  if (m === "fill") {
    isFill = true;
    ratio = null;
    label = "fill";
  } else if (m === "4-3") {
    darW = 4;
    darH = 3;
    ratio = 4 / 3;
    label = "4:3";
  } else if (m === "16-9") {
    darW = 16;
    darH = 9;
    ratio = 16 / 9;
    label = "16:9";
  } else if (m === "native") {
    if (w > 0 && h > 0) {
      darW = w;
      darH = h;
      ratio = w / h;
    } else {
      darW = 4;
      darH = 3;
      ratio = 4 / 3;
    }
    label = "1:1";
  } else {
    // auto
    if (w <= 0 || h <= 0) {
      darW = 4;
      darH = 3;
      ratio = 4 / 3;
      label = "4:3";
    } else if (src === "menu" || src === "display" ||
               (coreId === "fes.nds" && ((w === 512 && h === 192) || (w === 256 && h === 384)))) {
      // Square pixels on HDMI and on both native DS layouts (paired or stacked).
      darW = w;
      darH = h;
      ratio = w / h;
      label = formatRatioLabel(w, h);
    } else if ((w >= 854 && Math.abs(w / h - 16 / 9) <= 0.03) || (w === 480 && h === 272)) {
      // Explicit widescreen HD/PSP frames (checked before PC core catch-all
      // so 1280x720 MJPEG menu/display frames keep 16:9 without source meta).
      darW = 16;
      darH = 9;
      ratio = 16 / 9;
      label = "16:9";
    } else if (DOS_NON_SQUARE_4_3.has(w + "x" + h) || isPCCore(coreId)) {
      // DOS / IBM PC non-square modes (including 320x400 and 720x400), checked
      // before portrait detection so 320x400 renders landscape 4:3.
      darW = 4;
      darH = 3;
      ratio = 4 / 3;
      label = "4:3";
    } else if (w === 240 && h === 160) {
      darW = 3;
      darH = 2;
      ratio = 3 / 2;
      label = "3:2";
    } else if (w === 160 && h === 144) {
      if (isGameGearCore(coreId)) {
        darW = 4;
        darH = 3;
        ratio = 4 / 3;
        label = "4:3";
      } else {
        darW = 10;
        darH = 9;
        ratio = 10 / 9;
        label = "10:9";
      }
    } else if (w === 160 && h === 102) {
      darW = 80;
      darH = 51;
      ratio = 160 / 102;
      label = "160:102";
    } else if (w === 224 && h === 144) {
      darW = 14;
      darH = 9;
      ratio = 224 / 144;
      label = "14:9";
    } else if (w === 160 && h === 152) {
      darW = 20;
      darH = 19;
      ratio = 160 / 152;
      label = "20:19";
    } else if (w < h) {
      // Vertical arcade portrait raw frames.
      darW = 3;
      darH = 4;
      ratio = 3 / 4;
      label = "3:4";
    } else {
      // Default retro CRT fallback.
      darW = 4;
      darH = 3;
      ratio = 4 / 3;
      label = "4:3";
    }
  }

  if (swapped && !isFill) {
    const tmp = darW;
    darW = darH;
    darH = tmp;
    ratio = darW / darH;
    label = flipRatioLabel(label);
  }

  return { darW, darH, ratio, label, isFill };
}

/**
 * Compute the largest centered pixel box inside (containerW, containerH)
 * matching the requested Display Aspect Ratio (or filling the container).
 */
export function fitDisplayBox(containerW, containerH, darRatio, isFill) {
  if (containerW <= 0 || containerH <= 0) return null;
  if (isFill || !darRatio || !Number.isFinite(darRatio) || darRatio <= 0) {
    return { width: containerW, height: containerH };
  }
  let width = containerW;
  let height = width / darRatio;
  if (height > containerH) {
    height = containerH;
    width = height * darRatio;
  }
  width = Math.max(1, Math.min(containerW, Math.round(width)));
  height = Math.max(1, Math.min(containerH, Math.round(height)));
  return { width, height };
}
