import { readFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import assert from "node:assert/strict";

if (process.argv[2] === "node") {
  const source = readFileSync(new URL("../../server/thread-events.ts", import.meta.url), "utf8");
  const start = source.indexOf("for (let i = 0; i < read; i++)");
  const end = source.indexOf("offset += read;", start);
  assert(start >= 0 && end > start);
  const scan = new Function("chunk", "read", "complete", "trailing",
    source.slice(start, end) + "return [complete, trailing]");
  const bytes = readFileSync(0);
  const times = [];
  let n = 0, tail = false;
  const cpu = () => Number(readFileSync("/proc/self/schedstat","utf8").split(" ")[0]);
  const startCpu = cpu();
  for (let i = 0; i < 2100; i++) {
    const t = process.hrtime.bigint();
    [n, tail] = scan(bytes, bytes.length, n, tail);
    times.push(Number(process.hrtime.bigint() - t));
  }
  console.error(cpu()-startCpu,readFileSync("/proc/self/status","utf8").match(/VmHWM:.*kB/)[0]);
  console.log(n, tail, JSON.stringify(times));
} else {
  for (const line of ["", "\r\n", "a\rb\n\n", "á\n\rX", '{"event":"synthetic","value":123}\r\n\n']) {
    const input = Buffer.from(line.repeat(line.length > 10 ? 2000 : 1)).subarray(0, 65536);
    let reference;
    for (const [cmd,args] of [[process.execPath,[process.argv[1],"node"]],[process.argv[2],[]]]) {
      const r = spawnSync(cmd,args,{input,encoding:"utf8"});
      assert.equal(r.status,0,r.stderr);
      const [n,tail] = r.stdout.split(" ");
      reference ??= [n,tail];
      assert.deepEqual([n,tail],reference);
      const ns = JSON.parse(r.stdout.slice(r.stdout.indexOf("["))).slice(100);
      const sum = ns.reduce((a,b)=>a+b);
      ns.sort((a,b)=>a-b);
      if (input.length === 65536) console.log(args.length ? "Node" : "Rust",
        {cpuUs:Number(r.stderr.split(" ")[0])/2100000,peakKiB:Number(r.stderr.match(/VmHWM:\s*(\d+)/)[1]),n,tail,p50us:ns[999]/1000,p95us:ns[1899]/1000,ops:Math.round(2e12/sum)});
    }
  }
}
