// Runs inside the real web view and tries what a page can and cannot do. The
// results travel as names in dns.explain requests, which the test agent prints.
const tauri = window.__TAURI_INTERNALS__;
const invoke = (command, args = {}) => tauri.invoke(command, args);
const call = (command, payload = {}) => invoke("agent_call", { command, payload });
// Reports wait for an agent and keep their order.
const waiting = [];
let sending = false;
async function report(key, value) {
  waiting.push(`probe:${key}=${value}`);
  if (sending) return;
  sending = true;
  while (waiting.length) {
    const sent = await call("dns.explain", { name: waiting[0] }).then(() => true, () => false);
    if (sent) waiting.shift();
    else await new Promise((done) => setTimeout(done, 300));
  }
  sending = false;
}
const on = (event, run) =>
  invoke("plugin:event|listen", { event, target: { kind: "Any" }, handler: tauri.transformCallback(run) });
const show = (id, text) => (document.getElementById(id).textContent = text);

const seen = { events: 0, ticks: 0, lastTick: 0, links: [], states: [] };

await on("agent://event", ({ payload }) => {
  seen.events += 1;
  if (payload.event === "metrics.tick") {
    seen.ticks += 1;
    seen.lastTick = payload.data.rxBytes;
  }
  if (payload.event === "connection.state") {
    const confirmed = payload.data.evidence.length;
    seen.states.push(payload.data.state);
    show("state", `state: ${payload.data.state}`);
    report("state", `${payload.data.state}/${payload.streamId}/${payload.data.sequence}/${confirmed}`);
  }
});
await on("agent://link", ({ payload }) => {
  seen.links.push(payload);
  show("link", `link: ${payload}`);
  report("link", payload);
});
await on("tray://action", () => {
  report("tray", "action");
  call("connection.disconnect", { keepFilters: true }).catch(() => {});
});
await on("window://blur", () => report("blur", "yes"));

const refused = async (name, run) => {
  try {
    await run();
    report(name, "ALLOWED");
  } catch (error) {
    report(name, `refused:${error?.reasonCode ?? "platform"}`);
  }
};

async function boundaries() {
  await refused("shell-only-inspect", () => call("exits.inspect", { format: "wireguard", content: "x" }));
  await refused("shell-only-save", () => call("diagnostics.save", { previewId: "x" }));
  await refused("unknown-command", () => call("agent.stop"));
  await refused("unknown-topic", () => invoke("open_help", { topic: "https://example.com" }));
  await refused("unknown-format", () => invoke("import_exit_file", { format: "../etc/passwd" }));
  await refused("shell-plugin", () => invoke("plugin:shell|execute", { program: "id" }));
  await refused("fs-plugin", () => invoke("plugin:fs|read_file", { path: "/etc/hosts" }));
  await refused("open-window", () => invoke("plugin:webview|create_webview_window", { options: { label: "x" } }));
  await refused("emit", () => invoke("plugin:event|emit", { event: "agent://event", payload: {} }));
  await refused("remote-fetch", () => fetch("https://example.com/"));
  await refused("inline-eval", async () => new Function("return 1")());
  const inline = document.createElement("script");
  inline.textContent = "window.inlineRan = true";
  document.body.append(inline);
  report("inline-script", window.inlineRan ? "ALLOWED" : "refused:platform");
  const frame = document.createElement("iframe");
  frame.src = "https://example.com/";
  document.body.append(frame);
  const popup = window.open("https://example.com/");
  report("popup", popup ? "ALLOWED" : "refused:platform");
  document.addEventListener("securitypolicyviolation", (e) => report("csp", e.effectiveDirective), { once: true });
}

async function roundTrip(count) {
  const times = [];
  for (let i = 0; i < count; i += 1) {
    const start = performance.now();
    await call("exits.list");
    times.push(performance.now() - start);
  }
  times.sort((a, b) => a - b);
  const at = (q) => times[Math.floor(q * (count - 1))].toFixed(2);
  report("round-trip", `n=${count} p50=${at(0.5)} p95=${at(0.95)} max=${at(1)}`);
}

// Orders from the test arrive as the label of the first exit.
const orders = {
  boundaries,
  "round-trip": () => roundTrip(500),
  parallel: async () => {
    const all = await Promise.all(Array.from({ length: 40 }, () => call("exits.list")));
    report("parallel", all.filter((a) => a.items.length).length);
  },
  patch: () => call("preferences.patch", { theme: "dark" }).then(() => report("patch", "ok"), (e) => report("patch", e.reasonCode)),
  "connect-twice": async () => {
    const request = { profileId: "prof-example", exitId: "exit-example" };
    const both = await Promise.allSettled([1, 2].map(() => call("connection.connect", request)));
    report("connect-twice", both.map((b) => b.status).join("+"));
  },
  count: () => report("count", `events=${seen.events} ticks=${seen.ticks} last=${seen.lastTick}`),
  text: () =>
    invoke("set_tray_text", {
      text: { state: "Page words", exit: "Server", action: "Page action", open: "Open", quit: "Quit" },
    }).then(() => report("text", "ok")),
  // Words that were on their way when the state changed, and then nothing more.
  "late-text": () =>
    invoke("set_tray_text", {
      text: { state: "External exit active", exit: "Server", action: "Page action", open: "Open", quit: "Quit" },
    }).then(() => report("late-text", "ok")),
  freeze: () => {
    const until = Date.now() + 60_000;
    while (Date.now() < until);
  },
  busy: () => {
    const until = Date.now() + 3000;
    while (Date.now() < until);
    report("busy", "over");
  },
  autostart: () => call("preferences.patch", { launchAtLogin: true }).then(() => report("autostart", "on")),
  "autostart-off": () => call("preferences.patch", { launchAtLogin: false }).then(() => report("autostart", "off")),
  import: () =>
    invoke("import_exit_file", { format: "wireguard" }).then(
      (draft) => report("import", draft === null ? "cancelled" : `keys:${Object.keys(draft).sort().join(",")}`),
      (e) => report("import", `refused:${e.reasonCode}:${e.safeParams?.reason}`),
    ),
  navigate: () => {
    location.href = "https://example.com/";
    setTimeout(() => report("navigate", location.protocol + "//" + location.hostname), 500);
  },
};

let last = "";
async function obey() {
  const answer = await call("personalRules.list").catch(() => null);
  const order = answer?.items[0]?.domain ?? last;
  if (order !== last) {
    last = order;
    orders[order.split("#")[0]]?.();
  }
}

report("hash", location.hash || "none");
// Without an agent this fails, and the page still has to work.
await call("core.snapshot", { subscribe: true }).catch(() => {});
report("started", Math.round(performance.now()));
setInterval(obey, 200);
