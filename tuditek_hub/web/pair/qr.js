// A small QR encoder for the pair page (QR1): byte mode, error correction M, versions 1 to 10 (up to 213 bytes).
// Written from ISO/IEC 18004 for this page, so the hub keeps its no-new-dependency rule.
// contract/pair/check.mjs reads every symbol back (format, version, Reed-Solomon, data) before a pull request lands.

const ECC_M = [0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26]; // error-correction codewords per block, by version
const BLOCKS_M = [0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5]; // blocks, by version
export const ALIGN = [[], [], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]];

// Raw data modules of a version, before error correction is split off (ISO 18004, table 1).
export function rawModules(v) {
  let n = (16 * v + 128) * v + 64;
  if (v >= 2) { const a = Math.floor(v / 7) + 2; n -= (25 * a - 10) * a - 55; if (v >= 7) n -= 36; }
  return n;
}
export const blocksOf = v => ({ ecc: ECC_M[v], blocks: BLOCKS_M[v], total: Math.floor(rawModules(v) / 8) });
export const dataCodewords = v => { const b = blocksOf(v); return b.total - b.ecc * b.blocks; };

// GF(256) with the QR polynomial 0x11D.
const EXP = new Uint8Array(512), LOG = new Uint8Array(256);
for (let i = 0, x = 1; i < 255; i++) { EXP[i] = x; LOG[x] = i; x <<= 1; if (x & 256) x ^= 0x11d; }
for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];
export const gfMul = (a, b) => (a && b ? EXP[LOG[a] + LOG[b]] : 0);
export const gfPow = i => EXP[i % 255];

// The remainder of data times x^n divided by the generator (x - a^0)(x - a^1)...(x - a^(n-1)).
export function rsRemainder(data, n) {
  let gen = [1];
  for (let i = 0; i < n; i++) {
    const next = new Array(gen.length + 1).fill(0);
    gen.forEach((g, j) => { next[j] ^= g; next[j + 1] ^= gfMul(g, gfPow(i)); });
    gen = next;
  }
  const rem = new Array(n).fill(0);
  for (const d of data) {
    const f = d ^ rem.shift(); rem.push(0);
    for (let j = 0; j < n; j++) rem[j] ^= gfMul(gen[j + 1], f);
  }
  return rem;
}

// Format bits for level M (00) and a mask: BCH(15,5), then XOR 0x5412.
export function formatBits(mask) {
  const d = mask; let r = d;
  for (let i = 0; i < 10; i++) r = (r << 1) ^ ((r >> 9) * 0x537);
  return ((d << 10) | r) ^ 0x5412;
}
// Version bits (versions 7 and up): BCH(18,6).
export function versionBits(v) {
  let r = v;
  for (let i = 0; i < 12; i++) r = (r << 1) ^ ((r >> 11) * 0x1f25);
  return (v << 12) | r;
}

export const MASKS = [
  (x, y) => (x + y) % 2 === 0, (x, y) => y % 2 === 0, (x, y) => x % 3 === 0, (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0, (x, y) => (x * y) % 2 + (x * y) % 3 === 0,
  (x, y) => ((x * y) % 2 + (x * y) % 3) % 2 === 0, (x, y) => ((x + y) % 2 + (x * y) % 3) % 2 === 0,
];

// The modules that are not data: finders, separators, timing, alignment, format and version areas, the dark module.
export function functionMap(v) {
  const size = v * 4 + 17, fn = Array.from({ length: size }, () => new Array(size).fill(false));
  const mark = (x, y) => { if (x >= 0 && y >= 0 && x < size && y < size) fn[y][x] = true; };
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]])
    for (let dy = -4; dy <= 4; dy++) for (let dx = -4; dx <= 4; dx++) mark(cx + dx, cy + dy);
  for (let i = 0; i < size; i++) { mark(6, i); mark(i, 6); }
  const a = ALIGN[v], last = a.length - 1;
  a.forEach((ay, i) => a.forEach((ax, j) => {
    if ((i === 0 && j === 0) || (i === 0 && j === last) || (i === last && j === 0)) return;
    for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++) mark(ax + dx, ay + dy);
  }));
  for (let i = 0; i < 9; i++) { mark(8, i); mark(i, 8); }
  for (let i = 0; i < 8; i++) { mark(size - 1 - i, 8); mark(8, size - 1 - i); }
  if (v >= 7) for (let i = 0; i < 18; i++) { mark(size - 11 + (i % 3), Math.floor(i / 3)); mark(Math.floor(i / 3), size - 11 + (i % 3)); }
  return fn;
}

// The data module positions in reading order: two-column zigzag from the bottom right, skipping column 6.
export function dataOrder(v, fn) {
  const size = v * 4 + 17, out = [];
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let k = 0; k < size; k++) for (let j = 0; j < 2; j++) {
      const x = right - j, up = ((right + 1) & 2) === 0, y = up ? size - 1 - k : k;
      if (!fn[y][x]) out.push([x, y]);
    }
  }
  return out;
}

function codewords(bytes, v) {
  const cap = dataCodewords(v), bits = [];
  const put = (val, n) => { for (let i = n - 1; i >= 0; i--) bits.push((val >>> i) & 1); };
  put(4, 4); put(bytes.length, v <= 9 ? 8 : 16);
  for (const b of bytes) put(b, 8);
  put(0, Math.min(4, cap * 8 - bits.length));
  while (bits.length % 8) bits.push(0);
  const data = [];
  for (let i = 0; i < bits.length; i += 8) data.push(bits.slice(i, i + 8).reduce((a, b) => (a << 1) | b, 0));
  for (let pad = 0xec; data.length < cap; pad ^= 0xec ^ 0x11) data.push(pad);
  // Split into blocks (the short ones first), add error correction, interleave.
  const { ecc, blocks, total } = blocksOf(v), shortLen = Math.floor(total / blocks), nShort = blocks - (total % blocks);
  const dBlocks = [], eBlocks = [];
  for (let i = 0, k = 0; i < blocks; i++) {
    const len = shortLen - ecc + (i < nShort ? 0 : 1), d = data.slice(k, k + len); k += len;
    dBlocks.push(d); eBlocks.push(rsRemainder(d, ecc));
  }
  const out = [];
  for (let i = 0; i <= shortLen - ecc; i++) for (const d of dBlocks) if (i < d.length) out.push(d[i]);
  for (let i = 0; i < ecc; i++) for (const e of eBlocks) out.push(e[i]);
  return out;
}

function penalty(m) {
  const n = m.length; let p = 0, dark = 0;
  const line = get => {
    let run = 1;
    for (let i = 1; i <= n; i++) {
      if (i < n && get(i) === get(i - 1)) { run++; continue; }
      if (run >= 5) p += run - 2;
      run = 1;
    }
    const pat = [1, 0, 1, 1, 1, 0, 1];
    for (let i = 0; i + 7 <= n; i++) {
      if (!pat.every((b, k) => get(i + k) === !!b)) continue;
      const light = (a, b) => { for (let k = a; k < b; k++) if (k >= 0 && k < n && get(k)) return false; return true; };
      if (light(i - 4, i) || light(i + 7, i + 11)) p += 40;
    }
  };
  for (let y = 0; y < n; y++) { line(x => m[y][x]); line(x => m[x][y]); }
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) {
    if (m[y][x]) dark++;
    if (x < n - 1 && y < n - 1 && m[y][x] === m[y][x + 1] && m[y][x] === m[y + 1][x] && m[y][x] === m[y + 1][x + 1]) p += 3;
  }
  return p + 10 * Math.floor(Math.abs(dark * 100 / (n * n) - 50) / 5);
}

// encode(text) -> {version, size, mask, modules[y][x] (true is dark)}. Throws past 213 bytes.
export function encode(text) {
  const bytes = [...new TextEncoder().encode(text)];
  let v = 1;
  while (v <= 10 && dataCodewords(v) * 8 < 4 + (v <= 9 ? 8 : 16) + bytes.length * 8) v++;
  if (v > 10) throw new Error('too long for a QR code here');
  const size = v * 4 + 17, fn = functionMap(v), cw = codewords(bytes, v), order = dataOrder(v, fn);
  const base = Array.from({ length: size }, () => new Array(size).fill(false));
  const set = (x, y, on) => { base[y][x] = on; };
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]])
    for (let dy = -4; dy <= 4; dy++) for (let dx = -4; dx <= 4; dx++) {
      const x = cx + dx, y = cy + dy, d = Math.max(Math.abs(dx), Math.abs(dy));
      if (x >= 0 && y >= 0 && x < size && y < size) set(x, y, d !== 2 && d !== 4);
    }
  for (let i = 8; i < size - 8; i++) { set(6, i, i % 2 === 0); set(i, 6, i % 2 === 0); }
  const a = ALIGN[v], last = a.length - 1;
  a.forEach((ay, i) => a.forEach((ax, j) => {
    if ((i === 0 && j === 0) || (i === 0 && j === last) || (i === last && j === 0)) return;
    for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++) set(ax + dx, ay + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1);
  }));
  if (v >= 7) {
    const vb = versionBits(v);
    for (let i = 0; i < 18; i++) { const on = ((vb >> i) & 1) === 1, p = size - 11 + (i % 3), q = Math.floor(i / 3); set(p, q, on); set(q, p, on); }
  }
  order.forEach(([x, y], i) => { if (i < cw.length * 8) set(x, y, ((cw[i >> 3] >> (7 - (i & 7))) & 1) === 1); });
  let best = null;
  for (let mask = 0; mask < 8; mask++) {
    const m = base.map(r => r.slice());
    for (const [x, y] of order) if (MASKS[mask](x, y)) m[y][x] = !m[y][x];
    const f = formatBits(mask), bit = i => ((f >> i) & 1) === 1;
    for (let i = 0; i <= 5; i++) m[i][8] = bit(i);
    m[7][8] = bit(6); m[8][8] = bit(7); m[8][7] = bit(8);
    for (let i = 9; i < 15; i++) m[8][14 - i] = bit(i);
    for (let i = 0; i < 8; i++) m[8][size - 1 - i] = bit(i);
    for (let i = 8; i < 15; i++) m[size - 15 + i][8] = bit(i);
    m[size - 8][8] = true; // the dark module
    const p = penalty(m);
    if (!best || p < best.p) best = { p, mask, m };
  }
  return { version: v, size, mask: best.mask, modules: best.m };
}

// svg(text) -> an <svg> string, black on white with the four-module quiet zone scanners need.
export function svg(text) {
  const { size, modules } = encode(text), n = size + 8;
  let d = '';
  modules.forEach((row, y) => row.forEach((on, x) => { if (on) d += `M${x + 4} ${y + 4}h1v1h-1z`; }));
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n} ${n}" shape-rendering="crispEdges" role="img" aria-label="Pairing QR code"><rect width="${n}" height="${n}" fill="#fff"/><path d="${d}" fill="#000"/></svg>`;
}
