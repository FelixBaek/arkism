// Verify a candidate file disclosure in a fresh browser against synthetic read-only responses.
const path = require("node:path"), fs = require("node:fs"), assert = require("node:assert/strict");
const {chromium} = require(process.env.PLAYWRIGHT_CORE_PATH || path.resolve(__dirname,"../frontend/node_modules/playwright-core"));
(async()=>{
  const browser = await chromium.launch({headless:true,...(process.env.CHROMIUM_PATH?{executablePath:process.env.CHROMIUM_PATH}:{})});
  try {
    const page = await browser.newPage();
    const modules = new Set(["testdata/skill-history-fixture.mjs","modules/skillFileHistory.mjs","modules/skillSelectionView.mjs","modules/skillReferenceContext.mjs","modules/skillReferencePaths.mjs"]);
    await page.route("http://127.0.0.1/**", route=>{
      const name = new URL(route.request().url()).pathname.slice(1);
      if (modules.has(name)) return route.fulfill({contentType:"text/javascript",body:fs.readFileSync(path.resolve(__dirname,"../ui",name),"utf8")});
      return name ? route.abort() : route.fulfill({contentType:"text/html; charset=utf-8",body:"<!DOCTYPE html><html lang=ko><title>Skill file history</title><body></body></html>"});
    });
    await page.goto("http://127.0.0.1/");
    await page.evaluate(async()=>{
      const {historyFixture} = await import("/testdata/skill-history-fixture.mjs");
      const el = (tag,cls,text)=>{const node=document.createElement(tag);node.className=cls||"";node.textContent=text||"";return node;};
      const fixture = await historyFixture(el);window.historyTest = fixture.control;document.body.append(fixture.panel);
    });
    assert.equal(await page.evaluate(()=>window.historyTest.requests.length),0);
    await page.getByText("찾기",{exact:true}).click();
    const summary = page.locator("details details summary");
    await summary.waitFor();assert.match(await summary.textContent(),/@1.*후보/);
    const content = page.getByText("synthetic guide 417",{exact:true});
    assert.equal(await content.count(),0);await summary.click();await content.waitFor();
    await summary.click();await page.evaluate(()=>{window.historyTest.denied=true;});
    await summary.click();await page.getByText(/접근 권한/).waitFor();assert.equal(await content.count(),0);
    await page.evaluate(async()=>{
      const {referenceContext,referenceMentions}=await import("/modules/skillReferenceContext.mjs");
      const name="references/example.md", text="A sample directory:\n\n```text\nrefs/\n```\n\nUse "+name+" here.\n<em>literal markup</em>";
      const el=(tag,cls,value)=>{const n=document.createElement(tag);n.className=cls||"";n.textContent=value||"";return n;};
      const deps={el,raw:n=>n,state:{scope:{project_id:"test"}}};
      document.body.replaceChildren(referenceContext(deps,name,referenceMentions(text,name),async()=>{
        if (window.historyTest.denied) throw Error("denied");
        return {text,repositoryDir:""};
      }));
      window.historyTest.denied=false;
    });
    const context=page.locator("summary");assert.match(await context.textContent(),/SKILL.md L7/);
    assert.equal(await page.locator("pre").count(),0);
    await context.focus();await page.keyboard.press("Enter");await page.locator("pre").waitFor();
    assert.match(await page.locator("pre").textContent(),/L1 \| A sample directory/);
    assert.match(await page.locator("pre").textContent(),/› L7 \| Use references/);
    assert.equal(await page.locator("em").count(),0);
    await context.click();await page.locator("pre").waitFor({state:"detached"});
    await page.evaluate(()=>{window.historyTest.denied=true;});
    await context.click();await page.getByText(/접근 권한/).waitFor();assert.equal(await page.locator("pre").count(),0);
  } finally {await browser.close();}
})().catch(err=>{console.error(err);process.exitCode=1;});
