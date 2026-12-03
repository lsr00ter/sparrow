// Run with Node's test runner and Playwright on the module path; see README.md.
// Every provider's editor offers the wire its requests leave as, under
// Advanced: "As sent", picked from the app's menu (never a native select) —
// Default, magpie's own head, Claude Code's and Codex's. It is there for a
// provider of any address, one being added included: a profile names the API
// it is spoken on and the same form is where that API's endpoint is typed, so
// a plain-http provider, or a new one with nothing typed yet, still has the
// row. Picked and saved it posts asSent: "claude"; Default posts "default",
// which the server reads as the default — each request as the client that
// sent it wrote it — and the retired client-bytes values read as the default
// too; `rewrite`, which meant magpie's own head, reads as that head pinned
// and is saved as it stands. A profile the provider can't carry
// is kept, with the server's reason under the picker (asSentProblem). Every
// language, wide and narrow; the API is faked.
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
const wire = { ...base, id: "wire", name: "Wire Relay", anthropic: "https://relay.example.com", asSent: "" };
const sent = { ...base, id: "sent", name: "Sent Relay", anthropic: "https://relay.example.com", asSent: "claude" };
const plain = { ...base, id: "plain", name: "Plain Relay", chat: "http://127.0.0.1:8317/v1", asSent: "" };
const legacy = { ...base, id: "legacy", name: "Legacy Relay", anthropic: "https://relay.example.com", asSent: "rewrite" };
const refused = { ...base, id: "refused", name: "Refused Relay", chat: "http://127.0.0.1:8317/v1", asSent: "claude",
  asSentProblem: "Claude Code's profile needs an https Anthropic endpoint" };
const providers = { providers: [wire, sent, plain, legacy, refused], presets: [], excluded: [], gateway: { running: true, window: true } };

function serve(lang, posts) {
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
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

const KEYS = ["As sent", "Default", "As magpie builds it", "As Claude Code", "As Codex", "Save", "Add"];
const LANGS = ["en", "zh", "zh-TW", "ja", "de"];
const WIDTHS = [1100, 420];

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  const scenarios = {
    "a key on TLS has the row and is saved to go as Claude Code": async (page, w, posts, width) => {
      await page.locator(".row.provider", { hasText: "Wire Relay" }).click();
      await page.locator(".editor .bar").waitFor();
      assert.equal(await advanced(page).evaluate((d) => d.open), false, "Advanced stays folded while it is as by default");
      await unfold(page);
      assert.equal(await pick(page).innerText(), w["Default"]);
      assert.equal(await page.locator(".editor select").count(), 0, "no native select");
      await pick(page).scrollIntoViewIfNeeded();
      const r = await pick(page).boundingBox();
      assert.ok(r.width > 40 && r.x >= 0 && r.x + r.width <= width + 1, `the control fits: ${JSON.stringify(r)}`);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, "no sideways scroll");
      await choose(page, w, "As Claude Code");
      assert.equal(await pick(page).innerText(), w["As Claude Code"]);
      const saved = await save(page, posts, w);
      assert.equal(saved.action, "save");
      assert.equal(saved.body.id, "wire");
      assert.equal(saved.body.asSent, "claude");
    },
    "one saved as Claude Code opens so with Advanced open, and Default is saved as itself": async (page, w, posts) => {
      await page.locator(".row.provider", { hasText: "Sent Relay" }).click();
      await page.locator(".editor .bar").waitFor();
      assert.equal(await advanced(page).evaluate((d) => d.open), true, "Advanced opens with it set");
      assert.equal(await pick(page).innerText(), w["As Claude Code"]);
      await choose(page, w, "Default");
      const saved = await save(page, posts, w);
      assert.equal(saved.body.id, "sent");
      assert.equal(saved.body.asSent, "default", "the pick's own Default, which the server reads as the head it means");
    },
    "a plain http provider has the row too": async (page, w, posts) => {
      await page.locator(".row.provider", { hasText: "Plain Relay" }).click();
      await page.locator(".editor .bar").waitFor();
      await unfold(page);
      assert.equal(await pick(page).count(), 1, "its address decides nothing about the row");
      assert.equal(await pick(page).innerText(), w["Default"]);
      await choose(page, w, "As Codex");
      const saved = await save(page, posts, w);
      assert.equal(saved.body.id, "plain");
      assert.equal(saved.body.asSent, "codex");
    },
    "an older value reads as magpie's head and is saved as it stands": async (page, w, posts) => {
      await page.locator(".row.provider", { hasText: "Legacy Relay" }).click();
      await page.locator(".editor .bar").waitFor();
      assert.equal(await advanced(page).evaluate((d) => d.open), true);
      assert.equal(await pick(page).innerText(), w["As magpie builds it"], "the retired value reads as magpie's own head");
      const saved = await save(page, posts, w);
      assert.equal(saved.body.asSent, "rewrite", "what the row holds is what it saves");
    },
    "a wire the provider can't carry yet is kept, with the reason under the picker": async (page, w) => {
      await page.locator(".row.provider", { hasText: "Refused Relay" }).click();
      await page.locator(".editor .bar").waitFor();
      await unfold(page);
      assert.equal(await pick(page).innerText(), w["As Claude Code"]);
      const why = page.locator(".editor button.as-sent + .model-hint.warn");
      assert.equal(await why.count(), 1, "the reason is shown, not the row hidden");
      assert.equal((await why.innerText()).trim(), refused.asSentProblem);
      assert.equal(await pick(page).getAttribute("title"), refused.asSentProblem, "and it is the pick's tip");
    },
    "one being added has the row before any address is typed, and Add saves the pick": async (page, w, posts) => {
      await page.locator("#addProvider").click();
      await page.locator('#addSheet [data-pick="custom"]').click();
      await page.locator(".editor .bar").waitFor();
      await unfold(page);
      assert.equal(await pick(page).count(), 1, "a new provider has the row with nothing typed");
      assert.equal(await pick(page).innerText(), w["Default"]);
      await page.locator(".editor input").first().fill("Row Test");
      await page.locator(".editor input.base-url").fill("https://relay.example.com/v1");
      await choose(page, w, "As Claude Code");
      const saved = await save(page, posts, w, "Add");
      assert.equal(saved.action, "save");
      assert.equal(saved.body.name, "Row Test");
      assert.equal(saved.body.asSent, "claude");
    },
  };
  for (const [name, run] of Object.entries(scenarios)) {
    test(`${engine}: ${name}`, async (t) => {
      assert(["chromium", "webkit"].includes(engine), "BROWSER must be chromium or webkit");
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      for (const lang of LANGS) for (const width of WIDTHS) {
        await t.test(lang + " " + width, async () => {
          const ctx = await browser.newContext({ viewport: { width, height: 760 }, reducedMotion: "reduce" });
          const page = await ctx.newPage();
          page.setDefaultTimeout(5000);
          const errors = [];
          page.on("pageerror", (e) => errors.push(e.message));
          const posts = [];
          await page.route("**/*", serve(lang, posts));
          try {
            await page.goto("http://magpie.test/?view=providers");
            const w = await page.evaluate(([lang, ks]) => Object.fromEntries(ks.map((k) => [k, (I18N[lang] || {})[k] || k])), [lang, KEYS]);
            if (lang !== "en") {
              const missing = await page.evaluate(([lang, ks]) => ks.filter((k) => !(I18N[lang] || {})[k]), [lang, KEYS]);
              assert.deepEqual(missing, [], `every string has its ${lang}`);
            }
            await run(page, w, posts, width);
            assert.deepEqual(errors, []);
          } finally {
            if (process.env.ARTIFACT_DIR) {
              await fs.mkdir(process.env.ARTIFACT_DIR, { recursive: true });
              await page.screenshot({ path: path.join(process.env.ARTIFACT_DIR, `${engine}-${lang}-${width}-as-sent.png`), fullPage: true }).catch(() => {});
            }
            await ctx.close();
          }
        });
      }
    });
  }
}

const advanced = (page) => page.locator(".editor details.advanced");
const pick = (page) => page.locator(".editor button.as-sent");

async function unfold(page) {
  await advanced(page).waitFor({ state: "attached" });
  if (!(await advanced(page).evaluate((d) => d.open))) await advanced(page).locator(":scope > summary").click();
}

async function choose(page, w, name) {
  await pick(page).scrollIntoViewIfNeeded();
  await pick(page).click();
  await page.locator(".proto-menu .pm-item").first().waitFor();
  assert.equal(await page.locator(".proto-menu .pm-item").count(), 4, "every wire is offered");
  const r = await page.locator(".proto-menu").boundingBox();
  assert.ok(r.x >= 0 && r.x + r.width <= (page.viewportSize().width + 1), `the menu fits: ${JSON.stringify(r)}`);
  await page.locator(".proto-menu .pm-item", { hasText: w[name] }).click();
  await page.locator(".proto-menu").waitFor({ state: "detached" });
}

async function save(page, posts, w, name = "Save") {
  const n = posts.length;
  await page.locator(".editor .bar").getByRole("button", { name: w[name], exact: true }).click();
  for (let i = 0; i < 60 && posts.length === n; i++) await page.waitForTimeout(50);
  assert.equal(posts.length, n + 1, "the form posted its provider");
  return posts.at(-1);
}
