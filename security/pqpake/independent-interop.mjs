// Test public Go/TypeScript APIs against independent upstream Python/Sage code.
import { spawn, execFileSync } from "node:child_process";
import { createInterface } from "node:readline";
import { randomBytes, createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { start, respond } from "../../web/node_modules/@schollz/pqpake/typescript/dist/index.js";

const root = fileURLToPath(new URL("../../", import.meta.url));
const sagePython = process.env.SAGE_PYTHON;
if (!sagePython || !process.env.PQPAKE_REFERENCE || !process.env.CPACE_REFERENCE)
  throw new Error("Set SAGE_PYTHON, PQPAKE_REFERENCE, CPACE_REFERENCE (see README.md)");
const pins = {
  pqpake: "1d8cc01e56dfe3d92a6d768aaa720a4615bb305f",
  cpace: "8fb4056e1b9201927d9f651b9970d9d5660c7892",
  hashToCurve: "d58a30aa856d8d7a67c1799702d24fde13e23feb",
};
for (const [directory, pin] of [[process.env.PQPAKE_REFERENCE, pins.pqpake], [process.env.CPACE_REFERENCE, pins.cpace], [process.env.CPACE_REFERENCE + "/poc/draft-irtf-cfrg-hash-to-curve", pins.hashToCurve]]) {
  if (execFileSync("git", ["-C", directory, "rev-parse", "HEAD"], { encoding: "utf8" }).trim() !== pin)
    throw new Error(`Unpinned reference checkout: ${directory}`);
  if (execFileSync("git", ["-C", directory, "diff", "--name-only"], { encoding: "utf8" }).trim())
    throw new Error(`Modified upstream source: ${directory}`);
}
const goBinary = process.env.PQ_GO_PEER ?? "/tmp/croc-pqpake-public-api-peer";
execFileSync("go", ["build", "-o", goBinary, "./security/pqpake/go-peer"], { cwd: root, stdio: "inherit" });
function rpc(command, args) {
  const child = spawn(command, args, { cwd: root, stdio: ["pipe", "pipe", "inherit"] });
  const waiting = new Map();
  let sequence = 0;
  createInterface({ input: child.stdout }).on("line", line => {
    const reply = JSON.parse(line), item = waiting.get(reply.id);
    if (!item) throw new Error(`Unexpected reply: ${line}`);
    waiting.delete(reply.id); clearTimeout(item.timer);
    if (reply.error) item.reject(new Error(reply.error)); else item.resolve(reply);
  });
  child.on("exit", (code) => {
    for (const p of waiting.values()) { clearTimeout(p.timer); p.reject(new Error(`Peer exited ${code}`)); }
  });
  return {
    request(q) {
      return new Promise((resolve, reject) => {
        const id = ++sequence;
        const timer = setTimeout(() => reject(new Error(`Timed out: ${command} ${q.op}`)), 30000);
        waiting.set(id, { resolve, reject, timer });
        child.stdin.write(JSON.stringify({ ...q, suite: 5, id }) + "\n");
      });
    },
    close() { child.stdin.end(); child.kill(); },
  };
}
const reference = rpc(sagePython, ["security/pqpake/reference_adapter.py", "--pqpake-ref", process.env.PQPAKE_REFERENCE, "--cpace-ref", process.env.CPACE_REFERENCE]);
const go = rpc(goBinary, []);
const hex = b => Buffer.from(b).toString("hex"), unhex = s => Uint8Array.from(Buffer.from(s ?? "", "hex"));
let handle = 0;
const states = new Map();
const ts = {
  async request(q) {
    const p = unhex(q.password), pub = unhex(q.public), sec = unhex(q.secret), msg = unhex(q.message);
    if (q.op === "start" || q.op === "respond") {
      const state = q.op === "start" ? start(5, p, pub, sec) : respond(5, p, pub, sec, msg);
      states.set(++handle, state.state);
      return { handle, message: hex(state.message) };
    }
    const state = states.get(q.handle); states.delete(q.handle);
    const output = state.finish(msg);
    const result = q.op === "finish-initiator" ? output.result : output;
    return { key: hex(result.key), transcript: hex(result.transcriptHash), ...(output.message ? { message: hex(output.message) } : {}) };
  },
};
const evidence = { pins, suite: "cpaceoquake-p384-mlbuaskem1024", checks: [], publicAPISuite: 5 };
try {
  // Independent reproducible fixture uses only upstream reference cryptography.
  const input = { password: hex(Buffer.from("independent-P384-fixture")), public: hex(Buffer.from("session\0receiver\0sender")), secret: "123456" };
  const first = await reference.request({ op: "start", ...input, seed: "01" });
  const second = await reference.request({ op: "respond", ...input, seed: "02", message: first.message });
  const third = await reference.request({ op: "finish-initiator", handle: first.handle, message: second.message });
  const finish = await reference.request({ op: "finish-responder", handle: second.handle, message: third.message });
  if (third.key !== finish.key || third.transcript !== finish.transcript) throw new Error("Independent reference disagrees with itself");
  writeFileSync(new URL("reference-suite5-fixture.json", import.meta.url), JSON.stringify({ pins, input, seeds: ["01", "02"], messages: [first.message, second.message, third.message], key: finish.key, transcript: finish.transcript }, null, 2) + "\n");
  for (const [name, peer] of [["Go", go], ["TypeScript", ts]]) {
    for (const refInitiates of [false, true]) {
      for (const mismatch of ["none", "password", "public", "secret"]) {
        for (let i = 0; i < 8; i++) {
          const contexts = { password: hex(randomBytes(i === 0 ? 0 : 19 + i * 23)), public: hex(randomBytes(i === 0 ? 0 : 15 + i * 13)), secret: hex(randomBytes(i === 0 ? 0 : 9 + i * 3)) };
          const other = { ...contexts };
          if (mismatch !== "none") other[mismatch] += "ff";
          const a = refInitiates ? reference : peer, b = refInitiates ? peer : reference;
          const m1 = await a.request({ op: "start", ...contexts });
          const m2 = await b.request({ op: "respond", ...other, message: m1.message });
          const m3 = await a.request({ op: "finish-initiator", handle: m1.handle, message: m2.message });
          const final = await b.request({ op: "finish-responder", handle: m2.handle, message: m3.message });
          const agrees = m3.key === final.key;
          if (agrees !== (mismatch === "none") || (agrees && m3.transcript !== final.transcript))
            throw new Error(`${name}, reference initiates=${refInitiates}, mismatch=${mismatch}, case ${i}: incorrect agreement`);
          if ([m1.message.length / 2, m2.message.length / 2, m3.message.length / 2].join() !== "99,1759,1600") throw new Error("Wire sizes disagree");
          evidence.checks.push({ peer: name, refInitiates, mismatch, case: i, agrees, transcriptAgrees: m3.transcript === final.transcript, wireDigest: createHash("sha256").update(m1.message + m2.message + m3.message).digest("hex") });
        }
      }
    }
  }
  writeFileSync(new URL("independent-interop-results.json", import.meta.url), JSON.stringify(evidence, null, 2) + "\n");
  console.log(`PASS: ${evidence.checks.length} independent suite-5 exchanges; both roles, Go and TypeScript, matching/mismatched passwords and contexts`);
} finally {
  reference.close(); go.close();
  for (const state of states.values()) state.destroy();
}
