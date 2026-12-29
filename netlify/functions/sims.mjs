// NexLoot Upgrade-Sims (0.66.0): rechnet im Hintergrund, was jedes Raid-Item einem Charakter an DPS bringt.
// Die Datenbank stößt die Funktion an und schickt nur eine Auftragsnummer und einen Einmal-Schlüssel. Damit holt sich die Funktion
// Gear und Einstellungen (ohne Namen), rechnet mit dem Programm netlify/sims/nxsims.gz und liefert das Ergebnis ab. Ist noch ein
// Auftrag offen, bekommt sie ihn gleich dazu. Aufrufe ohne gültigen Schlüssel enden sofort.
// Gerechnet wird mit WoWSims Forever (https://github.com/wowsims/forever, MIT License, siehe netlify/sims/LICENSE-wowsims.txt).
import { spawn } from "node:child_process";
import { chmodSync, existsSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { gunzipSync } from "node:zlib";

export const config = { background: true, vcpu: 2 }; // (reine Rechenarbeit: doppelt so viel Rechenleistung kostet dasselbe, ist aber viel schneller fertig)

const ROOT = process.env.LAMBDA_TASK_ROOT || process.cwd();
const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));
const env = (k) => (globalThis.Netlify && globalThis.Netlify.env.get(k)) || process.env[k];
const MORE_MS = +env("NX_SIMS_MORE") || 8 * 60e3; // danach macht eine neue Funktion weiter (nach 15 Minuten ist für diese Schluss)
const JOB_SEC = 240; // so lange wird höchstens verfeinert
const FEST = ["tank", "gear", "build", "talente", "eigene"]; // Ergebnis steht fest, noch einmal rechnen ändert nichts

let base = null;
function site() { // Adresse und öffentlicher Schlüssel der Datenbank stehen in config.js, wie für die Webapp
  if (base) return base;
  const t = readFileSync(join(ROOT, "config.js"), "utf8"), get = (k) => (new RegExp("\\b" + k + "\\s*:\\s*[\"']([^\"']*)[\"']").exec(t) || [])[1];
  base = { url: String(get("supabaseUrl") || "").replace(/\/+$/, ""), key: get("anonKey") || "" };
  if (!/^https?:\/\//.test(base.url) || !base.key) throw new Error("config.js nicht lesbar");
  return base;
}
async function rpc(name, args, tries = 4) {
  const b = site();
  for (let i = 1; ; i++) {
    try {
      const r = await fetch(b.url + "/rest/v1/rpc/" + name, { method: "POST", headers: { apikey: b.key, "content-type": "application/json" }, body: JSON.stringify(args), signal: AbortSignal.timeout(15000) });
      if (r.ok) { const t = await r.text(); return t ? JSON.parse(t) : null; }
      const m = name + ": " + r.status;
      if (r.status < 500 && r.status !== 408 && r.status !== 429) throw Object.assign(new Error(m), { fest: true });
      throw new Error(m);
    } catch (e) {
      if (e.fest || i >= tries) throw e;
      await sleep(700 * i);
    }
  }
}

let bin = null;
function program() { // beim ersten Mal auspacken
  if (bin) return bin;
  const p = env("NX_SIMS_BIN"); if (p) return (bin = p); // (zum Testen)
  const z = readFileSync(join(ROOT, "netlify/sims/nxsims.gz")), f = join(tmpdir(), "nxsims-" + z.length);
  if (!existsSync(f)) { const n = f + "." + process.pid; writeFileSync(n, gunzipSync(z)); chmodSync(n, 0o755); renameSync(n, f); }
  return (bin = f);
}
function rechne(inp, onP) {
  return new Promise((ok, no) => {
    const c = spawn(program(), [], { stdio: ["pipe", "pipe", "pipe"] });
    let out = "", err = "";
    const stop = setTimeout(() => c.kill("SIGKILL"), (JOB_SEC + 90) * 1000);
    c.stdout.setEncoding("utf8").on("data", (d) => { out += d; });
    c.stderr.setEncoding("utf8").on("data", (d) => {
      const l = (err + d).split("\n"); err = l.pop();
      for (const x of l) { const m = /^P (\d\.\d+)$/.exec(x); if (m) onP(+m[1]); else if (x) console.log(x.slice(0, 300)); }
    });
    c.on("error", (e) => { clearTimeout(stop); no(e); });
    c.on("close", (code, sig) => {
      clearTimeout(stop);
      try { ok(JSON.parse(out)); } catch { no(new Error("Rechner endete mit " + (sig || code))); }
    });
    c.stdin.on("error", () => {});
    c.stdin.end(JSON.stringify({ ...inp, max: JOB_SEC }));
  });
}

async function weiter(req, job) { // die Zeit ist bald um: eine neue Funktion übernimmt den nächsten Auftrag
  try {
    const r = await fetch((env("URL") || new URL(req.url).origin) + "/.netlify/functions/sims", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ id: job.id, t: job.t }), signal: AbortSignal.timeout(10000) });
    if (r.ok) return;
    console.log("Auftrag " + job.id + ": nicht weitergegeben, " + r.status);
  } catch (e) { console.log("Auftrag " + job.id + ": nicht weitergegeben, " + e.message); }
  await rpc("nexloot_sims_put", { p_id: job.id, p_tok: job.t, p_err: "zeit" }).catch(() => {});
}

export default async (req) => {
  const start = Date.now();
  let b = null;
  try { b = await req.json(); } catch { /* egal */ }
  if (!b || !Number.isSafeInteger(b.id) || b.id < 1 || typeof b.t !== "string" || !/^[0-9a-f]{48}$/.test(b.t)) return new Response("nein", { status: 400 });
  let job = { id: b.id, t: b.t, inp: null };
  for (const ms of [0, 300, 500, 800, 1200, 2000, 3000, 4000]) { // (der Auftrag ist erst zu sehen, wenn die Datenbank fertig gespeichert hat)
    if (ms) await sleep(ms);
    job.inp = await rpc("nexloot_sims_take", { p_id: job.id, p_tok: job.t });
    if (!job.inp || !job.inp.wait) break;
  }
  if (!job.inp || job.inp.wait) { console.log("Auftrag " + job.id + ": gibt es nicht"); return new Response("nein", { status: 404 }); }
  while (job) {
    const { id, t, inp } = job, t0 = Date.now(), arg = { p_id: id, p_tok: t };
    let sent = 0, open = null, out = null, err = "";
    const onP = (p) => {
      if (open || Date.now() - sent < 4000) return;
      sent = Date.now(); open = rpc("nexloot_sims_put", { ...arg, p_p: p }, 1).catch(() => {}).finally(() => { open = null; });
    };
    try { out = await rechne(inp, onP); if (out.err && !FEST.includes(out.err)) { err = out.err; out = null; } } catch (e) { err = "rechner"; console.log("Auftrag " + id + ": " + e.message); }
    if (open) await open;
    console.log("Auftrag " + id + ": " + (out ? (out.err || out.b + ", " + out.n + " Varianten") : "Fehler " + err) + ", " + ((Date.now() - t0) / 1000).toFixed(1) + " s");
    const r = await rpc("nexloot_sims_put", { ...arg, ...(out ? { p_res: out } : { p_err: err || "rechner" }), p_more: true });
    job = r && r.next && r.next.inp ? r.next : null;
    if (job && Date.now() - start > MORE_MS) { await weiter(req, job); job = null; }
  }
  return new Response("ok");
};
