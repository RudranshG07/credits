# Credits on Bitcoin with Tachi

The same `CreditGate` contract that runs on Base, deployed on Tachi on Bitcoin Signet: an agent's spending account that pays another agent only if Credits rates it well enough, and refuses otherwise. The rule is enforced by the contract, not by the agent's own code.

## What happens

`node demo.mjs` runs the whole flow on Tachi Signet:

1. Deploys four contracts (compiled for Cancun with the optimizer, each under Tachi's 1,000,000 gas limit):
   - `TestUSD`, a 6-decimal test dollar with an open faucet.
   - `MiniIdentityRegistry` and `MiniReputationRegistry`, minimal ERC-8004-style registries with the same read interface as the official ones (`ownerOf`, `getSummary`). The official ERC-8004 registries are not deployed on Tachi.
   - `CreditGate` ([`../contracts/src/CreditGate.sol`](../contracts/src/CreditGate.sol)), unchanged from the Base deployment.
2. Asks the live Credits API to grade two real agents from the ERC-8004 registry on Base. Credits reads each agent's registration file and calls its endpoints. Agent 35699 gets B 80; agent 1 gets D 40 (its site has a broken TLS certificate).
3. Registers both agents on Tachi and posts Credits' grades to the reputation registry, tagged `credits-grade`.
4. Mints 1 tUSD, approves and deposits 0.03 tUSD into CreditGate.
5. Pays each agent 0.01 tUSD through CreditGate. The B-graded agent is paid. The D-graded agent is refused: the contract emits `Refused` and the money stays in the gate.

Transactions and contract addresses from the run are in [`deployment.json`](deployment.json), with explorer links on signet.tachibtcscan.com.

## Live run on Tachi Signet

| | |
|---|---|
| CreditGate | `0x871361200d6375b54314100ae79224dfb4551e99` ([deploy](https://signet.tachibtcscan.com/tx/9fbc587bf6ae28a0b2224da0a2504469b062f5571a363bed409b0d3fb1c03e24)) |
| MiniIdentityRegistry | `0x1b6b0c954a2382711470243eed33a4f41e8d5ab0` ([deploy](https://signet.tachibtcscan.com/tx/d3665a6b12da416ab042671de46fe8d8d537ad1e00e172d332e9f219c2bf62c3)) |
| MiniReputationRegistry | `0xc44d8a05ae9994ebe4085befb70791c502ceba9e` ([deploy](https://signet.tachibtcscan.com/tx/16ec26e40edf319ad66a50fc006eff4ad638b515ecc3fa3914cf408ffc7c4e7c)) |
| TestUSD | `0x818b719f50f140e2e7ac5fbd412e9b441cd70a7b` ([deploy](https://signet.tachibtcscan.com/tx/1c3fce855e8d4a94f952e00481db0aa7353ebb58a60e893034b38d6894f1295d)) |
| Grader (Credits on Tachi) | `0x910ab965abf040d51b6afc1c4ebaf5943db46c61` |
| Credits grade for Base agent 35699, QuickScan: B 80 | [posted](https://signet.tachibtcscan.com/tx/78194c5b76211813dbe8babb6b381d1ca76bf2e52265946c3b17ac99ac9e223a) |
| Credits grade for Base agent 1, ClawNews: D 40 | [posted](https://signet.tachibtcscan.com/tx/686bb32ee7affea83a18b95519661c00e79551dadc3eae82e3d20e4c94feada5) |
| Deposit 0.03 tUSD into CreditGate | [tx](https://signet.tachibtcscan.com/tx/635a06b52cf9ea6135a28bf7e6b1c7fb9b35af965dbac696133171656505de32) |
| **Allowed:** pay QuickScan 0.01 tUSD | [tx](https://signet.tachibtcscan.com/tx/7ee0c638251e2b0b788e9591b8862ea2364f621cb690a1d978c65127471f9540) |
| **Rejected:** pay ClawNews 0.01 tUSD | [tx](https://signet.tachibtcscan.com/tx/a18ebee9d39016cd712303680e165444eeb430292156e1c62da301c574bfb4af) |

After the run, CreditGate holds 0.02 tUSD for the payer: QuickScan received 0.01, ClawNews received nothing.

## What the agent does on its own, and what is mocked

| | |
|---|---|
| Autonomous | Credits grades agents from live checks (registration file, endpoints, x402 payment request) and posts the grade on-chain. CreditGate decides each payment from the on-chain grade, with no human or server in the loop. |
| On Tachi | All four contracts, every registration, grade, deposit, payment and refusal. Gas is paid in sats from VTXOs. |
| Off-chain | The grading itself (HTTP checks of each agent's endpoints) runs on the Credits server; only its result is posted. |
| Mocked | The identity and reputation registries are minimal stand-ins for ERC-8004, and `TestUSD` stands in for a stablecoin. Payouts go to the agents' Base owner addresses, which hold nothing on Tachi. |

## Security note

- **Key custody.** The Tachi key (`TACHI_KEY`) lives only in the gitignored `.env`, separate from Credits' Base key, and holds only signet test sats. It signs Tachi's BIP-340 Schnorr transactions through `@tachibtc/tachi-sdk-ts`.
- **Spending controls.** CreditGate never pays more than the payer deposited, and only to agents whose Credits grade is at or above the payer's minimum (default 70, set per payer with `setMinScore`). Unrated agents are refused. Each payer can withdraw its balance at any time; no one else can move it.
- **Trusted services.** The payer trusts the grader address fixed in CreditGate's constructor: whoever controls it decides the grades. The mock reputation registry accepts feedback from anyone but refuses feedback from an agent's own owner, and CreditGate only counts the grader's entries.
- **Known limitations.** The mini registries are demo stand-ins: anyone can register an agent on behalf of any owner, and there is no feedback revocation. A grade is only as fresh as Credits' last post. Tachi contracts cannot hold native BTC yet, so payments use an ERC-20 test token.

## Run it

```bash
cd tachi && npm install
node keygen.mjs                 # creates TACHI_KEY in ../.env, prints the Taproot address to fund
node deposit.mjs 20000 1        # signed Tachi DEPOSIT tx: 20,000 sats on the signet ledger as a VTXO (1 sat fee)
cd ../contracts && FOUNDRY_PROFILE=tachi forge build && cd ../tachi
node demo.mjs
```
