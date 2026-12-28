// Optional offline smoke check. Run after build.ps1 with Playwright and Chrome.
const { chromium } = require("playwright");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const assert = require("node:assert/strict");
const path = require("node:path");
const test = require("node:test");

test("local pairing form, QR decoder and LAN validation", {timeout: 40000}, async () => {
  const child = spawn(path.join(__dirname,"dist","xiaozhuaji-mcp.exe"), ["-headless"], {windowsHide:true});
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
    assert.deepEqual(errors,[]);
  } finally {
    child.stdin.end();
    if (browser) await browser.close();
  }
});
