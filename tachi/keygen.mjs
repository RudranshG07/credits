// Creates TACHI_KEY in ../.env if missing and prints the public identifiers.
import { readFileSync, appendFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { schnorr } from "@noble/curves/secp256k1";
import { bech32m } from "@scure/base";
import { evmAddressFromPubKey } from "@tachibtc/tachi-sdk-ts";
const envPath = new URL("../.env", import.meta.url);
let env = readFileSync(envPath, "utf8");
let m = env.match(/^TACHI_KEY=([0-9a-f]{64})$/m);
if (!m) {
  const k = randomBytes(32).toString("hex");
  appendFileSync(envPath, `\nTACHI_KEY=${k}\n`);
  m = [null, k];
}
const pub = Buffer.from(schnorr.getPublicKey(Buffer.from(m[1], "hex"))).toString("hex");
const addr = bech32m.encode("tb", [1, ...bech32m.toWords(Buffer.from(pub, "hex"))]);
console.log(JSON.stringify({ pubKey: pub, taproot: addr, evm: evmAddressFromPubKey(pub) }, null, 1));
