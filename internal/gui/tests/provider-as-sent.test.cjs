// Run with Node's test runner and Playwright on the module path; see README.md.
// A user whose relay reads Claude Code's own request alone says so under
// Advanced: "As sent", magpie builds it by default, As the client sent it
// picked from the app's menu (never a native select). Picked and saved, it
// posts asSent: "as-sent"; one saved so opens with Advanced open and the
// pick shown, and Default posts "default", which the form's empty state
// needs to say (an absent field keeps the saved value). A provider that
// can't send so — plain http, another API — has no row at all. Every
// language, wide and narrow.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const base = {
  icon: "generic", chat: "", responses: "", catalog: "",
  models: [{ id: "glm-5", name: "glm-5", on: true }], agents: [], fallback: [], headers: {},
  key: { set: true, masked: "sk-…agg" }, keyList: [], balanceToken: { takes: false, set: false }, proxy: "", searches: false,
};
const wire = { ...base, id: "wire", name: "Wire Relay", anthropic: "https://relay.example.com", asSent: "", takesAsSent: true };
const sent = { ...base, id: "sent", name: "Sent Relay", anthropic: "https://relay.example.com", asSent: "as-sent", takesAsSent: true };
const built = { ...base, id: "built", name: "Built Relay", anthropic: "https://relay.example.com", asSent: "rewrite", takesAsSent: true };
const plain = { ...base, id: "plain", name: "Plain Relay", chat: "http://127.0.0.1:8317/v1", asSent: "", takesAsSent: false };

function serve(lang, posts) {
  const providers = { providers: [wire, sent, built, plain], presets: [], excluded: [], gateway: { running: true, window: true } };
  const state = { agents: [], profiles: [], settings: { lang, theme: "light" } };
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json(state);
    if (url.pathname === "/api/providers") return json(providers);
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname.startsWith("/api/provider/") && route.request().method() === "POST") {
      posts.push({ action: url.pathname.slice("/api/provider/".length), body: route.request().postDataJSON() });
      return json(providers);
    }
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const strings = ["As sent", "Default", "As the client sent it", "As magpie builds it"];

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const lang of ["en", "zh", "zh-TW", "ja", "de"]) {
    for (const width of [1100, 420]) {
      const open = async (t, name) => {
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        let page;
        t.after(async () => {
          if (process.env.ARTIFACT_DIR && page) {
            await fs.mkdir(process.env.ARTIFACT_DIR, { recursive: true });
            await page.screenshot({ path: path.join(process.env.ARTIFACT_DIR, `${engine}-${lang}-${width}-${name}-as-sent.png`), fullPage: true });
          }
          await browser.close();
        });
        page = await (await browser.newContext({ viewport: { width, height: 760 }, reducedMotion: "reduce" })).newPage();
        page.setDefaultTimeout(5000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [];
        page.on("pageerror", (e) => errors.push(e.message));
        const posts = [];
        await page.route("**/*", serve(lang, posts));
        await page.goto("http://magpie.test/?view=providers");
        const w = await page.evaluate(([lang, ks]) => Object.fromEntries(ks.map((k) => [k, (I18N[lang] || {})[k] || k])), [lang, [...strings, "Save"]]);
        await page.locator(".row.provider", { hasText: name }).click();
        await page.locator(".editor .bar").waitFor();
        return { page, errors, posts, w };
      };
      const adv = (page) => page.locator(".editor details.advanced");
      const unfold = async (page) => {
        await adv(page).waitFor({ state: "attached" });
        if (!(await adv(page).evaluate((d) => d.open))) await adv(page).locator(":scope > summary").click();
      };
      const pick = (page) => page.locator(".editor button.as-sent");
      const choose = async (page, w, name) => {
        await pick(page).scrollIntoViewIfNeeded();
        await pick(page).click();
        const item = page.locator(".proto-menu .pm-item", { hasText: w[name] });
        assert.equal(await page.locator(".proto-menu .pm-item").count(), 3);
        const r = await page.locator(".proto-menu").boundingBox();
        assert.ok(r.x >= 0 && r.x + r.width <= width + 1, `the menu fits: ${JSON.stringify(r)}`);
        await item.click();
        await page.locator(".proto-menu").waitFor({ state: "detached" });
      };
      const save = async (page, posts, w) => {
        const n = posts.length;
        await page.locator(".editor .bar").getByRole("button", { name: w.Save, exact: true }).click();
        for (let i = 0; i < 50 && posts.length === n; i++) await page.waitForTimeout(50);
        return posts.at(-1);
      };

      test(`${engine} ${lang} ${width}: a provider of a key on TLS builds the request by default, and is saved to send it as the client did`, async (t) => {
        const { page, errors, posts, w } = await open(t, "Wire Relay");
        if (lang !== "en") {
          const missing = await page.evaluate(([lang, ks]) => ks.filter((k) => !(I18N[lang] || {})[k]), [lang, strings]);
          assert.deepEqual(missing, [], `every string has its ${lang}`);
        }
        assert.equal(await adv(page).evaluate((d) => d.open), false, "Advanced stays folded while it is as by default");
        await unfold(page);
        assert.equal(await pick(page).innerText(), w["Default"]);
        assert.equal(await page.locator(".editor select").count(), 0, "no native select");
        await pick(page).scrollIntoViewIfNeeded();
        const r = await pick(page).boundingBox();
        assert.ok(r.width > 40 && r.x >= 0 && r.x + r.width <= width, `the control fits: ${JSON.stringify(r)}`);
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, "no sideways scroll");
        await choose(page, w, "As the client sent it");
        assert.equal(await pick(page).innerText(), w["As the client sent it"]);
        const saved = await save(page, posts, w);
        assert.equal(saved.action, "save");
        assert.equal(saved.body.id, "wire");
        assert.equal(saved.body.asSent, "as-sent");
        assert.deepEqual(errors, []);
      });

      test(`${engine} ${lang} ${width}: one saved as the client sent it opens so with Advanced open, and Default is saved as itself`, async (t) => {
        const { page, errors, posts, w } = await open(t, "Sent Relay");
        assert.equal(await adv(page).evaluate((d) => d.open), true, "Advanced opens with it set");
        assert.equal(await pick(page).innerText(), w["As the client sent it"]);
        await choose(page, w, "Default");
        const saved = await save(page, posts, w);
        assert.equal(saved.body.id, "sent");
        assert.equal(saved.body.asSent, "default", "the form's empty state is said, so an undrawn row keeps the saved value");
        assert.deepEqual(errors, []);
      });

      test(`${engine} ${lang} ${width}: one saved as magpie builds it keeps that on Save, and a provider that can't send so has no row`, async (t) => {
        {
          const { page, errors, posts, w } = await open(t, "Built Relay");
          assert.equal(await adv(page).evaluate((d) => d.open), true);
          assert.equal(await pick(page).innerText(), w["As magpie builds it"]);
          const saved = await save(page, posts, w);
          assert.equal(saved.body.asSent, "rewrite");
          assert.deepEqual(errors, []);
        }
        const { page, errors } = await open(t, "Plain Relay");
        await unfold(page);
        assert.equal(await pick(page).count(), 0, "plain http has no hello to speak");
        assert.deepEqual(errors, []);
      });
    }
  }
}
