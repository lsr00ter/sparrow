// A provider's As sent menu in its editor's Advanced (provider.AsSent): the
// wire a request to its models goes out on. Default is no profile: each
// request goes as the client that sent it wrote it — Claude Code's Messages
// wire, or Codex's Responses one — where magpie holds that wire and the
// provider can carry it, and as magpie's own build for anything else. A
// profile pins one wire for every client: it names both the API and the
// client the request is sent as — Claude Code's Messages API, or Codex's
// Responses API — and decides the head's lines in their order and case, the
// body's identity fields and the TLS hello, and a request in another API is
// translated into it. app.js imports this when the editor draws the row, so
// it weighs nothing on the core.
window.asSentFill = function fill(b, d) {
  // every profile is offered to every provider, whatever its address: one
  // this provider can't carry yet is a request the gateway refuses with the
  // reason, which the row says under the picker rather than hiding it
  const MODES = [
    ["", "Default"],
    ["magpie", "As magpie builds it"],
    ["claude", "As Claude Code"],
    ["codex", "As Codex"],
  ];
  // the values an older editor wrote: `rewrite` meant magpie's own head, which
  // it pins here; `as-sent` and `client` meant a client's own bytes, retired,
  // and read as the default — the client's own wire, or magpie's where the
  // provider can't carry it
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
