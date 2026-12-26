// Real product DOM, bounded fake API, keyboard and measured rows. No product data.
const fs = require("node:fs"), path = require("node:path"), assert = require("node:assert/strict");
const { chromium } = require(process.env.PLAYWRIGHT_CORE_PATH || path.resolve(__dirname, "../frontend/node_modules/playwright-core"));
const output = process.env.ARKISM_LIST_EVIDENCE || path.join(require("node:os").tmpdir(), "arkism-list-evidence");
fs.mkdirSync(output, { recursive: true });
const ui = path.resolve(process.env.ARKISM_UI_DIRECTORY || path.resolve(__dirname, "../ui"));
(async () => {
  const browser = await chromium.launch({ headless: true, ...(process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {}) });
  const page = await browser.newPage({ locale: "ko-KR", viewport: { width: 1440, height: 1000 } });
  page.setDefaultTimeout(12000);
  const errors = []; page.on("pageerror", error => errors.push(error.message));
  try {
    await page.route("**/*", async route => {
      const url = new URL(route.request().url());
      if (url.origin !== "https://arkism.fixture") return route.abort();
      const file = path.resolve(ui, "." + (url.pathname === "/" ? "/index.html" : decodeURIComponent(url.pathname)));
      if (!file.startsWith(ui + path.sep)) return route.abort();
      try { await route.fulfill({ body: fs.readFileSync(file), contentType: { ".html": "text/html", ".mjs": "application/javascript", ".js": "application/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" }[path.extname(file)] || "application/octet-stream" }); }
      catch { await route.fulfill({ status: 404, body: "" }); }
    });
    await page.addInitScript(() => { localStorage.setItem("arkism.mode","local");
      window.listCalls = []; window.versionCalls = []; window.failCollection = ""; window.holdCollection = "";
      // Deterministic user-driven requests; the refresh scheduler is tested separately.
      const interval = window.setInterval;
      window.setInterval = (fn, ms, ...args) => ms === 10000 ? 0 : interval(fn, ms, ...args);
      window.__TAURI__ = { event: { listen: async () => () => {} }, core: { async invoke(command, args) {
        if (command === "app_defaults") return { local: true, updates: false };
        if (command === "local_start") return { server: "http://127.0.0.1:8091", token: "inert-fixture" };
        if (command !== "api") return null;
        const url = new URL(args.path, "https://fixture.invalid"), p = url.pathname;
        const catalog = p.endsWith("/query");
        const q = catalog ? new URLSearchParams(Object.entries(JSON.parse(args.body)).map(([k,v])=>[k,String(v)])) : url.searchParams;
        const route = catalog ? p.slice(0,-6) : p;
        let body = { items: [], next_cursor: "", authority: "data_only_untrusted" };
        if (p === "/v1/capabilities") body = { role: "human", actions: { review_list: true, review_decide: true } };
        if (p === "/v1/providers") body = { providers: [] };
        if (p.startsWith("/v1/skill_versions/")) { window.versionCalls.push(p.split("/").pop()); body = { id: p.split("/").pop(), analysis: {} }; }
        const candidateList = (q.get("state") || q.get("status")) === "conflicted" ? "conflicted" : "candidates";
        const skillList = q.get("state") === "trash" ? "skillTrash" : "skills";
        const lists = { "/v1/memories": "memories", "/v1/memory_candidates": candidateList, "/v1/skills": skillList };
        const pairs = p === "/v1/memories" && q.get("status") === "conflicted"; // 검토 asks which saved memories contradict each other: none here
        const name = pairs ? "" : lists[route] || (p === "/v1/skills/trash" ? "skillTrash" : "");
        if (name) {
          const start = Number(q.get("cursor")) || 0, limit = Number(q.get("limit"));
          window.listCalls.push({ name, start, limit });
          if (start && name === window.failCollection) { window.failCollection = ""; return { status: 503, body: JSON.stringify({ code: "dependency_unavailable" }) }; }
          if (start && name === window.holdCollection) await new Promise(resolve => { window.releaseCollection = resolve; });
          const count = name === "skillTrash" ? 180 : 5000;
          const items = Array.from({ length: Math.min(limit, count - start) }, (_, offset) => {
            const i = start + offset, id = `${name}-${String(i).padStart(5, "0")}`;
            const tail = i % 3 === 0 ? " a long line of text".repeat(15) : "";
            return { id, name: id, description: `Description ${i}`, kind: "semantic", status: { candidates: "candidate", conflicted: "conflicted" }[name] || "active", version_id: name === "skills" && i >= 50 ? `v-${i}` : "", text: `${name} ${i}${tail}`, revision: 1, created_at: "2026-10-20T00:00:00Z", updated_at: "2026-10-20T00:00:00Z", created_by_type: "human", tags: [], sources: [], skill_compatibility: {} };
          });
          body = { items, next_cursor: start + limit < count ? String(start + limit) : "", authority: "data_only_untrusted", ...(catalog ? { total: count, facets: {kinds: {}, repositories: {}, categories: {"": count}} } : {}) };
        }
        return { status: 200, body: JSON.stringify(body) };
      } } };
    });
    await page.goto("https://arkism.fixture/");
    await page.waitForFunction(() => document.querySelector("#app")?.inert === false && document.querySelector("#count-memories")?.textContent === "5000");
    // limit-1 reads are the server totals (active and idle), not list pages.
    assert.deepEqual(await page.evaluate(() => window.listCalls.filter(c => c.limit !== 1).map(c => [c.name, c.start, c.limit]).sort((a, b) => a[0].localeCompare(b[0]))), ["candidates", "conflicted", "memories", "skills", "skillTrash"].map(name => [name, 0, 50]).sort((a, b) => a[0].localeCompare(b[0])));
    await page.locator('.nav-item[data-menu="memory"]').click();
    async function next(name) {
      const foot = page.locator(`[data-collection="${name}"]`);
      await foot.getByRole("button").click();
      await page.waitForFunction(name => !document.querySelector(`[data-collection="${name}"] button`)?.disabled, name);
    }
    for (let i = 0; i < 7; i++) await next("memories");
    await page.locator(".virtual-list").waitFor();
    assert.ok(await page.locator("#table [data-id]").count() < 80);
    // The virtual list may swap its rows while it settles; a detached row reports an empty style.
    await page.waitForFunction(() => { const row = document.querySelector(".virtual-item .row"); return row?.isConnected && getComputedStyle(row, "::after").height === "1px"; });
    assert.equal(await page.evaluate(() => window.listCalls.filter(c => c.name === "memories" && c.start).length), 7);
    await page.evaluate(() => { const table = document.querySelector("#table"); table.scrollTop = 0; });
    await page.locator('[data-id="memories-00000"]').focus();
    await page.keyboard.press("End");
    await page.waitForFunction(() => document.activeElement?.dataset.id === "memories-00399");
    await page.keyboard.press("Enter");
    await page.waitForFunction(() => document.querySelector("#detail")?.textContent.includes("memories 399"));
    await page.locator('[data-id="memories-00399"]').focus(); await page.keyboard.press("Home");
    await page.waitForFunction(() => document.activeElement?.dataset.id === "memories-00000");
    for (let i = 0; i < 35; i++) await page.keyboard.press("Tab");
    assert.equal(await page.evaluate(() => document.activeElement.dataset.id), "memories-00035");
    await page.evaluate(() => { document.querySelector("#table").scrollTop = 0; });
    await page.waitForTimeout(100);
    assert.equal(await page.evaluate(() => document.activeElement.dataset.id), "memories-00035", "scroll unmounted the focused row");
    assert.ok(await page.locator("#table [data-id]").count() < 80);
    await page.setViewportSize({ width: 760, height: 900 });
    await page.evaluate(() => document.documentElement.style.setProperty("--fs", "1.5"));
    await page.waitForTimeout(150);
    await page.locator('[data-id="memories-00035"]').focus(); await page.keyboard.press("End");
    await page.waitForFunction(() => document.activeElement?.dataset.id === "memories-00399");
    assert.ok(await page.locator("#table [data-id]").count() < 80);
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.evaluate(() => document.documentElement.style.removeProperty("--fs"));
    await page.screenshot({ path: path.join(output, "memory.png") });
    // 검토 shows the first page of what waits as cards, 20 at a time, and says that more follow.
    await page.locator('[data-menu="home"]').click();
    await page.locator(".rv-card").first().waitFor();
    assert.equal(await page.locator(".rv-card").count(), 20);
    // more cards come in under the ones on screen, which stay where they are
    await page.locator(".rv-card").nth(15).scrollIntoViewIfNeeded();
    const top = () => page.evaluate(() => Math.round(document.querySelectorAll(".rv-card")[15].getBoundingClientRect().top));
    const at = await top();
    await page.evaluate(() => { const b = document.querySelector(".rv-more"); b.focus({ preventScroll: true }); b.click(); });
    assert.equal(await page.locator(".rv-card").count(), 40);
    assert.equal(await top(), at, "the list does not jump while more is drawn");
    const more = page.locator(".rv").getByRole("button", { name: "더 보기", exact: true });
    while (await more.count()) await more.click();
    assert.equal(await page.locator(".rv-card").count(), 50);
    assert.ok((await page.locator(".rv").innerText()).includes("정하면 다음 것이 이어서 나와요."));
    await page.screenshot({ path: path.join(output, "candidates.png") });
    // a double click decides one memory, never the unread next one that takes its place
    await page.evaluate(() => { window.reviews = []; const invoke = window.__TAURI__.core.invoke; window.__TAURI__.core.invoke = (c, a) => { if (c === "api" && /\/review$/.test(a.path)) window.reviews.push(a.path); return invoke(c, a); }; });
    const lead = page.locator(".rv-card").first(), first = await lead.getAttribute("data-id"), save = lead.getByRole("button", { name: "저장", exact: true });
    await save.scrollIntoViewIfNeeded(); await page.waitForTimeout(800);
    const box = await save.boundingBox();
    await page.mouse.dblclick(box.x + box.width / 2, box.y + box.height / 2, { delay: 40 });
    await page.waitForFunction((id) => !document.querySelector(`.rv-card[data-id="${id}"]`), first);
    assert.equal(await page.evaluate(() => document.querySelector(".rv-card").contains(document.activeElement)), true, "the focus is in the next card, not lost");
    const next2 = await save.boundingBox(); await page.mouse.click(next2.x + next2.width / 2, next2.y + next2.height / 2);
    await page.waitForTimeout(300);
    assert.equal((await page.evaluate(() => window.reviews)).length, 1);
    // Enter held on 고치기 (a second down is a key repeat) opens the box, adds no lines to it and saves nothing
    await page.waitForTimeout(800);
    await lead.getByRole("button", { name: "고치기", exact: true }).focus();
    await page.keyboard.down("Enter"); await page.waitForTimeout(800);
    for (let i = 0; i < 5; i++) await page.keyboard.down("Enter");
    const typed = await lead.locator("textarea").inputValue(); assert.ok(typed && !typed.includes("\n"));
    await page.keyboard.press("Tab"); // onto 고쳐서 저장, with the key still down
    for (let i = 0; i < 5; i++) await page.keyboard.down("Enter");
    await page.keyboard.up("Enter");
    assert.equal(await lead.locator("textarea").count(), 1);
    assert.equal((await page.evaluate(() => window.reviews)).length, 1);
    await lead.getByRole("button", { name: "취소", exact: true }).click();
    assert.equal(await page.locator("dialog[open]").count(), 0);
    // Skills: failure preserves rows, retry advances once; the remote cursor stays.
    await page.locator('[data-menu="skills"]').click(); // Skills is one page: no tab to pick
    await page.locator(".v4s-row").first().waitFor();
    await page.evaluate(() => window.failCollection = "skills");
    await next("skills");
    await page.locator('[data-collection="skills"]').getByRole("button", { name: "다시 불러오기", exact: true }).waitFor();
    assert.equal(await page.locator(".v4s-row").count(), 50);
    await next("skills");
    assert.equal(await page.locator(".v4s-row").count(), 100);
    await page.waitForFunction(() => window.versionCalls.includes("v-99"));
    for (let i = 0; i < 4; i++) await next("skills");
    assert.ok(await page.locator(".v4s-row").count() < 80);
    await page.screenshot({ path: path.join(output, "skills.png") });
    // 상태 lives in the 필터 bubble now: open it, pick the chip, close it again.
    async function pickState(label) {
      await page.locator(".v4s-filter-btn").first().click();
      await page.getByRole("dialog", { name: "필터" }).locator("section", { has: page.locator("h4", { hasText: /^상태$/ }) }).getByRole("button", { name: new RegExp(`^${label}`) }).click();
      await page.keyboard.press("Escape");
    }
    // 상태 has no 휴지통 chip (안 씀 already lists those); the bubble's foot leads to the trash, which is a list of its own.
    await page.locator(".v4s-filter-btn").first().click();
    assert.equal(await page.getByRole("dialog", { name: "필터" }).locator("section").getByRole("button", { name: /^휴지통/ }).count(), 0);
    await page.keyboard.press("Escape");
    await pickState("안 씀");
    await page.waitForFunction(() => /필터\s*1/.test(document.querySelector(".v4s-filter-btn")?.textContent || ""));
    await pickState("전체");
    async function revealAll() {
      for (let i = 0; i < 30; i++) {
        const status = await page.locator('[data-collection="skills"] [role="status"]').innerText();
        const counts = status.match(/불러온 (\d+)개 중 (\d+)개 표시/);
        if (!counts || Number(counts[1]) <= Number(counts[2])) return;
        await next("skills");
      }
      throw new Error("Local display limit did not advance");
    }
    // Pending next page must not repaint another screen or steal its focus.
    await revealAll(); await page.evaluate(() => { window.holdCollection = "skills"; window.releaseCollection = null; });
    await page.locator('[data-collection="skills"] button').click();
    await page.waitForFunction(() => !!window.releaseCollection);
    await page.locator('[data-menu="home"]').click();
    await page.evaluate(() => window.releaseCollection());
    await page.waitForTimeout(100);
    assert.equal(await page.locator("#app.skills-mode").count(), 0);
    assert.deepEqual(errors, []);
    const report = { loadedMemories: 400, calls: await page.evaluate(() => window.listCalls) };
    fs.writeFileSync(path.join(output, "report.json"), JSON.stringify(report, null, 2));
    console.log("Lists passed: 50 per initial collection, 400 memories windowed, variable heights/zoom/narrow viewport, End/Home/Tab/focus, candidate/conflict cursors, skill retry/virtualization, 상태 without a 휴지통 chip, candidate cards and one decision per double click, new skill version checks, late navigation.");
  } catch (error) { console.error(errors); console.error((await page.locator("body").innerText()).slice(-3500)); throw error; }
  finally { await browser.close(); }
})().catch(error => { console.error(error); process.exitCode = 1; });
