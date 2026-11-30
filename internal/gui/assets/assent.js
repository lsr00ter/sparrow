// A provider's As sent menu in its editor's Advanced (provider.AsSent): the
// one profile every request to it wears — magpie's own head (the default, and
// what magpie sent before any of this existed), Claude Code's, Codex's, or the
// client's own bytes — the head's lines in their order and case, the body and
// the TLS hello — for a relay that reads one client alone and turns away
// anything it didn't write. A named profile is client-agnostic: it applies
// whatever sent the request. Only the last one passes a client's identity
// through, and it is opt-in. app.js imports this when the editor draws the
// row, so it weighs nothing on the core.
window.asSentFill = function fill(b, d) {
  // only the profiles this provider can carry are offered; a provider that
  // says nothing (one being added, its address not read yet) offers them all
  const offers = d.asSentOffers && d.asSentOffers.length ? new Set(d.asSentOffers) : null;
  const MODES = [
    ["", "Default"],
    ["magpie", "As magpie builds it"],
    ["claude", "As Claude Code"],
    ["codex", "As Codex"],
    ["client", "As the client sent it"],
  ].filter(([v]) => !offers || v === "" || offers.has(v));
  // the two names an older editor wrote mean what their neighbours mean now
  const LEGACY = { "rewrite": "magpie", "as-sent": "client" };
  const held = () => LEGACY[d.asSent] || d.asSent || "";
  const now = () => MODES.find(([v]) => v === held()) || MODES[0];
  b.type = "button";
  b.setAttribute("aria-haspopup", "menu");
  b.setAttribute("aria-expanded", "false");
  b.replaceChildren(el("span", "", t(now()[1])), svg(CHEV, 11, 1.6));
  b.onclick = (e) => {
    e.stopPropagation();
    if (b.classList.contains("open")) return closeProtoMenu();
    openProtoMenu(b, MODES.map(([v, name]) => ({ v, name })), now()[0], (v) => {
      d.asSent = v;
      b.firstChild.textContent = t(now()[1]);
    }, "As sent", "sess-menu");
  };
};
