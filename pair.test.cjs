// Optional offline smoke check. Run after build.ps1 with Playwright and Chrome.
const { chromium } = require("playwright");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");
const fs = require("node:fs");

test("interrupted viewer resumes the same feed and respects manual stop", {timeout:30000}, async () => {
  const browser = await chromium.launch({channel:process.env.LENS_BROWSER || "chrome",headless:true});
  try {
    const page = await browser.newPage();
    const url = "http://127.0.0.1:43211/preview/b2358643-f097-4e11-b433-d061136c4293/";
    const errors = [];
    page.on("pageerror", err=>errors.push(err.message));
    let streams=0, checks=0;
    await page.route("**/*", route=>{
      const address = route.request().url();
      if(address===url) return route.fulfill({contentType:"text/html",body:fs.readFileSync(path.join(__dirname,"preview.html"))});
      if(address===url+"live.mjpg"){
        streams++;
        return route.fulfill({status:502});
      }
      if(address===url+"tailcat") return route.fulfill({status:++checks===1?503:204});
      return route.abort();
    });
    await page.goto(url);
    await page.locator("#status").filter({hasText:"自动重连中"}).waitFor({timeout:4000});
    await page.waitForRequest(url+"live.mjpg",{timeout:9000});
    await page.locator("#status").filter({hasText:"自动重连中"}).waitFor({timeout:4000});
    await page.locator("#toggle").click();
    await page.waitForTimeout(2500);
    assert.equal(streams,2);
    assert.equal(checks,2);
    assert.equal(await page.locator("#status").textContent(),"已停止");
    assert.deepEqual(errors,[]);
  } finally {
    await browser.close();
  }
});

test("local pairing form, QR decoder and LAN validation", {timeout: 40000}, async () => {
  const profile=fs.mkdtempSync(path.join(require("node:os").tmpdir(),"fieldlens-web-"));
  const child = spawn(process.env.LENS_CONNECTOR || path.join(__dirname,"dist","xiaozhuaji-mcp.exe"), ["-headless"], {windowsHide:true,env:{...process.env,LOCALAPPDATA:profile}});
  let browser;
  try {
    const [line] = await once(child.stderr,"data");
    const address = line.toString().trim();
    assert.ok(address.startsWith("http://127.0.0.1:"));
    browser = await chromium.launch({channel:process.env.LENS_BROWSER || "chrome",headless:true});
    const page = await browser.newPage({viewport:{width:390,height:780}});
    const errors = [];
    page.on("pageerror",e=>errors.push(e.name));
    await page.route("**/*", route => {
      const url = new URL(route.request().url());
      return url.origin === new URL(address).origin ? route.continue() : route.abort();
    });
    const status = page.waitForResponse(r=>r.url().endsWith("/status") && r.status()===200);
    await page.goto(address);
    await status;
    assert.ok(!page.url().includes("#"));
    assert.equal(await page.evaluate(()=>typeof jsQR),"function");
    assert.ok(await page.evaluate(()=>document.body.scrollWidth<=innerWidth));
    await page.fill("#address","invalid-code");
    await page.click("#go");
    await page.getByText(/配对码无效/).waitFor();
    assert.equal(await page.inputValue("#address"),"");
    await page.click("#lan");
    await page.fill("#ip","127.0.0.1");
    await page.click("#go");
    await page.getByText(/仅接受本机/).waitFor();
    let phase="suspended";
    await page.route("**/status",route=>route.fulfill({json:{phase,mode:"tailcat",fingerprint:"test-only"}}));
    await page.locator("#title").filter({hasText:"手机已关闭 MCP"}).waitFor({timeout:5000});
    assert.equal(await page.locator("#code").isVisible(),false);
    assert.equal(await page.locator("#setup").isVisible(),false);
    phase="ready";
    await page.locator("#detail").filter({hasText:"连接管理"}).waitFor({timeout:5000});
    phase="removed";
    await page.locator("#note").filter({hasText:"已停止重试"}).waitFor({timeout:5000});
    assert.equal(await page.locator("#setup").isVisible(),true);
    assert.deepEqual(errors,[]);
  } finally {
    child.stdin.end();
    if (browser) await browser.close();
    if (child.exitCode===null) await once(child,"exit");
    fs.rmSync(profile,{recursive:true,force:true});
  }
});
