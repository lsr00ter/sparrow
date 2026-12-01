// Settings › Privacy's raw-request capture, imported when the Privacy tab
// draws (app.js): the switch and the download, which deletes the file. The
// gateway writes each request as it came while the switch is on
// (gateway/dumpreq.go); keys and prompts are in it, hence the warning. It
// returns its rows, which app.js puts where its placeholder was.
window.requestsDumpRow = function requestsDumpRow(s, keep) {
  const r = el("div", "row pref");
  r.id = "dumpRequestsRow";
  const who = el("div", "who");
  who.append(el("div", "name", t("Capture raw client requests")),
    el("div", "sub", t("Every request a client sends, keys and prompts included, written to a file on this computer while this is on. Downloading the file deletes it")));
  const val = el("div", "val");
  val.append(segs([["off", t("Off")], ["on", t("On")]], s.dumpRequests ? "on" : "off", (v) => savePrefs({ ...keep, dumpRequests: v === "on" })));
  r.append(who, val);

  const taken = el("div", "row pref");
  taken.id = "requestsDumpTakenRow";
  const tw = el("div", "who"), tv = el("div", "val");
  const sub = el("div", "sub", t("Nothing captured yet"));
  const go = el("button", "text", t("Download and delete"));
  go.type = "button";
  go.onclick = async () => {
    go.disabled = true;
    try {
      const res = await fetch("/api/requests-dump", { credentials: "same-origin" });
      if (!res.ok) {
        const j = await res.json().catch(() => null);
        throw new Error(j?.error || `${res.status} ${res.statusText}`);
      }
      const url = URL.createObjectURL(await res.blob());
      const a = el("a");
      a.href = url;
      a.download = "magpie-requests.log";
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 10000);
      sub.textContent = t("Downloaded, and deleted from this computer");
      status(t("Captured requests downloaded and deleted"), "ok");
    } catch (e) {
      status(e.message || String(e), "err");
    }
    go.disabled = false;
  };
  tw.append(el("div", "name", t("Captured requests")), sub);
  tv.append(go);
  taken.append(tw, tv);
  api("requests-dump/info").then((v) => {
    if (v?.bytes) sub.textContent = t("{size} captured", { size: fmtBytes(v.bytes) });
  }, () => {});
  return [r, taken];
};
