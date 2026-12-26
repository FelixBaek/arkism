// SHA-256 as hex. Browsers offer crypto.subtle only on https and on this computer; a server opened over plain http by
// its name has none, and a text that nobody can compare with its record must not look like one without a change.
const K = [], H = [];
for (let n = 2; K.length < 64; n++) { // the first 32 bits of the fractional parts of the primes' cube and square roots
  if (Array.from({ length: Math.floor(Math.sqrt(n)) - 1 }, (_, i) => i + 2).some((d) => n % d === 0)) continue;
  if (H.length < 8) H.push((Math.sqrt(n) % 1) * 2 ** 32 >>> 0);
  K.push((Math.cbrt(n) % 1) * 2 ** 32 >>> 0);
}
const turn = (x, n) => x >>> n | x << 32 - n;

function block(state, view, at, w) {
  for (let i = 0; i < 64; i++) {
    if (i < 16) { w[i] = view.getUint32(at + i * 4); continue; }
    const x = w[i - 15], y = w[i - 2];
    w[i] = w[i - 16] + w[i - 7] + (turn(x, 7) ^ turn(x, 18) ^ x >>> 3) + (turn(y, 17) ^ turn(y, 19) ^ y >>> 10) | 0;
  }
  let [a, b, c, d, e, f, g, h] = state;
  for (let i = 0; i < 64; i++) {
    const s = h + (turn(e, 6) ^ turn(e, 11) ^ turn(e, 25)) + (e & f ^ ~e & g) + K[i] + w[i] | 0;
    const t = (turn(a, 2) ^ turn(a, 13) ^ turn(a, 22)) + (a & b ^ a & c ^ b & c) | 0;
    [h, g, f, e, d, c, b, a] = [g, f, e, d + s | 0, c, b, a, s + t | 0];
  }
  [a, b, c, d, e, f, g, h].forEach((x, i) => { state[i] = state[i] + x | 0; });
}

function digest(bytes) {
  const size = Math.ceil((bytes.length + 9) / 64) * 64, padded = new Uint8Array(size), view = new DataView(padded.buffer);
  padded.set(bytes); padded[bytes.length] = 0x80;
  view.setUint32(size - 8, Math.floor(bytes.length / 2 ** 29)); view.setUint32(size - 4, bytes.length << 3);
  const state = Int32Array.from(H), w = new Int32Array(64);
  for (let at = 0; at < size; at += 64) block(state, view, at, w);
  state.forEach((x, i) => view.setInt32(i * 4, x));
  return padded.subarray(0, 32);
}

/** @param {string | ArrayBuffer | Uint8Array<ArrayBuffer>} data @returns {Promise<string>} */
export async function sha256(data) {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : new Uint8Array(data);
  const hash = globalThis.crypto?.subtle ? new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)) : digest(bytes);
  return Array.from(hash, (b) => b.toString(16).padStart(2, "0")).join("");
}
