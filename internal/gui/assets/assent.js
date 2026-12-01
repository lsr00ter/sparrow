// A provider's As sent menu in its editor's Advanced (provider.AsSent): the
// wire every request to its models goes out on. A profile names both the API
// and the client it is sent as — Claude Code's Messages API, or Codex's
// Responses API — and decides the head's lines in their order and case, the
// body's identity fields and the TLS hello. It applies whichever API the
// client spoke: a request in another API is translated into it. app.js
// imports this when the editor draws the row, so it weighs nothing on the
// core.
window.asSentFill = function fill(b, d) {
  // only the profiles this provider can carry are offered; a provider that
  // says nothing (one being added, its address not read yet) offers them all
  const offers = d.asSentOffers && d.asSentOffers.length ? new Set(d.asSentOffers) : null;
  const MODES = [
    ["", "Default"],
    ["magpie", "As magpie builds it"],
    ["claude", "As Claude Code"],
    ["codex", "As Codex"],
  ].filter(([v]) => !offers || v === "" || offers.has(v));
  // the values an older editor wrote: both meant a client's own bytes, which
  // are retired, and a request goes as its route's wire — magpie's own here
  const LEGACY = { "rewrite": "magpie", "as-sent": "", "client": "" };
  const held = () => LEGACY[d.asSent] || d.asSent || "";
  const now = () => MODES.find(([v]) => v === held()) || MODES[0];
  b.type = "button";
  b.setAttribute("aria-haspopup", "menu");
  b.setAttribute("aria-expanded", "false");
  b.replaceChildren(el("span", "", t(now()[1])), svg(CHEV, 11, 1.6));
  // a profile the provider can't carry is a request the gateway refuses.
  // Say so under the picker, rather than leaving the row looking settled
  let problem = null;
  if (d.asSentProblem) {
    problem = el("span", "model-hint warn", d.asSentProblem);
    b.after(problem);
    b.title = d.asSentProblem;
  }
  b.onclick = (e) => {
    e.stopPropagation();
    if (b.classList.contains("open")) return closeProtoMenu();
    openProtoMenu(b, MODES.map(([v, name]) => ({ v, name })), now()[0], (v) => {
      d.asSent = v;
      b.firstChild.textContent = t(now()[1]);
      // the reason was about the value just replaced
      if (problem) problem.style.display = "none";
    }, "As sent", "sess-menu");
  };
};
