// The colours of the overview windows in the light theme: chosen in settings or taken from the system, the values are the same.
// Run: node --test desktop/ui/overview-colours.test.js
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const sheet = (name) => fs.readFileSync(path.join(__dirname, name), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
const css = sheet("v4-overview.css"), tokens = sheet("tokens.css");
const vars = (body) => Object.fromEntries([...body.matchAll(/(--[a-z][\w-]*):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]));
// every block with this selector, the later one winning
const rule = (text, selector) => Object.assign({}, ...text.split(`${selector} {`).slice(1).map((rest) => vars(rest.slice(0, rest.indexOf("}")))));
const luminance = (hex) => { const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
const chosen = rule(tokens, ':root[data-theme="light"]'), system = rule(tokens, ':root:not([data-theme="dark"])');
// the colours of small text in the windows; each is a shared colour of tokens.css
const small = Object.entries(vars(css.match(/:root \{([^}]*--ov-red[^}]*)\}/)[1]));
const shared = (value) => value.match(/^var\((--nc-[\w-]+)\)$/)?.[1];

test("every light colour is set for the chosen and for the system light theme", () => {
  assert.ok(small.length);
  for (const [name, value] of small) {
    assert.ok(shared(value), `${name} ${value}`);
    assert.match(chosen[shared(value)] || "", /^#[0-9a-f]{6}$/, name);
    assert.equal(system[shared(value)], chosen[shared(value)], name);
  }
  // and no rule of the sheet changes one of them for the chosen light theme alone
  assert.doesNotMatch(css, /\[data-theme="light"\] (?!\.ov-wrap)[^{]*\{[^}]*color:/);
});

test("small coloured text reads on a white panel (4.5:1)", () => {
  for (const [name, value] of small) assert.ok(1.05 / (luminance(chosen[shared(value)]) + 0.05) >= 4.5, `${name} ${value}`);
});

test("no rule reads a colour that is not defined", () => assert.doesNotMatch(css, /var\(--text[,)]/));
