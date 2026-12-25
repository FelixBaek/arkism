// The overview's colours in the light theme: chosen in settings or taken from the system, the values must be the same.
// Run: node --test desktop/ui/overview-colours.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const css = fs.readFileSync(path.join(__dirname, "v4-overview.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
const vars = (body) => Object.fromEntries([...body.matchAll(/(--ov-[a-z-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));
const rule = (selector) => { const at = css.indexOf(`${selector} {`) + selector.length + 2; return vars(css.slice(at, css.indexOf("}", at))); };
const luminance = (hex) => { const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };

test("every light colour is set for the chosen and for the system light theme", () => {
  for (const what of ["", " .ov-wrap", " :is(.ov-win-tag.ov-tag-p, .ov-win-dream)"]) {
    const chosen = rule(`:root[data-theme="light"]${what}`);
    assert.ok(Object.keys(chosen).length, what);
    assert.deepEqual(rule(`:root:not([data-theme="dark"])${what}`), chosen, what);
  }
});

test("small coloured text reads on a white panel (4.5:1)", () => {
  for (const [name, value] of Object.entries(rule(':root[data-theme="light"]')).filter(([, v]) => v.startsWith("#")))
    assert.ok(1.05 / (luminance(value) + 0.05) >= 4.5, `${name} ${value}`);
});

test("no rule reads a colour that is not defined", () => assert.doesNotMatch(css, /var\(--text[,)]/));
