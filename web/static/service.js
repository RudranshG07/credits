"use strict";
// Credit report for one service. Everything from the service (name,
// description, flags) is untrusted text and only ever set as textContent.

const $ = (s) => document.querySelector(s);
function el(tag, attrs = {}, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v == null || v === false) continue;
    if (k === "text") n.textContent = v;
    else if (k === "class") n.className = v;
    else n.setAttribute(k, v);
  }
  for (const k of kids) if (k != null && k !== "") n.append(k);
  return n;
}
const fmtN = (n) => (n || 0).toLocaleString("en-US");
const ago = (t) => {
  const s = (Date.now() - new Date(t)) / 1000;
  if (!isFinite(s) || s < 0) return "";
  if (s < 90) return "just now";
  if (s < 5400) return Math.round(s / 60) + " minutes ago";
  if (s < 129600) return Math.round(s / 3600) + " hours ago";
  return Math.round(s / 86400) + " days ago";
};
const when = (t) => (t ? new Date(t).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "");
const net = (n) => ({ "eip155:8453": "Base", base: "Base", "eip155:84532": "Base Sepolia", "base-sepolia": "Base Sepolia", "eip155:137": "Polygon", polygon: "Polygon", "eip155:42161": "Arbitrum", "eip155:10": "Optimism", "solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp": "Solana", solana: "Solana", "hedera:testnet": "Hedera testnet", "hedera:mainnet": "Hedera", "eip155:1": "Ethereum", "eip155:480": "World Chain", "eip155:43114": "Avalanche", "avalanche": "Avalanche", "eip155:8217": "Kaia", "eip155:1329": "Sei", "sei": "Sei", "iotex": "IoTeX", "eip155:4689": "IoTeX", "eip155:10143": "Monad testnet" })[n] || n;

const resultText = { delivered: "Delivered", failed: "Paid, got nothing", wrong: "Wrong or useless data", tricked: "Tried to trick the agent" };
const resultClass = { delivered: "gA", failed: "gD", wrong: "gD", tricked: "gF" };
const gradeMeaning = {
  A: "Safe to pay. Answers, can be paid, clean listing, real usage.",
  B: "Fine to pay. Minor issues, or not enough history for an A yet.",
  C: "Pay with care. Check the reasons below.",
  D: "Not recommended. The Credits guard blocks it by default.",
  F: "Do not pay. Dead, unpayable or caught manipulating agents.",
};

const params = new URLSearchParams(location.search);
const agentID = location.pathname === "/a" ? (params.get("id") || "").trim() : "";
const target = params.get("url") || "";
$("#u").value = agentID ? "agent " + agentID : target;
$("#find").addEventListener("submit", (ev) => {
  ev.preventDefault();
  const v = $("#u").value.trim();
<<<<<<< Updated upstream
  const id = v.match(/^(?:agent\s*#?\s*|#)?(\d+)$/i);
  if (id) location.href = "/a?id=" + id[1];
  else if (v) location.href = "/s?url=" + encodeURIComponent(/^https?:/i.test(v) ? v : "https://" + v);
=======
  if (!v) return;
  if (/^https?:\/\//i.test(v) || /^[a-z0-9-]+(\.[a-z0-9-]+)+\//i.test(v)) {
    location.href = "/s?url=" + encodeURIComponent(/^https?:/i.test(v) ? v : "https://" + v);
    return;
  }
  location.href = "/?q=" + encodeURIComponent(v) + "#scores";
>>>>>>> Stashed changes
});
function remember(url) {
  if (!url) return;
  try {
    const prev = JSON.parse(localStorage.getItem("credits:recent") || "[]").filter((u) => u !== url);
    prev.unshift(url);
    localStorage.setItem("credits:recent", JSON.stringify(prev.slice(0, 6)));
  } catch {}
}

function section(title, note, ...body) {
  return [el("h2", {}, title, note ? el("small", { text: note }) : ""), ...body];
}

function reasons(sc) {
  const all = (sc.flags || []).filter((f) => !f.startsWith("price not checked") || f.includes("template"));
  const flags = all.filter((f) => !f.startsWith("verified:"));
  const good = [];
  const p = sc.probe || {};
  if (p.alive) good.push(`Answered our call${p.latencyMs ? ` in ${fmtN(p.latencyMs)} ms` : ""}`);
  if (p.payable) good.push("Quoted a payment request an agent can pay");
  if (sc.payers30 > 1) good.push(`${fmtN(sc.payers30)} different agents paid it in the last 30 days`);
  if (sc.reports?.delivered) good.push(`${sc.reports.delivered} paying agent${sc.reports.delivered > 1 ? "s" : ""} reported it delivered, verified on-chain`);
  const items = [...flags.map((f) => el("li", { text: f[0].toUpperCase() + f.slice(1) })), ...good.map((g) => el("li", { class: "ok", text: g }))];
  if (!items.length) items.push(el("li", { class: "ok", text: "No problems found." }));
  return el("ul", { class: "reasons" }, ...items);
}

function facts(sc, accepts) {
  const p = sc.probe || {};
  const rows = [];
  const add = (k, v) => v !== "" && v != null && rows.push(el("dt", { text: k }), el("dd", {}, v));
  add("Our call", p.skipped ? "Not called yet (sampled host). Looking it up calls it." : p.status ? `HTTP ${p.status}${p.status >= 500 ? ", server error" : ""}, ${fmtN(p.latencyMs)} ms` : `No answer${p.error ? `: ${p.error}` : ""}`);
  add("Payment request", p.skipped ? "" : p.payable ? "Valid x402 request" : "Missing or broken");
  add("Price", sc.priceUsd ? `$${sc.priceUsd < 0.01 ? sc.priceUsd.toPrecision(2) : sc.priceUsd.toFixed(sc.priceUsd < 1 ? 3 : 2)} a call` : "");
  const nets = [...new Set([...(sc.networks || []), ...(accepts || []).map((a) => a.network)].map(net))];
  add("Networks", nets.join(", "));
  add("Pays to", sc.payTo ? el("span", { class: "mono", text: sc.payTo }) : "");
  add("Usage, 30 days", sc.directory ? `${fmtN(sc.calls30)} paid calls from ${fmtN(sc.payers30)} payers` : "Not in a directory yet");
  add("Listed in", sc.directory ? { coinbase: "Coinbase x402 Bazaar", payai: "PayAI" }[sc.directory] || sc.directory : "No x402 directory");
  add("Last checked", sc.checked ? `${when(sc.checked)} (${ago(sc.checked)})` : "");
  return el("dl", { class: "facts" }, ...rows);
}

function uptime(u) {
  if (!u?.checks) {
    return el("p", { class: "muted", text: "Not monitored yet. The monitor rechecks every service with three or more paying agents, and every service with a report, every 6 hours." });
  }
  return el("div", {},
    el("div", { class: "ticks", role: "img", "aria-label": `Up in ${u.up} of the last ${u.checks} checks` }, ...u.last.map((x) => el("i", { class: x ? "" : "down", title: x ? "up" : "down" }))),
    el("p", { class: "muted", text: `Up in ${u.up} of the last ${u.checks} checks, one every 6 hours.${u.lastDown && new Date(u.lastDown).getFullYear() > 2000 ? ` Last down ${when(u.lastDown)}.` : ""}` }));
}

// amount turns base units into money: tinybar on Hedera, 6-decimal USDC elsewhere.
function amount(r) {
  const n = Number(r.amount);
  if (!r.amount || !isFinite(n)) return "";
  if (String(r.network).startsWith("hedera")) return `, ${+(n / 1e8).toFixed(4)} HBAR`;
  return `, $${+(n / 1e6).toFixed(4)} USDC`;
}

function reportList(reps, topicUrl) {
  if (!reps?.length) {
    return el("p", { class: "muted" }, "No reports yet. Paid this service? ", el("a", { href: "/docs#report", text: "Report how it went" }), ". A report counts only if the chain shows your wallet paid it.");
  }
  return el("div", { class: "list" }, ...reps.map((r) => el("div", { class: "item" },
    el("span", { class: "r " + resultClass[r.result], text: resultText[r.result] || r.result }),
    el("div", {}, el("div", { class: "meta", text: `Paid by ${r.payer} on ${net(r.network)}${amount(r)}` }), r.note ? el("div", { text: r.note }) : ""),
    el("div", { class: "side" }, when(r.time), el("br"), r.hcsSeq ? el("a", { href: topicUrl, target: "_blank", rel: "noopener", text: `HCS #${r.hcsSeq}` }) : ""))));
}

function disputeList(ds) {
  if (!ds?.length) return el("p", { class: "muted", text: "No disputes." });
  return el("div", { class: "list" }, ...ds.map((d) => el("div", { class: "item" },
    el("span", { class: "r", text: d.resolved ? "Regraded" : "Rechecked" }),
    el("div", { text: d.reason }),
    el("div", { class: "side", text: `${when(d.time)}\n${d.before} to ${d.after}` }))));
}

function disputeForm(url) {
  const reason = el("textarea", { id: "reason", rows: "4", maxlength: "1000", required: "", placeholder: "For example: the service moved to a new URL, or it expects a POST with a JSON body." });
  const contact = el("input", { id: "contact", maxlength: "200", placeholder: "Email or Telegram, only if you want a reply" });
  const status = el("p", { class: "status", role: "status" });
  const btn = el("button", { class: "btn", type: "submit", text: "Recheck and file dispute" });
  const form = el("form", { class: "dispute" },
    el("label", { for: "reason", text: "What does the grade get wrong?" }), reason,
    el("label", { for: "contact", text: "Contact (never published)" }), contact,
    el("div", {}, btn), status);
  form.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    btn.disabled = true;
    status.className = "status";
    status.textContent = "Calling the service again...";
    try {
      const res = await fetch("/api/dispute", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ url, reason: reason.value, contact: contact.value }) });
      const d = await res.json();
      if (!res.ok) throw new Error(d.error || "Could not file the dispute.");
      status.textContent = d.dispute.before === d.dispute.after
        ? `Dispute filed. A fresh check gives the same grade (${d.dispute.after}). The reason is now on this page.`
        : `Dispute filed. A fresh check changed the grade from ${d.dispute.before} to ${d.dispute.after}.`;
      setTimeout(load, 2500);
    } catch (e) {
      status.className = "status error";
      status.textContent = e.message;
      btn.disabled = false;
    }
  });
  return form;
}

function copyBtn(text, label) {
  const b = el("button", { class: "btn ghost", type: "button", text: label });
  b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(text); b.textContent = "Copied"; } catch { b.textContent = "Copy failed"; }
    setTimeout(() => (b.textContent = label), 1600);
  });
  return b;
}

function render(d) {
  const sc = d.score;
  remember(sc.resource);
  const g = sc.grade || "N";
  const name = sc.service || new URL(sc.resource).hostname;
  document.title = `${g} ${sc.score}: ${name}, Credits credit report`;
  const tally = sc.reports || {};
  const nrep = (tally.delivered || 0) + (tally.failed || 0) + (tally.wrong || 0) + (tally.tricked || 0);
  const head = el("section", { class: "head" },
    el("div", { class: "letter g" + g, "aria-label": `Grade ${g}`, text: g }),
    el("div", {},
      el("div", { class: "kicker", text: "Credit report" }),
      el("h1", { text: name }),
      el("div", { class: "url", text: `${sc.method || "GET"} ${sc.resource}` }),
      el("div", { class: "scoreline" },
        el("span", {}, el("b", { text: `${sc.score}/100` }), " score"),
        el("span", {}, el("b", { text: fmtN(sc.payers30) }), " payers in 30 days"),
        el("span", {}, el("b", { text: fmtN(nrep) }), " verified reports"),
        sc.uptime?.checks ? el("span", {}, el("b", { text: `${sc.uptime.up}/${sc.uptime.checks}` }), " monitor checks up") : ""),
      el("p", { class: "muted", style: "margin:0.8rem 0 0", text: gradeMeaning[g] || "" })));
  const desc = sc.description ? el("p", { class: "desc", text: sc.description.length > 600 ? sc.description.slice(0, 600) + "..." : sc.description }) : "";

  const snippet = `import { checkService, passes } from "./credits.mjs";\n\nconst s = await checkService("${sc.resource}");\nif (!passes(s.grade, "C")) throw new Error("Credits: " + s.flags.join("; "));`;
  const out = $("#out");
  out.replaceChildren(head, desc,
    el("div", { class: "cols" },
      el("div", {}, ...section("Why this grade", "", reasons(sc))),
      el("div", {}, ...section("Facts", "", facts(sc, d.accepts)))),
    ...section("Uptime", "Monitor", uptime(sc.uptime)),
    ...section("Reports from agents that paid", "Verified on-chain, recorded on Hedera", reportList(d.reports, d.topicUrl)),
    ...section("Check it from your agent", "",
      el("pre", { text: snippet }),
      el("p", { class: "muted" }, "Or with no code: ", el("a", { href: "/docs#mcp", text: "add the MCP server" }), ". The guard checks every service your agent is about to pay, not only this one.")),
    ...section("Badge", "For the service's README",
      el("div", { class: "badge-row" }, el("img", { src: d.badge, alt: `Credits score ${g} ${sc.score}`, height: "20" }), copyBtn(d.markdown, "Copy Markdown"), copyBtn(d.page, "Copy page link"))),
    ...section("Disputes", "Wrong grade? Tell us", disputeList(d.disputes),
      el("p", { class: "muted", text: "Filing a dispute calls the service again right away. The reason is shown here and the dispute is recorded on Hedera. Fixes made on your side show up within 6 hours either way." }),
      disputeForm(sc.resource)));
}

function renderAgent(a) {
  const g = a.grade || "N";
  const reg = a.registration || {};
  const name = reg.name || `Agent ${a.agentId}`;
  document.title = `${g} ${a.score}: ${name}, ERC-8004 agent ${a.agentId}, Credits`;
  const flags = (a.flags || []).map((f) => el("li", { text: f[0].toUpperCase() + f.slice(1) }));
  const eps = a.endpoints || [];
  if (eps.some((e) => e.report?.probe?.payable)) flags.push(el("li", { class: "ok", text: "Takes x402 payments we could see" }));
  if (eps.length && !flags.length) flags.push(el("li", { class: "ok", text: "Registration readable and every endpoint answers" }));
  const head = el("section", { class: "head" },
    el("div", { class: "letter g" + g, "aria-label": `Grade ${g}`, text: g }),
    el("div", {},
      el("div", { class: "kicker", text: `ERC-8004 agent #${a.agentId} on Base` }),
      el("h1", { text: name }),
      el("div", { class: "url" }, "Owned by ", el("a", { href: `https://basescan.org/address/${a.owner}`, target: "_blank", rel: "noopener", text: a.owner })),
      el("div", { class: "scoreline" },
        el("span", {}, el("b", { text: `${a.score}/100` }), " score"),
        el("span", {}, el("b", { text: fmtN(eps.length) }), eps.length === 1 ? " endpoint checked" : " endpoints checked"),
        el("span", {}, el("b", { text: reg.x402Support ? "yes" : "no" }), " x402 support claimed")),
      el("p", { class: "muted", style: "margin:0.8rem 0 0", text: gradeMeaning[g] || "" })));
  const desc = reg.description ? el("p", { class: "desc", text: reg.description.length > 600 ? reg.description.slice(0, 600) + "..." : reg.description }) : "";
  const epList = eps.length ? el("div", { class: "list" }, ...eps.map((e) => el("div", { class: "item" },
    el("span", { class: "r g" + (e.report?.grade || "N"), text: e.report ? `${e.report.grade} ${e.report.score}` : "Error" }),
    el("div", {}, el("a", { href: "/s?url=" + encodeURIComponent(e.url), text: e.url }), el("div", { class: "meta", text: e.name + (e.error ? `: ${e.error}` : e.report ? `: ${(e.report.flags || []).filter((f) => !f.startsWith("price not checked")).slice(0, 2).join("; ") || "no problems"}` : "") })),
    el("span", { class: "side", text: e.report?.probe?.status ? `HTTP ${e.report.probe.status}` : "" })))) : el("p", { class: "muted", text: "This agent lists no web endpoint we could check." });
  const oc = a.onchain;
  const gate = el("p", {}, a.score >= 70 && oc
    ? `CreditGate, Credits' contract on Base, will pay this agent: its on-chain grade is ${oc.score}, at or above the default minimum of 70. `
    : `CreditGate, Credits' contract on Base, refuses to pay this agent${oc ? "" : " until its grade is on-chain"}: agents that hold their USDC in it only pay agents Credits grades 70 or better. `,
    el("a", { href: "https://basescan.org/address/0x6CBef1973430359b05a9409Ee2D68886392aF5f8", target: "_blank", rel: "noopener", text: "View the contract" }), ".");
  const onchain = oc
    ? el("p", {}, `Credits posted this agent's grade (${oc.grade} ${oc.score}) to the ERC-8004 Reputation Registry on ${when(oc.time)}: `, el("a", { href: `https://basescan.org/tx/${oc.tx}`, target: "_blank", rel: "noopener", text: "view on Basescan" }), ".")
    : el("p", { class: "muted", text: "Credits posts each agent's grade to the ERC-8004 Reputation Registry on Base, at most once a week per agent. This one is queued; refresh in a minute." });
  $("#out").replaceChildren(head, desc,
    el("div", { class: "cols" },
      el("div", {}, ...section("Why this grade", "", el("ul", { class: "reasons" }, ...flags))),
      el("div", {}, ...section("Registration", "ERC-8004 identity", el("dl", { class: "facts" },
        el("dt", { text: "Agent id" }), el("dd", { text: a.agentId }),
        el("dt", { text: "Registry" }), el("dd", { class: "mono", text: a.registry }),
        el("dt", { text: "File" }), el("dd", { class: "mono", text: (a.uri || "none").slice(0, 90) + ((a.uri || "").length > 90 ? "..." : "") }),
        el("dt", { text: "Active" }), el("dd", { text: reg.active ? "Yes" : "No" }))))),
    ...section("Endpoints", "Each one checked live", epList),
    ...section("On-chain reputation", "ERC-8004 Reputation Registry", onchain, gate,
      el("p", { class: "muted", text: "Any agent or contract can read it with getSummary on 0x8004BAa17C55a88189AE136b182e5fdA19dE9b63, filtering by Credits' address and the tag credits-grade." })));
}

async function load() {
  if (agentID) {
    try {
      const res = await fetch("/api/agent?id=" + encodeURIComponent(agentID));
      const d = await res.json();
      if (!res.ok) throw new Error(d.error || "Could not check this agent.");
      renderAgent(d);
    } catch (e) {
      $("#out").replaceChildren(el("div", { class: "empty" }, el("h1", { text: "No report for this agent." }), el("p", { class: "error", text: e.message })));
    }
    return;
  }
  if (!target) {
    $("#out").replaceChildren(el("div", { class: "empty" },
      el("h1", { text: "Check a paid agent service." }),
      el("p", { class: "muted" }, "Paste the URL of any x402 service above, or an ERC-8004 agent id on Base (for example: agent 1). Services in the Coinbase and PayAI directories are already graded; any other public URL is called live. Or ", el("a", { href: "/#scores", text: "search by name" }), ".")));
    $("#u").focus();
    return;
  }
  try {
    const res = await fetch("/api/service?url=" + encodeURIComponent(target));
    const d = await res.json();
    if (!res.ok) throw new Error(d.error || "Could not check this service.");
    render(d);
  } catch (e) {
    $("#out").replaceChildren(el("div", { class: "empty" },
      el("h1", { text: "No credit report for this URL." }),
      el("p", { class: "error", text: e.message }),
      el("p", { class: "muted", text: "Check that the URL is a public x402 endpoint, starting with https://." })));
  }
}
load();
