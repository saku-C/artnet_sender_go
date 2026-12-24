// Minimal offline QR Code (Model 2, Byte mode, ECC Level L, Versions 1-5) -> SVG string.
// Zero external dependencies so smartphone QR pairing works on offline venue LANs.
(function (global) {
  "use strict";

  const GF_EXP = new Uint8Array(512);
  const GF_LOG = new Uint8Array(256);
  (function initGF() {
    let x = 1;
    for (let i = 0; i < 255; i++) {
      GF_EXP[i] = x;
      GF_LOG[x] = i;
      x <<= 1;
      if (x & 0x100) x ^= 0x11d;
    }
    for (let i = 255; i < 512; i++) {
      GF_EXP[i] = GF_EXP[i - 255];
    }
  })();

  function gfMul(a, b) {
    if (a === 0 || b === 0) return 0;
    return GF_EXP[GF_LOG[a] + GF_LOG[b]];
  }

  function rsGenerator(degree) {
    let poly = [1];
    for (let i = 0; i < degree; i++) {
      const next = new Array(poly.length + 1).fill(0);
      const factor = GF_EXP[i];
      for (let j = 0; j < poly.length; j++) {
        next[j] ^= poly[j];
        next[j + 1] ^= gfMul(poly[j], factor);
      }
      poly = next;
    }
    return poly;
  }

  function rsEncode(data, ecCount) {
    const gen = rsGenerator(ecCount);
    const rem = new Uint8Array(data.length + ecCount);
    rem.set(data, 0);
    for (let i = 0; i < data.length; i++) {
      const coef = rem[i];
      if (coef !== 0) {
        for (let j = 1; j < gen.length; j++) {
          rem[i + j] ^= gfMul(gen[j], coef);
        }
      }
    }
    return rem.slice(data.length);
  }

  // Versions 1-5 (ECC Level L, single RS block, supports up to 106 UTF-8 bytes)
  const VERSIONS = [
    null,
    { size: 21, dataBytes: 19, ecBytes: 7, align: [] },
    { size: 25, dataBytes: 34, ecBytes: 10, align: [6, 18] },
    { size: 29, dataBytes: 55, ecBytes: 15, align: [6, 22] },
    { size: 33, dataBytes: 80, ecBytes: 20, align: [6, 26] },
    { size: 37, dataBytes: 108, ecBytes: 26, align: [6, 30] },
  ];

  function pickVersion(byteLen) {
    for (let v = 1; v < VERSIONS.length; v++) {
      // Byte mode uses 4-bit mode + 8-bit length = 12 bits + 4-bit terminator = 2 bytes overhead
      if (byteLen + 2 <= VERSIONS[v].dataBytes) return v;
    }
    return -1;
  }

  function formatBits(mask) {
    // ECC L = 01
    const data = (0b01 << 3) | (mask & 7);
    let rem = data << 10;
    for (let i = 14; i >= 10; i--) {
      if ((rem >> i) & 1) rem ^= 0x537 << (i - 10);
    }
    return ((data << 10) | rem) ^ 0x5412;
  }

  function maskCond(mask, r, c) {
    switch (mask) {
      case 0: return (r + c) % 2 === 0;
      case 1: return r % 2 === 0;
      case 2: return c % 3 === 0;
      case 3: return (r + c) % 3 === 0;
      case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
      case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
      case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
      case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
      default: return false;
    }
  }

  function buildMatrix(text) {
    const bytes = new TextEncoder().encode(text);
    const ver = pickVersion(bytes.length);
    if (ver < 0) return null;

    const spec = VERSIONS[ver];
    const size = spec.size;

    // Encode bit stream
    const bits = [];
    const pushBits = (val, len) => {
      for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
    };
    pushBits(0b0100, 4); // Byte mode
    pushBits(bytes.length, 8);
    for (const b of bytes) pushBits(b, 8);

    const maxBits = spec.dataBytes * 8;
    const term = Math.min(4, maxBits - bits.length);
    pushBits(0, term);
    while (bits.length % 8 !== 0) bits.push(0);

    const data = new Uint8Array(spec.dataBytes);
    for (let i = 0; i < bits.length / 8; i++) {
      let byte = 0;
      for (let b = 0; b < 8; b++) byte = (byte << 1) | bits[i * 8 + b];
      data[i] = byte;
    }
    const pad = [0xec, 0x11];
    for (let i = bits.length / 8, p = 0; i < spec.dataBytes; i++, p ^= 1) {
      data[i] = pad[p];
    }

    const ec = rsEncode(data, spec.ecBytes);
    const codewords = new Uint8Array(data.length + ec.length);
    codewords.set(data, 0);
    codewords.set(ec, data.length);

    // Base function patterns
    const base = Array.from({ length: size }, () => new Int8Array(size)); // 0=empty, 1=dark, -1=light
    const isFunc = Array.from({ length: size }, () => new Uint8Array(size));

    const setFunc = (r, c, dark) => {
      if (r < 0 || r >= size || c < 0 || c >= size) return;
      base[r][c] = dark ? 1 : -1;
      isFunc[r][c] = 1;
    };

    const drawFinder = (top, left) => {
      for (let r = -1; r <= 7; r++) {
        for (let c = -1; c <= 7; c++) {
          const rr = top + r;
          const cc = left + c;
          if (rr < 0 || rr >= size || cc < 0 || cc >= size) continue;
          const inOuter = r >= 0 && r <= 6 && c >= 0 && c <= 6;
          const dark = inOuter && (
            r === 0 || r === 6 || c === 0 || c === 6 ||
            (r >= 2 && r <= 4 && c >= 2 && c <= 4)
          );
          setFunc(rr, cc, dark);
        }
      }
    };

    drawFinder(0, 0);
    drawFinder(0, size - 7);
    drawFinder(size - 7, 0);

    // Timing patterns
    for (let i = 8; i < size - 8; i++) {
      setFunc(6, i, i % 2 === 0);
      setFunc(i, 6, i % 2 === 0);
    }

    // Alignment patterns
    for (const r of spec.align) {
      for (const c of spec.align) {
        if (isFunc[r][c]) continue;
        for (let dr = -2; dr <= 2; dr++) {
          for (let dc = -2; dc <= 2; dc++) {
            const dark = Math.max(Math.abs(dr), Math.abs(dc)) !== 1;
            setFunc(r + dr, c + dc, dark);
          }
        }
      }
    }

    // Reserve format info + dark module
    for (let i = 0; i <= 8; i++) {
      if (!isFunc[8][i]) setFunc(8, i, false);
      if (!isFunc[i][8]) setFunc(i, 8, false);
    }
    for (let i = size - 8; i < size; i++) {
      if (!isFunc[8][i]) setFunc(8, i, false);
      if (!isFunc[i][8]) setFunc(i, 8, false);
    }
    setFunc(size - 8, 8, true);

    // Place data bits in zigzag
    const unmasked = base.map((row) => Int8Array.from(row));
    let bitIdx = 0;
    const totalBits = codewords.length * 8;
    let upward = true;
    for (let right = size - 1; right >= 1; right -= 2) {
      if (right === 6) right = 5;
      for (let vert = 0; vert < size; vert++) {
        const r = upward ? size - 1 - vert : vert;
        for (let dx = 0; dx < 2; dx++) {
          const c = right - dx;
          if (isFunc[r][c]) continue;
          let dark = false;
          if (bitIdx < totalBits) {
            dark = ((codewords[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) === 1;
            bitIdx++;
          }
          unmasked[r][c] = dark ? 1 : -1;
        }
      }
      upward = !upward;
    }

    // Evaluate masks and pick lowest penalty
    let bestMat = null;
    let bestPenalty = Infinity;
    for (let mask = 0; mask < 8; mask++) {
      const mat = unmasked.map((row, r) => {
        const out = new Uint8Array(size);
        for (let c = 0; c < size; c++) {
          let dark = row[c] === 1;
          if (!isFunc[r][c] && maskCond(mask, r, c)) dark = !dark;
          out[c] = dark ? 1 : 0;
        }
        return out;
      });
      applyFormat(mat, size, formatBits(mask));
      const p = penalty(mat, size);
      if (p < bestPenalty) {
        bestPenalty = p;
        bestMat = mat;
      }
    }
    return bestMat;
  }

  function applyFormat(mat, size, bits) {
    const bit = (i) => (bits >> i) & 1;
    // Top-left around finder
    for (let i = 0; i <= 5; i++) mat[8][i] = bit(14 - i);
    mat[8][7] = bit(8);
    mat[8][8] = bit(7);
    mat[7][8] = bit(6);
    for (let i = 0; i <= 5; i++) mat[5 - i][8] = bit(5 - i);
    // Bottom-left and top-right
    for (let i = 0; i <= 6; i++) mat[size - 1 - i][8] = bit(14 - i);
    for (let i = 0; i <= 7; i++) mat[8][size - 8 + i] = bit(7 - i);
  }

  function penalty(mat, size) {
    let score = 0;
    // Adjacent same-color runs
    for (let r = 0; r < size; r++) {
      let run = 1;
      for (let c = 1; c < size; c++) {
        if (mat[r][c] === mat[r][c - 1]) {
          run++;
        } else {
          if (run >= 5) score += 3 + (run - 5);
          run = 1;
        }
      }
      if (run >= 5) score += 3 + (run - 5);
    }
    for (let c = 0; c < size; c++) {
      let run = 1;
      for (let r = 1; r < size; r++) {
        if (mat[r][c] === mat[r - 1][c]) {
          run++;
        } else {
          if (run >= 5) score += 3 + (run - 5);
          run = 1;
        }
      }
      if (run >= 5) score += 3 + (run - 5);
    }
    // 2x2 blocks
    for (let r = 0; r < size - 1; r++) {
      for (let c = 0; c < size - 1; c++) {
        const v = mat[r][c];
        if (v === mat[r][c + 1] && v === mat[r + 1][c] && v === mat[r + 1][c + 1]) {
          score += 3;
        }
      }
    }
    return score;
  }

  function renderSVG(text) {
    const mat = buildMatrix(text);
    if (!mat) return "";
    const n = mat.length;
    const quiet = 4;
    const dim = n + quiet * 2;
    let d = "";
    for (let r = 0; r < n; r++) {
      for (let c = 0; c < n; c++) {
        if (mat[r][c]) {
          d += `M${c + quiet},${r + quiet}h1v1h-1z`;
        }
      }
    }
    return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${dim} ${dim}" shape-rendering="crispEdges" role="img" aria-label="QR Code"><rect width="${dim}" height="${dim}" fill="#fff"/><path d="${d}" fill="#000"/></svg>`;
  }

  global.MiniQR = { buildMatrix, renderSVG };
})(typeof window !== "undefined" ? window : globalThis);
