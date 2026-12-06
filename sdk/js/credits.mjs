// Credits: the credit score for AI agents. Check a paid x402 service before
// your agent pays it. No dependencies; works in Node 18+, Deno, Bun and browsers.

export const DEFAULT_BASE = "https://creditspay.duckdns.org";
const RANK = { A: 5, B: 4, C: 3, D: 2, F: 1 };

export class CreditsBlockedError extends Error {
  constructor(score) {
    super(`credits: not paying ${score.resource}: grade ${score.grade} (${score.score}/100): ${(score.flags || []).join("; ")}`);
    this.name = "CreditsBlockedError";
    this.score = score;
  }
}

export const passes = (grade, min = "C") => (RANK[grade] || 0) >= (RANK[String(min).toUpperCase()] || 0);

const cache = new Map();

/** Look up a service's score. Services not in the last scan are checked live. */
export async function checkService(url, { base = DEFAULT_BASE, ttlMs = 600_000, fetchImpl = globalThis.fetch } = {}) {
  const key = url.replace(/\/+$/, "");
  const hit = cache.get(key);
  if (hit && Date.now() - hit.at < ttlMs) return hit.score;
  const res = await fetchImpl(`${base}/api/score?url=${encodeURIComponent(url)}`);
  if (!res.ok) throw new Error(`credits: ${res.status} ${await res.text()}`);
  const score = await res.json();
  cache.set(key, { at: Date.now(), score });
  return score;
}

/**
 * Wrap fetch so a service is credit-checked when it asks for payment.
 * Put it under your x402 payment wrapper:
 *
 *   const pay = wrapFetchWithPayment(withCreditCheck(fetch), account);
 *
 * When a service answers 402, its score is looked up; below minGrade the
 * call throws CreditsBlockedError and the payment wrapper never sees a price.
 */
export function withCreditCheck(fetchImpl = globalThis.fetch, { minGrade = "C", base = DEFAULT_BASE, failOpen = false } = {}) {
  return async (input, init) => {
    const res = await fetchImpl(input, init);
    if (res.status !== 402) return res;
    const u = new URL(typeof input === "string" ? input : input.url ?? String(input));
    u.search = "";
    u.hash = "";
    let score;
    try {
      score = await checkService(u.toString(), { base, fetchImpl });
    } catch (err) {
      if (failOpen) return res;
      throw err;
    }
    if (!passes(score.grade, minGrade)) throw new CreditsBlockedError(score);
    return res;
  };
}

/** The exact text the paying wallet signs to file a report. */
export const reportMessage = (service, tx, result) => `Credits report\nservice: ${service}\ntx: ${String(tx).trim()}\nresult: ${result}`;

/**
 * File an outcome report after paying a service. result is "delivered",
 * "failed", "wrong" or "tricked". signature is the paying wallet's signature
 * over reportMessage(...), for example with viem: account.signMessage({ message }).
 */
export async function report({ service, tx, result, signature, network }, { base = DEFAULT_BASE, fetchImpl = globalThis.fetch } = {}) {
  const res = await fetchImpl(`${base}/v1/report`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ service, tx, result, signature, network }),
  });
  const body = await res.json();
  if (res.status !== 201) throw new Error(`credits: report refused: ${res.status} ${body.error}`);
  return body;
}
