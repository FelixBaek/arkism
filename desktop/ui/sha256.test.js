// modules/sha256.mjs: the same hash with and without the browser's own crypto.
const test = require("node:test");
const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");

test("without crypto.subtle (plain http) the hash is the same", async (t) => {
  const { sha256 } = await import("./modules/sha256.mjs");
  const own = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  t.after(() => Object.defineProperty(globalThis, "crypto", own));
  const samples = ["", "abc", "한글 😀\n", ...[54, 55, 56, 63, 64, 65, 119, 120, 5000].map((n) => "a".repeat(n)), Uint8Array.from({ length: 300 }, (_, i) => i)];
  for (const crypto of [own.value ?? globalThis.crypto, {}, undefined]) {
    Object.defineProperty(globalThis, "crypto", { configurable: true, value: crypto });
    for (const s of samples) assert.equal(await sha256(s), createHash("sha256").update(s).digest("hex"), `${s.length} with ${crypto ? Object.keys(crypto) : crypto}`);
  }
});
