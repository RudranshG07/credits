// Deploys CreditGate and minimal ERC-8004-style registries on Tachi
// (Bitcoin Signet), copies two real Credits grades onto them, and shows one
// allowed and one refused payment. Progress is saved to deployment.json, so
// a failed run resumes where it stopped.
//
//   node demo.mjs            (TACHI_KEY in ../.env, funded with signet VTXOs)
import { readFileSync, writeFileSync, existsSync } from "node:fs";
import { schnorr } from "@noble/curves/secp256k1";
import { encodeFunctionData, encodeDeployData, decodeFunctionResult } from "viem";
import {
  TachiClient, buildDeployTx, buildCallTx, signEVMTx, evmTxHash,
  evmAddressFromPubKey, maxGasFeeSats, MAX_GAS_PER_EVM_CALL,
} from "@tachibtc/tachi-sdk-ts";

const RPC = "https://rpc-signet.tachibtc.com";
const EXPLORER = "https://signet.tachibtcscan.com/tx/";
const CREDITS = process.env.CREDITS_URL || "https://creditspay.duckdns.org";
const env = readFileSync(new URL("../.env", import.meta.url), "utf8");
const key = Buffer.from(env.match(/^TACHI_KEY=([0-9a-f]{64})$/m)[1], "hex");
const pub = Buffer.from(schnorr.getPublicKey(key)).toString("hex");
const me = evmAddressFromPubKey(pub);
const client = new TachiClient({ baseUrl: RPC });
const statePath = new URL("./deployment.json", import.meta.url);
const state = existsSync(statePath) ? JSON.parse(readFileSync(statePath, "utf8")) : { steps: {} };
const save = () => writeFileSync(statePath, JSON.stringify(state, null, 2) + "\n");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const art = (file, name) => JSON.parse(readFileSync(new URL(`../contracts/out-tachi/${file}/${name}.json`, import.meta.url), "utf8"));
const A = {
  usd: art("MiniRegistries.sol", "TestUSD"),
  id: art("MiniRegistries.sol", "MiniIdentityRegistry"),
  rep: art("MiniRegistries.sol", "MiniReputationRegistry"),
  gate: art("CreditGate.sol", "CreditGate"),
};

async function spendable() {
  const { vtxos } = await client.getAddressVtxos(pub);
  return vtxos.filter((v) => !v.spent && !v.locked).sort((a, b) => b.amount - a.amount);
}

// send runs one deploy or call, waits for its receipt and returns it.
async function send(label, { to, data }) {
  if (state.steps[label]) return state.steps[label];
  const sim = await client.evmCall(to ? { from: me, to, data } : { from: me, data });
  if (sim.error) throw new Error(`${label}: simulation failed: ${sim.error}`);
  let gasLimit = BigInt(Math.ceil(sim.gas_used * 1.3)) + 21000n;
  if (gasLimit > MAX_GAS_PER_EVM_CALL) gasLimit = MAX_GAS_PER_EVM_CALL;
  const fee = maxGasFeeSats({ gasLimit, gasPrice: 1n });
  const vtxos = await spendable();
  let total = 0n;
  const inputs = [];
  for (const v of vtxos) {
    inputs.push(v.id);
    total += BigInt(v.amount);
    if (total > fee + 1n) break;
  }
  if (total <= fee) throw new Error(`${label}: need ${fee} sats for gas, have ${total} spendable`);
  const nonce = await client.getEvmNonce(pub);
  const base = { inputs, outputs: [{ owner: pub, amount: total - fee }], pubKey: pub, nonce, gasLimit, gasPrice: 1n };
  const tx = to ? buildCallTx({ ...base, to, data }) : buildDeployTx({ ...base, initCode: data });
  const signed = await signEVMTx(tx, (h) => schnorr.sign(h, key));
  const hash = await evmTxHash(signed);
  const res = await client.sendEvmTx(signed);
  if (res?.result?.code) throw new Error(`${label}: rejected: ${JSON.stringify(res.result)}`);
  let rc;
  for (let i = 0; i < 90 && !rc; i++) {
    await sleep(2000);
    rc = await client.getEvmReceipt(hash).catch(() => undefined);
  }
  if (!rc) throw new Error(`${label}: no receipt after 3 minutes (tx ${hash})`);
  if (rc.status !== 1) throw new Error(`${label}: failed: ${rc.error} (tx ${hash})`);
  // wait until the spent inputs disappear, so the next step sees fresh change
  for (let i = 0; i < 30; i++) {
    const ids = new Set((await spendable()).map((v) => v.id));
    if (!inputs.some((x) => ids.has(x))) break;
    await sleep(2000);
  }
  state.steps[label] = { tx: hash, url: EXPLORER + hash, contract: rc.contract_address, gasUsed: rc.gas_used, logs: rc.logs.length };
  save();
  console.log(`${label}: ${EXPLORER}${hash}${rc.contract_address ? "  contract " + rc.contract_address : ""}`);
  return state.steps[label];
}

async function read(to, abi, functionName, args) {
  const r = await client.evmCall({ from: me, to, data: encodeFunctionData({ abi, functionName, args }) });
  return decodeFunctionResult({ abi, functionName, data: r.return_data });
}

const deploy = (label, a, args = []) => send(label, { data: encodeDeployData({ abi: a.abi, bytecode: a.bytecode.object, args }) });
const call = (label, to, a, functionName, args) => send(label, { to, data: encodeFunctionData({ abi: a.abi, functionName, args }) });

const sats = (await spendable()).reduce((s, v) => s + v.amount, 0);
console.log(`Tachi signet, sender ${me} (${pub}), ${sats} spendable sats`);
if (!sats) throw new Error("no spendable VTXOs: fund the key first");

const usd = (await deploy("deploy TestUSD", A.usd)).contract;
const id = (await deploy("deploy identity registry", A.id)).contract;
const rep = (await deploy("deploy reputation registry", A.rep, [id])).contract;
const gate = (await deploy("deploy CreditGate", A.gate, [usd, id, rep, me])).contract;
state.contracts = { TestUSD: usd, MiniIdentityRegistry: id, MiniReputationRegistry: rep, CreditGate: gate, grader: me };
save();

// Two real agents from the ERC-8004 registry on Base, graded live by Credits.
const agents = [];
for (const baseId of ["35699", "1"]) {
  const g = await (await fetch(`${CREDITS}/api/agent?id=${baseId}`)).json();
  if (!g.grade) throw new Error(`Credits could not grade Base agent ${baseId}: ${g.error}`);
  agents.push({ baseId, grade: g.grade, score: g.score, owner: g.owner, name: g.registration?.name || `Agent ${baseId}` });
}
let nextId = Number(await read(id, A.id.abi, "nextId", []));
for (const a of agents) {
  // Payouts go to an address derived from the Base owner, so the demo is self-contained.
  const step = await call(`register Base agent ${a.baseId}`, id, A.id, "register", [`erc8004:eip155:8453:0x8004A169FB4a3325136EB29fA0ceB6D2e539a432:${a.baseId}`, a.owner]);
  a.tachiId = state.steps[`agent ${a.baseId}`]?.tachiId ?? nextId++;
  state.steps[`agent ${a.baseId}`] = { tachiId: a.tachiId, tx: step.tx };
  save();
  await call(`post Credits grade for Base agent ${a.baseId} (${a.grade} ${a.score})`, rep, A.rep, "giveFeedback", [BigInt(a.tachiId), BigInt(a.score), 0, "credits-grade", "x402"]);
}

await call("mint 1 tUSD", usd, A.usd, "mint", [me, 1_000_000n]);
await call("approve CreditGate", usd, A.usd, "approve", [gate, 30_000n]);
await call("deposit 0.03 tUSD", gate, A.gate, "deposit", [30_000n]);
const [good, bad] = agents;
await call(`pay ${good.name} (${good.grade} ${good.score}): allowed`, gate, A.gate, "pay", [BigInt(good.tachiId), 10_000n, `graded ${good.grade} ${good.score} by Credits`]);
await call(`pay ${bad.name} (${bad.grade} ${bad.score}): refused`, gate, A.gate, "pay", [BigInt(bad.tachiId), 10_000n, `graded ${bad.grade} ${bad.score} by Credits`]);

const left = await read(gate, A.gate.abi, "balanceOf", [me]);
const paidGood = await read(usd, A.usd.abi, "balanceOf", [good.owner]);
const paidBad = await read(usd, A.usd.abi, "balanceOf", [bad.owner]);
state.result = { gateBalance: String(left), paidGood: String(paidGood), paidBad: String(paidBad), agents };
save();
console.log(`\nCreditGate balance ${left} (started 30000). ${good.name} received ${paidGood}; ${bad.name} received ${paidBad}.`);
