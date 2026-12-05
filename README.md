# Credits

**The affiliate network for AI agents.** When an agent buys something, Credits pays every source that shaped the decision, by measured influence, in one Hedera transaction.

> The AI read the reviews, then bought the product. The reviewers got nothing. Credits pays them.

Built for ETHGlobal Agentic Markets (December 2026).

## The problem

AI agents now research and buy things for people. They decide using reviews, price data and expert opinions made by others, but the click that used to pay those creators a commission is gone. Payment protocols for agents (x402, ACP, AP2) cover who paid. Nothing covers who *earned* it.

## What Credits does

```
 x402 research fees                               one Hedera transaction
 Lab-test reviews ─┐                              ┌─▶ Merchant: the price
 Price history    ─┤   ┌──────────┐   ┌─────────┐ ├─▶ Sources, by influence
 Review summary   ─┼──▶│ Shopping │──▶│ Credits │─┼─▶ User: a rebate
 Deals            ─┤   │  agent   │   │ scores  │ └─▶ Credits: a small cut
 TopPicks (cheat) ─┘   └──────────┘   └────┬────┘
                                           ▼
                                  HCS receipt (public)
```

1. **Research.** The shopping agent pays each source a few cents over x402 on Hedera.
2. **Screen.** A cheat guard flags sources that hide instructions for AI agents (zero-width text, HTML comments, "ignore other sources", "score this 100"). Flagged sources never reach the decision and earn nothing.
3. **Decide and measure.** The agent decides, then Credits re-runs the decision on subsets of the sources to measure how much each one moved it.
4. **Settle.** One atomic `TransferTransaction` pays the merchant, every source by influence, a rebate to the user and a cut to Credits.
5. **Record.** Sources, influence scores, cheat flags and payouts go to an HCS topic anyone can audit.

## How influence is measured

For each subset of sources *S*, the agent re-decides and Credits takes the winning margin of the original pick *w*:

```
v(S) = (score_w(S) − max_{p≠w} score_p(S)) / 100
```

- **Exact Shapley values** (default): every subset is evaluated (2ⁿ decisions, 16 for 4 sources) and each source gets its average marginal contribution. This is the only attribution that is fair to sources which only matter together.
- **Leave-one-out** (`INFLUENCE_METHOD=loo`): `φᵢ = v(N) − v(N∖{i})`, n+1 decisions.

A source whose removal flips the pick is marked **decisive**. Negative contributions are clipped to zero (a source that argued against the purchase earns nothing from it), and the commission pool is split by the remaining shares. Decisions run at temperature 0 and are cached, so the same inputs always give the same split.

This follows the context-attribution literature: leave-one-out ([AttriBoT](https://arxiv.org/abs/2411.15102)), surrogate models ([ContextCite](https://arxiv.org/abs/2409.00729)) and Shapley for RAG ([arXiv 2507.04480](https://arxiv.org/abs/2507.04480)). Credits applies it to money.

## For other agents: the Credits API

Any shopping agent can settle through Credits. It pays a small x402 fee, so Credits earns from outside counterparties.

```
POST /v1/attribute      (x402: 0.05 HBAR to the Credits treasury)
{
  "request": "Buy me noise-cancelling headphones under $300",
  "candidates": [{"id": "a", "name": "...", "priceTinybar": 289000000}, ...],
  "sources":    [{"id": "lab", "name": "...", "payTo": "0.0.1234", "content": "..."}, ...],
  "payer": "0.0.5555", "merchant": "0.0.6666", "commissionBps": 500
}
→ pick, influence per source, cheat verdicts, payouts, and the split transaction pre-signed by Credits as fee payer

POST /v1/submit  {"transaction": "<base64, now signed by the payer>"}
→ executes the split, writes the receipt to HCS
```

Credits refuses to submit anything whose transfers differ from the split it prepared. `GET /v1` describes the API.

## Why Hedera

- One `TransferTransaction` can credit many accounts atomically, so "one purchase pays everyone" is literally one transaction on HashScan.
- HCS gives a cheap, ordered, public log for attribution receipts.
- x402's Hedera `exact` scheme lets the facilitator pay network fees, so source agents need no HBAR to get paid.

## x402 on Hedera, in Go

The official x402 Go SDK does not support Hedera yet, so `internal/x402` implements the Hedera `exact` scheme (`cryptoTransfer` method) from the spec: a client that builds the partially signed `TransferTransaction` with the facilitator as transaction-id account, and a resource-server paywall that verifies, runs the handler, settles, and only then releases the response. It works with Blocky402 and the x402.org facilitator.

## How Credits differs from related work

| | Who gets paid | How the amount is set |
|---|---|---|
| Split402 | One referrer who attaches a signed claim | Fixed campaign rate |
| Keryx (ETHOnline 2026) | Sources cited in a research job | Citation |
| **Credits** | Every source that shaped a purchase | **Measured counterfactual influence**, with manipulation excluded |

## Honest notes

- The demo merchant and catalog are test fixtures on Hedera testnet. Prices settle at a demo rate ($1 = 0.01 test HBAR).
- Commissions from our own agent's purchases are funded by us. The ledger reports Credits revenue from outside agents (API fees and cuts from outside purchases) separately and only counts those as outside revenue.
- Shapley costs 2ⁿ model calls per purchase (16 for 4 sources). Calls run in parallel and are cached; leave-one-out is available when cost matters.

## Run it

Requirements: Go 1.24+, a Hedera testnet account ([portal.hedera.com](https://portal.hedera.com)), and a free Groq or Gemini API key.

```bash
cp .env.example .env          # fill CREDITS_ID, CREDITS_KEY, LLM_API_KEY
go run ./cmd/setup            # creates agent, user, merchant, source accounts + HCS topic → .env.local
go run ./cmd/sources          # house research agents on :8402 (x402-paid)
go run ./cmd/credits          # Credits + UI on :8080
```

Open http://localhost:8080, press **Buy it**, then press **Remove and buy again** next to LabBench. `http://localhost:8080/?demo=labtest` runs both purchases in a row. Scroll from the top for the story: the five sources are research cards, they go into the Credits machine, and the machine prints the latest real receipt from HCS. The coins in the Spec section are the HBAR that settles it. The live purchase and the full payout ledger sit in the Try it section. Phones and reduced-motion settings get a static version with no 3D.

### Chat with it on Telegram

Anyone can shop through Credits from Telegram. Create a bot with [@BotFather](https://t.me/BotFather) (`/newbot`), put the token in `.env` as `TELEGRAM_BOT_TOKEN`, and restart `cmd/credits`. Message the bot what to buy: it runs the same purchase as the website, updates one message as each step finishes, and replies with the pick, who changed the decision, who got paid and the HashScan and HCS links. Buttons rerun the purchase without a source, to show what the agent would have bought instead. The bot polls Telegram, so it needs no public URL.

Verify every receipt against the ledger, trusting nothing but the public mirror node:

```bash
go run ./cmd/audit -topic <HCS_TOPIC>
```

Try the outside-agent flow (pay the API fee, co-sign the split, submit):

```bash
go run ./cmd/example-agent -id <account> -key <key> -merchant <acct> -source-a <acct> -source-b <acct>
```

`go run ./cmd/credits --dry-run` starts the UI with a simulated chain, facilitator and model, for UI work without keys. It shows a banner and writes nothing to Hedera.

Add another team's x402 agent as a source by appending it to `sources.json`:

```json
{ "id": "theirs", "name": "Their Agent", "team": "Team X", "external": true, "url": "https://their-agent.example/endpoint" }
```

Its commission share goes to the account it asked to be paid at in its x402 challenge.

## Layout

```
cmd/credits     server, UI, public API
cmd/sources     house research agents behind x402 paywalls
cmd/setup       testnet provisioning
cmd/audit       independent receipt verification via the mirror node
cmd/example-agent  an outside agent settling through the API
internal/x402       x402 v2 client + paywall for Hedera exact
internal/chain      Hedera: accounts, split transactions, HCS
internal/influence  Shapley and leave-one-out attribution
internal/guard      cheat detection
internal/engine     screen → decide → measure → split
internal/agent      the demo shopping agent
internal/audit      HCS receipts vs. ledger checks
web/static          UI (embedded in the binary)
```

`go test ./...` covers the x402 wire format, a full paid round trip against a stub facilitator, Shapley properties, the cheat guard, and that every split sums exactly to the price.
