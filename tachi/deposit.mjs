// Onboards sats to the Tachi ledger for TACHI_KEY with a TxDeposit.
import { readFileSync } from "node:fs";
import { schnorr } from "@noble/curves/secp256k1";
import { buildTachiTxDeposit, signTachiTx, broadcastTachiTx, vtxoIdFromDeposit, waitForVtxoCommit } from "@tachibtc/taurus-vault-core";
const RPC = "https://rpc-signet.tachibtc.com";
const env = readFileSync(new URL("../.env", import.meta.url), "utf8");
const key = Buffer.from(env.match(/^TACHI_KEY=([0-9a-f]{64})$/m)[1], "hex");
const xonly = Buffer.from(schnorr.getPublicKey(key));
const signer = {
  publicKey: Buffer.concat([Buffer.from([2]), xonly]),
  sign: () => { throw new Error("ecdsa not used"); },
  signSchnorr: (h) => Buffer.from(schnorr.sign(h, key)),
};
const amount = BigInt(process.argv[2] || "20000");
const fee = BigInt(process.argv[3] || "1000");
const tx = buildTachiTxDeposit({ userXOnly: xonly, amountSats: amount, nonce: BigInt(Date.now()), feeSats: fee });
const signed = await signTachiTx(tx, signer);
const res = await broadcastTachiTx(signed, { url: RPC + "/tachi_txBroadcastSync" });
console.log("broadcast:", JSON.stringify(res).slice(0, 400));
const id = vtxoIdFromDeposit(signed);
await waitForVtxoCommit(id, { baseUrl: RPC, overallTimeoutMs: 90_000, pollIntervalMs: 2_000 });
console.log("vtxo committed:", id.toString("hex"));
