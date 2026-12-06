# Credits

**The credit score for AI agents.** Agents now pay other agents for data, and anyone can list a paid service or register an agent. Credits checks every one before your agent pays it: does it answer, can it actually be paid, does it try to trick the AI, is its usage real, and what did agents that paid it get. It grades every x402 service and any ERC-8004 agent on Base, takes payment in USDC on Base, posts grades to the ERC-8004 Reputation Registry, and keeps its scans and reports on Hedera.

Built for ETHGlobal Agentic Markets (December 2026).

## Try it live

- **Check a service:** [creditspay.duckdns.org](https://creditspay.duckdns.org). Paste any x402 service URL, or search by name. Every service has a credit report page, for example [api.exa.ai/search](https://creditspay.duckdns.org/s?url=https://api.exa.ai/search): grade, reasons, uptime, verified reports, badge and a way to dispute the grade.
- **Check an ERC-8004 agent:** type an agent id on the homepage, or open [/a?id=1](https://creditspay.duckdns.org/a?id=1).
- **Add it to your agent:** [creditspay.duckdns.org/docs](https://creditspay.duckdns.org/docs). One line in JavaScript or Go, or the MCP server at `https://creditspay.duckdns.org/mcp`.
- **Telegram:** [@Credits_pay_bot](https://t.me/Credits_pay_bot). Send a URL or a name to check it, `/stats` for the directory findings, `/buy` to watch a shopping agent check its sources before paying.
- **Live agent:** [/agent](https://creditspay.duckdns.org/agent). A shopping agent built on Credits, buying research over x402 and settling on Hedera testnet.
- **On Base:** Credits is ERC-8004 agent [#1234348](https://creditspay.duckdns.org/a?id=1234348) ([registration tx](https://basescan.org/tx/0x1feba1f4c79be88927b38d976033f4ddbee1790c9ce1fbc5cfe01e71b0016925)). Example grade posted to the Reputation Registry: [tx](https://basescan.org/tx/0xc6e0691762260d946e089b5516bac445791e35d15d18e9666cbb55489f6a86d4). Example paid lookup, $0.01 USDC settled by PayAI: [tx](https://basescan.org/tx/0xf16180b6392da02fc5ab77bf4b7212091509b639d23743c26119e4b30def8776). `/v1/score` is listed in the PayAI x402 directory. Try it yourself: `go run ./cmd/x402pay "https://creditspay.duckdns.org/v1/score?url=https://api.exa.ai/search"`.
- **Proof:** every scan fingerprint, monitor pass, outcome report and purchase receipt is on HCS topic [0.0.11747964](https://hashscan.io/testnet/topic/0.0.11747964).

## What we found

We read both public x402 directories (Coinbase Bazaar and PayAI) on December 6, 2026 and called the services the way an agent would, without paying.

| | |
|---|---|
| Paid agent services listed | **108,546** |
| Listings that come from just 11 wallets, each behind hundreds of listings paid at most once | **65%** |
| One wallet's share of the whole directory | **42%** (46,131 listings) |
| Listings paid at most once in the last 30 days | **82%** |
| Services we called that do not answer, after two tries | **801** of 29,775 |
| Services that cannot be paid (broken payment request or missing page) | **887** |
| Listings that hide instructions for AI agents | **1** |

To an agent browsing the directory, it looks like a busy marketplace. Most of it is not. A "used" listing says almost nothing, and nothing tells an agent which services to trust before it pays. Credits does.

The scan's SHA-256 is on HCS (message #41), so the numbers above can be checked against the published file.

### CreditGate: the grade, enforced on-chain

[`CreditGate`](https://basescan.org/address/0x6CBef1973430359b05a9409Ee2D68886392aF5f8) (`contracts/src/CreditGate.sol`, deployed on Base) is a spending account for agents. An agent deposits USDC and calls `pay(agentId, amount, memo)`. The contract reads Credits' grade for that agent from the ERC-8004 Reputation Registry at that moment and pays the agent's owner only if the grade is at or above the payer's minimum (default 70, grade B). Unrated or low-rated agents are refused, the USDC stays put, and a `Refused` event is emitted. Nothing here trusts the Credits server: the grade is whatever Credits last posted on-chain. Tests: `cd contracts && forge test`, plus a Base fork test that reads real grades.

Live on Base: an agent deposited 0.03 USDC, then tried to pay two agents $0.01 each. Agent 35699, graded B 80, was [paid](https://basescan.org/tx/0x11ed787c57e49cc409c9bfb7d82f3e5e78bc4d13af9647b1f4b2a4eef8850454). Agent 1, graded D 40 (its site has a broken TLS certificate), was [refused](https://basescan.org/tx/0xa07dd8a25f4e9ba0a4383b941d48e9c341cd21078d2f33c2c6c07fed578b5135), and the USDC stayed in the gate.

### CreditGate on Bitcoin, with Tachi

The same CreditGate contract also runs on Tachi on Bitcoin Signet ([`tachi/`](tachi/README.md)), next to minimal ERC-8004-style registries. `node tachi/demo.mjs` takes two real grades from live Credits (Base agents 35699, B 80, and 1, D 40), posts them on Tachi, and pays both through CreditGate: QuickScan was [paid](https://signet.tachibtcscan.com/tx/7ee0c638251e2b0b788e9591b8862ea2364f621cb690a1d978c65127471f9540), ClawNews was [refused](https://signet.tachibtcscan.com/tx/a18ebee9d39016cd712303680e165444eeb430292156e1c62da301c574bfb4af). Contract: `0x871361200d6375b54314100ae79224dfb4551e99`.

### Credits buys its own gas on Uniswap

Credits pays gas on Base for its ERC-8004 grade posts. When its wallet drops below 0.0001 ETH, it swaps up to $0.20 of the USDC it holds for ETH through Uniswap v3 (USDC/WETH 0.05% pool, quote from QuoterV2, 1% slippage limit, then unwraps WETH), and records the swap in its books. The code:

- [`internal/uniswap/uniswap.go`](internal/uniswap/uniswap.go): addresses (line 16), QuoterV2 call (line 32), SwapRouter02 `exactInputSingle` (line 38), the refuel policy (line 80), the WETH unwrap (line 135). Calldata is tested byte for byte against `cast calldata`.
- [`cmd/credits/agent8004.go`](cmd/credits/agent8004.go) line 275: the hourly check in the server.
- `go run ./cmd/erc8004 refuel [usdc-units] [--force]`: the same from the command line.

Live on Base: [approve](https://basescan.org/tx/0x045de319d85809468709a059d38f5ae6e4b274927bbb3b24d3a61fb1ba361a3c), [swap 0.02 USDC](https://basescan.org/tx/0x3882063dbd9ab51aa1dbbe845e0b46bd3d24fb63d78dd5d0c1cc00e351430505), [unwrap](https://basescan.org/tx/0x023c20b3c71bbe22c383da9586cf42420ae08c4f160d67945e723f3f84e229ac). Developer feedback for Uniswap is in [FEEDBACK.md](FEEDBACK.md).

### ERC-8004 agents on Base

ERC-8004 gives agents an on-chain identity: 1,234,347 are registered in the Identity Registry on Base. We picked 1,000 at random (seed 20261206), read each registration file and called every endpoint it lists.

| | |
|---|---|
| Hosted by one platform (centralcity.ai), each with its own owner wallet | **909** of 1,000 |
| Registration file we could read | **972** |
| List an endpoint that answers | **943** |
| Say they take x402 payments | **45** |
| ...that asked us for a payment at any endpoint they list | **0** |
| No registration file at all | **24** |

A registry entry tells an agent who someone is, not whether they deliver. Credits grades the entry the same way it grades a service: [/a?id=](https://creditspay.duckdns.org/a?id=1) for any agent, `check_erc8004_agent` over MCP. The sample's SHA-256 is on HCS (message #46); rerun it with `go run ./cmd/erc8004 scan 1000`.

## How it works

1. **Check every listed service.** `cmd/scan` reads the directories and calls each service without paying: does it answer, does it quote a price an agent can pay, does its listing or payment request hide instructions for AI agents, is its usage real or one wallet flooding the directory. Each gets a grade from A to F with the reasons.
2. **Keep checking.** The server rechecks the ~3,500 services that real agents use every 6 hours. A service that stops answering loses points within hours. Each pass is recorded on HCS.
3. **Collect outcome reports, verified.** After paying a service, any agent can report how it went: `delivered`, `failed`, `wrong` or `tricked`. A report counts only if the chain shows that wallet paid that service (Base, Polygon, Arbitrum, Optimism, Solana or Hedera), in the token and to the address the service quoted, and the wallet signed the report. One report per payment, one vote per payer. Every report goes on HCS.
4. **Agents check before they pay.** The JavaScript and Go guards wrap the HTTP client under your x402 payment code: when a service answers 402, its grade is checked first, and below the minimum the payment never happens. The MCP server gives the same check to Claude, Cursor and any MCP agent.

Services that are not in any directory are checked live on request, through a client that refuses private and local addresses.

5. **Disputes.** A service owner who thinks a grade is wrong can file a dispute from the credit report. Credits calls the service again at once, shows the reason and the grade before and after, and records the dispute on HCS. Contact details are never published.

### Grades

Every service starts at 100: hidden instructions for AI set it to 0; no answer -60; a listing that points nowhere -40; a payment request agents cannot pay -35; a listing farm -20; plain http or no paid calls in 30 days -15; almost all usage from one or two payers -15; paid once, no description, or over $1 a call -10; failing monitor checks up to -30; slower than 3 seconds -5. Verified reports move it: `delivered` +5 per payer (up to +15), `failed` -15 per payer, `wrong` -10 per payer, `tricked` -40. A 85+, B 70+, C 50+, D 30+, F below. An A means we called the service, saw a payment request an agent can pay, and found real usage; until all three are true, the best grade is B. Full table in the [docs](https://creditspay.duckdns.org/docs#grades).

We checked every accusation by hand before publishing. The first scan wrongly flagged 21 honest services as hiding instructions (LLM APIs that mention "system prompt", and a security tool quoting an attack phrase), counted 4,392 working services as dead (our own DNS under load), and docked 187 services whose listed URL is a template (`/projects/:id`), which we had called with the placeholder. The rules and tests now cover all three.

## Use it

```js
import { withCreditCheck } from "./credits.mjs";          // sdk/js, one file
const pay = wrapFetchWithPayment(withCreditCheck(fetch), account);
```

```go
c := credits.New()                                       // pkg/credits
httpClient.Transport = c.Guard(httpClient.Transport)
```

```
claude mcp add --transport http credits https://creditspay.duckdns.org/mcp
```

| Request | Price | |
|---|---|---|
| `GET /api/score?url=` | free, 60 a minute | Score of one service; checked live if it is not in the scan |
| `GET /v1/score?url=` | $0.01 USDC on Base, or 0.01 HBAR, over x402 | The same, for agents that pay per call; listed in the x402 directories |
| `GET /api/agent?id=` | free, 20 a minute | Grade of any ERC-8004 agent on Base |
| `GET /api/score?q=` | free | Search by name, URL or description |
| `POST /v1/report` | free | Outcome report, signed by the paying wallet |
| `GET /api/service?url=` | free | Everything on the credit report: grade, reports, disputes, badge |
| `POST /api/dispute` | free | Ask for a grade to be looked at again; rechecks at once |
| `GET /badge?url=` | free | SVG badge with the current grade, linking to the credit report |
| `POST /mcp` | free | MCP over HTTP: `check_x402_service`, `search_x402_services`, `x402_directory_stats`, `check_erc8004_agent` |

The full spec is at [`/openapi.json`](https://creditspay.duckdns.org/openapi.json) (OpenAPI 3.1).

## Credit history from real purchases

Credits also runs its own shopping agent, to show the score working inside a market. The agent buys research from five sources over x402 on Hedera, decides, and pays the merchant and every source by **measured influence** in one Hedera transaction. Before paying, it checks each source's history: TopPicks Daily, caught hiding instructions in every purchase, is graded F and is never paid. After paying, the agent files the same signed outcome reports any agent can.

```
 x402 research fees                               one Hedera transaction
 LabBench         ─┐                              ┌─▶ Merchant: the price
 PriceTrail       ─┤   ┌──────────┐   ┌─────────┐ ├─▶ Sources, by influence
 ReviewDigest     ─┼──▶│ Shopping │──▶│ Credits │─┼─▶ User: a rebate
 DealPulse        ─┤   │  agent   │   │ scores  │ └─▶ Credits: a small cut
 TopPicks (cheat) ─┘   └──────────┘   └────┬────┘
   blocked: grade F                        ▼
                                  HCS receipt (public)
```

### How influence is measured

For each subset of sources *S*, the agent re-decides and Credits takes the winning margin of the original pick *w*:

```
v(S) = (score_w(S) − max_{p≠w} score_p(S)) / 100
```

- **Exact Shapley values** (default): every subset is evaluated (2ⁿ decisions, 16 for 4 sources) and each source gets its average marginal contribution. This is the only attribution that is fair to sources which only matter together.
- **Leave-one-out** (`INFLUENCE_METHOD=loo`): `φᵢ = v(N) − v(N∖{i})`, n+1 decisions.

A source whose removal flips the pick is marked **decisive**. Negative contributions are clipped to zero (a source that argued against the purchase earns nothing from it), and the commission pool is split by the remaining shares. Decisions run at temperature 0 and are cached, so the same inputs always give the same split.

This follows the context-attribution literature: leave-one-out ([AttriBoT](https://arxiv.org/abs/2411.15102)), surrogate models ([ContextCite](https://arxiv.org/abs/2409.00729)) and Shapley for RAG ([arXiv 2507.04480](https://arxiv.org/abs/2507.04480)). Credits applies it to money.

### Settling through Credits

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

## Economic model

Credits is an agent with its own accounts: treasury `0.0.11733296` and shopping agent `0.0.11747956` on Hedera, and a wallet on Base for ERC-8004 posts. It earns for its work and pays for its inputs, and keeps public books.

| Earns | Price | Paid by |
|---|---|---|
| Paid lookup, `GET /v1/score` | $0.01 USDC on Base, or 0.01 HBAR | Any agent, over x402 |
| Settlement API, `POST /v1/attribute` | 0.05 HBAR | Outside shopping agents |
| Commission | 10% of each purchase's commission | Merchants, inside the split |

| Pays | For |
|---|---|
| Research | x402 payments to the sources its shopping agent reads |
| Hedera fees | HCS messages (scans, monitor passes, reports, receipts, the books) and split transactions |
| Gas on Base | Posting grades to the ERC-8004 Reputation Registry, at most 100 a day |
| Model calls | Product research and influence measurement, at list price |

Hosting is Oracle Always Free. [`GET /api/books`](https://creditspay.duckdns.org/api/books) shows the profit and loss since launch, split into revenue from outside agents and from our own accounts; the "The books" section of [/agent](https://creditspay.duckdns.org/agent) shows it on a page. Hedera fees are read from the mirror node, not from our own records, so anyone can check them. Once a day the books go on HCS topic 0.0.11747964 as a `books` message.

A lookup costs Credits almost nothing to serve (the scan is precomputed; a live check is one HTTP call), so each $0.01 is nearly all margin. The fixed costs are the 6-hourly monitor (one HCS message a pass) and grade posts on Base (a fraction of a cent each).

## Why Base and Hedera

- **Base** is where agents pay: most x402 traffic is USDC on Base, and the ERC-8004 registries live there. Credits takes payment in USDC on Base, checks reports against Base payments, and posts grades where any contract can read them.

- A credit bureau is only as good as its records. HCS gives a cheap, ordered, public log: scan fingerprints, monitor passes, outcome reports and receipts can all be checked and none can be quietly rewritten.
- One `TransferTransaction` can credit many accounts atomically, so "one purchase pays everyone" is literally one transaction on HashScan.
- x402's Hedera `exact` scheme lets the facilitator pay network fees, so source agents need no HBAR to get paid.

## x402 on Hedera, in Go

The official x402 Go SDK does not support Hedera yet, so `internal/x402` implements the Hedera `exact` scheme (`cryptoTransfer` method) from the spec: a client that builds the partially signed `TransferTransaction` with the facilitator as transaction-id account, and a resource-server paywall that verifies, runs the handler, settles, and only then releases the response. It works with Blocky402 and the x402.org facilitator.

## How Credits differs from related work

| | What it gives an agent before it pays |
|---|---|
| x402 directories (Coinbase Bazaar, PayAI) | A listing and a usage count, which a wallet can inflate by paying itself once per listing |
| x402 explorers (x402scan) | Transaction and usage statistics for people to browse |
| ERC-8004 (Trustless Agents) | A standard for on-chain identity, reputation and validation registries: where feedback lives, not who checked it. Credits is a registered ERC-8004 agent, grades any agent in the registry, and posts its grades to the Reputation Registry |
| **Credits** | A grade for any x402 service from live checks, uptime and reports verified against the reporter's own payment, plus a guard that refuses to pay below a minimum |

## Honest notes

- The scan calls 40 listings per host at most, 29,775 in all; the rest are graded from their listing and cannot get an A. A live check on request calls any of them.
- Outcome reports need a payment the reporter made, so they cannot be faked from public transactions. A service owner could still pay itself and report; each wallet counts once and the effect is capped, which makes that expensive, not impossible.
- The paid score API settles in USDC on Base mainnet through the PayAI facilitator; the HBAR option settles on Hedera testnet. The shopping agent at /agent runs on Hedera testnet.
- ERC-8004 grades are posted to the Reputation Registry from Credits' own wallet, at most once a week per agent and at most 100 a day, so the gas bill stays small and known.
- The shopping store is a demo. For each request, the model invents three products with fictional brand names, and the research the house sources sell about them, written so the sources disagree. Fictional brands mean no real company gets made-up test results. The payments, influence measurement, cheat guard and receipts are real.
- Prices settle at a demo rate ($1 = 0.01 test HBAR). When the agent wallet drops below 60 HBAR, the treasury tops it up, so visitors cannot drain it.
- Commissions from our own agent's purchases are funded by us. The ledger reports Credits revenue from outside agents (API fees and cuts from outside purchases) separately and only counts those as outside revenue.
- Shapley costs 2ⁿ model calls per purchase (16 for 4 sources). Calls run in parallel and are cached; leave-one-out is available when cost matters.

## Run it

Requirements: Go 1.24+, a Hedera testnet account ([portal.hedera.com](https://portal.hedera.com)), and a model API key: Groq or Gemini (free tiers), or xAI.

```bash
cp .env.example .env          # fill CREDITS_ID, CREDITS_KEY, LLM_API_KEY
go run ./cmd/setup            # creates agent, user, merchant, source accounts + HCS topic → .env.local
go run ./cmd/sources          # demo store + house research agents on :8402 (x402-paid)
go run ./cmd/credits          # Credits + UI on :8080
```

Score the directories yourself (about 15 minutes, no keys needed; `-publish` writes the fingerprint to HCS):

```bash
go run ./cmd/scan                     # reads Coinbase and PayAI, calls every service, writes data/scores.json
go run ./cmd/scan -regrade -recheck   # re-apply the rules; call failed services again, slowly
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

Deploy to any Ubuntu server, with HTTPS by Caddy and restarts by systemd (this is how the live site runs, on an Oracle Cloud free instance):

```bash
deploy/deploy.sh <server-ip> <ssh-key> <domain>
```

`go run ./cmd/credits --dry-run` starts the UI with a simulated chain, facilitator and model, for UI work without keys. It shows a banner and writes nothing to Hedera.

Add another team's x402 agent as a source by appending it to `sources.json`:

```json
{ "id": "theirs", "name": "Their Agent", "team": "Team X", "external": true, "url": "https://their-agent.example/endpoint" }
```

Its commission share goes to the account it asked to be paid at in its x402 challenge.

## Layout

```
cmd/credits     server, UI, score API, MCP, reports, monitor
cmd/scan        scans the x402 directories and grades every service
cmd/credits-mcp the MCP server over stdio
cmd/erc8004     registers Credits as an ERC-8004 agent; samples and grades the registry
cmd/x402pay     pays any x402 URL in USDC on Base, the way an agent would
pkg/credits     Go guard for agents: check before paying
sdk/js          JavaScript guard (one file, no dependencies)
internal/score  grading, live checks, monitor, outcome reports, payment and signature verification
internal/mcp    Model Context Protocol server
cmd/sources     demo store and house research agents behind x402 paywalls
cmd/setup       testnet provisioning
cmd/audit       independent receipt verification via the mirror node
cmd/example-agent  an outside agent settling through the API
internal/x402       x402 v2 client + paywall: Hedera exact, and EIP-3009 USDC on Base
internal/evm        minimal Base client: ABI, EIP-1559 signing, RPC with fallback
internal/erc8004    ERC-8004 Identity and Reputation registries, agent grading
internal/uniswap    Uniswap v3 on Base: quote, swap and unwrap, so Credits buys its own gas
contracts/          CreditGate (Solidity, Foundry): pays agents only above a Credits grade
tachi/              the same gate on Bitcoin Signet with Tachi: deploy and demo scripts
internal/chain      Hedera: accounts, split transactions, HCS
internal/influence  Shapley and leave-one-out attribution
internal/guard      cheat detection
internal/engine     screen → decide → measure → split
internal/agent      the demo shopping agent
internal/market     builds the demo store and its research for any request
internal/telegram   the Telegram bot
internal/audit      HCS receipts vs. ledger checks
web/static          UI (embedded in the binary)
deploy              one-command deploy: systemd services and Caddy
```

`go test ./...` covers the grading rules (including the false positives above), the private-address guard, report signatures on all three chain families (with a published web3.js vector), the monitor, the MCP protocol, the x402 wire format, a full paid round trip against a stub facilitator, Shapley properties, the cheat guard, and that every split sums exactly to the price.
