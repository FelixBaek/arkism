// Verify native keyboard disclosure in Chromium with synthetic text, no service.
const path = require("node:path"), fs = require("node:fs"), assert = require("node:assert/strict");
const {chromium} = require(process.env.PLAYWRIGHT_CORE_PATH || path.resolve(__dirname,"../frontend/node_modules/playwright-core"));
(async () => {
  const browser = await chromium.launch({headless:true,...(process.env.CHROMIUM_PATH?{executablePath:process.env.CHROMIUM_PATH}:{})});
  try {
    const page=await browser.newPage();
    await page.route("http://127.0.0.1/**",route=>{
      if(route.request().url().endsWith("/diff.mjs")) return route.fulfill({contentType:"text/javascript",body:fs.readFileSync(path.resolve(__dirname,"../ui/modules/skillLineDiff.mjs"),"utf8")});
      return route.fulfill({contentType:"text/html; charset=utf-8",body:"<!doctype html><html lang=ko><title>Diff test</title><body></body></html>"});
    });
    await page.goto("http://127.0.0.1/");
    await page.evaluate(async()=>{
      const {renderLineDiff}=await import("/diff.mjs");
      const el=(tag,cls,text)=>{const e=document.createElement(tag);e.className=cls||"";e.textContent=text||"";return e;};
      const middle="같은 지침\n".repeat(600);
      document.body.append(renderLineDiff({el,raw:x=>x},[{id:"가",version:1,body:"앞\n"+middle+"보내지 마세요."},{id:"나",version:1,body:"서문\n"+middle+"보내세요."}]));
    });
    const fold=page.locator(".skill-diff-fold"), code=fold.locator("pre");
    assert.equal(await code.isVisible(),false);
    await page.keyboard.press("Tab");
    assert.equal(await page.evaluate(()=>document.activeElement.tagName),"SUMMARY");
    await page.keyboard.press("Enter"); assert.equal(await code.isVisible(),true);
    await page.keyboard.press("Tab"); assert.equal(await code.evaluate(e=>document.activeElement===e),true);
    await page.keyboard.press("Shift+Tab"); await page.keyboard.press("Space");
    assert.equal(await code.isVisible(),false);
    assert.ok(await page.getByText("보내세요.",{exact:true}).isVisible());
  } finally { await browser.close(); }
})().catch(e=>{console.error(e);process.exitCode=1;});
