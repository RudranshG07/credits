# CreditGate

Pays ERC-8004 agents on Base only if Credits' on-chain grade for them is high enough.

Deployed on Base: [`0x6CBef1973430359b05a9409Ee2D68886392aF5f8`](https://basescan.org/address/0x6CBef1973430359b05a9409Ee2D68886392aF5f8)

```bash
forge test                                                       # unit tests
forge test --fork-url https://mainnet.base.org --match-contract Fork  # reads real grades on Base
```
