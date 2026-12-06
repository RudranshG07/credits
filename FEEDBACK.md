# Uniswap developer feedback

From building Credits at ETHGlobal Agentic Markets (December 2026). Credits is an agent that grades x402 services and ERC-8004 agents. It holds USDC and needs ETH for gas on Base, so it swaps USDC for ETH through Uniswap v3 when its tank runs low (`internal/uniswap`). We integrated directly against the contracts from Go, with no SDK, encoding calldata by hand and checking it against Foundry's `cast calldata`.

## What worked well
- The v3 contracts are easy to call without an SDK. `exactInputSingle` with a flat struct of static types encodes like plain arguments, so a minimal ABI encoder was enough.
- QuoterV2 through `eth_call` gave quotes that matched execution closely: we were quoted 14,048,925,685,304 wei for 0.02 USDC and received 14,050,802,436,119.
- Liquidity in the USDC/WETH 0.05% pool on Base is deep enough that tiny agent-sized swaps (cents) work with 1% slippage protection.

## What slowed us down
- **Finding the right addresses per chain.** SwapRouter02 and QuoterV2 on Base live on a deployments page, but it is easy to land on mainnet or v4 addresses first. A single machine-readable JSON of every deployment per chain (linked from the docs home) would help agents and code generators.
- **SwapRouter02 vs SwapRouter.** SwapRouter02's `exactInputSingle` has no `deadline` field, while many examples online use the original router's struct with one. The selectors differ, and a wrong struct fails with an opaque revert. A short "which router, which struct" table would have saved time.
- **Getting native ETH out.** Swapping to ETH means swapping to WETH and then unwrapping, either through `multicall` with `unwrapWETH9` and the `ADDRESS_THIS` recipient constant, or with a second transaction to WETH. The constants (`address(1)`, `address(2)`) are only easy to find by reading the router source. A documented "swap to native ETH" recipe for SwapRouter02 would help.
- **Quoter returns four values and is not a view function.** It works through `eth_call`, but the ABI marks it non-view, so some tooling treats it as a transaction. A note in the quoter docs would help.

## Agent-specific requests
- An "agent recipe": keep a gas balance topped up from a stablecoin, with sensible slippage and minimum-amount defaults. Many agents will need exactly this.
- A quote endpoint in the Uniswap API that agents can pay for per call over x402 would fit agentic payments well.
