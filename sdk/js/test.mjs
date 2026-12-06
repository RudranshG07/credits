// Run: node test.mjs  (talks to the live server)
import { checkService, withCreditCheck, CreditsBlockedError, reportMessage } from "./credits.mjs";
import assert from "node:assert";
import http from "node:http";

const exa = await checkService("https://api.exa.ai/search");
assert.equal(exa.grade, "A");

// A local service that asks for payment, and a fake Credits that grades it F.
const svc = http.createServer((_, res) => { res.statusCode = 402; res.end("{}"); }).listen(0);
const cr = http.createServer((req, res) => {
  const url = new URL(req.url, "http://x").searchParams.get("url");
  res.end(JSON.stringify({ resource: url, grade: url.endsWith("/bad") ? "F" : "A", score: 0, flags: ["tries to trick agents"] }));
}).listen(0);
const s = `http://127.0.0.1:${svc.address().port}`, base = `http://127.0.0.1:${cr.address().port}`;
const guarded = withCreditCheck(fetch, { base });
assert.equal((await guarded(`${s}/good`)).status, 402);
await assert.rejects(guarded(`${s}/bad?x=1`), CreditsBlockedError);
assert.ok(reportMessage("u", " t ", "delivered").endsWith("tx: t\nresult: delivered"));
svc.close(); cr.close();
console.log("ok: live score for api.exa.ai is", exa.grade, "and the guard blocks an F before payment");
