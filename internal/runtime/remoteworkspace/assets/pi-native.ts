// The trusted host loads this extension explicitly outside the project.
// Pi's filesystem tools work on the real mount; Bash uses the authority.
import { createBashToolDefinition, type BashOperations, type ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { createConnection } from "node:net";
import { realpathSync, lstatSync, writeFileSync } from "node:fs";
import { dirname, isAbsolute, relative, resolve } from "node:path";

const root = process.env.AIH_NATIVE_ROOT;
const socket = process.env.AIH_NATIVE_SOCKET;
const readyFile = process.env.AIH_NATIVE_READY_FILE;
const nonce = process.env.AIH_NATIVE_READY_NONCE;
const allowed = ["read", "edit", "write", "bash"];
const maxFrame = 512 * 1024;

function inside(base: string, value: string): boolean {
  const rel = relative(base, value);
  return rel === "" || (!isAbsolute(rel) && rel !== ".." && !rel.startsWith("../"));
}

// A tool-level preflight, not OS containment or an atomic path lock.
function checkedPath(value: unknown, cwd: string): string {
  if (!root || typeof value !== "string" || !value || value.includes("\0") || /^[~@]/.test(value)) {
    throw new Error("explicit workspace path required");
  }
  const target = resolve(cwd, value);
  if (!inside(root, target)) throw new Error("path outside authority mount");
  let existing = target;
  for (;;) {
    try {
      const actual = realpathSync(existing);
      if (!inside(root, actual)) throw new Error("resolved path outside authority mount");
      return target;
    } catch (e: any) {
      if (e?.code !== "ENOENT" || existing === root) throw e;
      // A dangling symlink can resolve outside the mount once its target
      // is created. Never treat it as an ordinary missing file.
      try {
        lstatSync(existing);
        throw new Error("unresolvable existing workspace path");
      } catch (probe: any) {
        if (probe?.code !== "ENOENT") throw probe;
      }
      const parent = dirname(existing);
      if (parent === existing || !inside(root, parent)) throw e;
      existing = parent;
    }
  }
}

function remoteBash(command: string, cwd: string, options: Parameters<BashOperations["exec"]>[2]): Promise<{exitCode:number}> {
  return new Promise((resolveResult, reject) => {
    if (!root || !socket || typeof command !== "string" || !command.trim() ||
        Buffer.byteLength(command) > 32768 || command.includes("\0") || command.includes(root)) {
      reject(new Error("invalid authority shell command")); return;
    }
    let target: string;
    try { target = checkedPath(cwd, root); }
    catch (e) { reject(e); return; }
    const timeout = options.timeout ?? 120;
    if (!Number.isFinite(timeout) || timeout <= 0 || timeout > 1800) {
      reject(new Error("authority command timeout outside bounds")); return;
    }
    if (options.signal?.aborted) { reject(new Error("aborted")); return; }
    const conn = createConnection(socket);
    let pending = Buffer.alloc(0);
    let complete = false, dropped = false;
    const abort = () => finish(new Error("aborted"));
    const timer = setTimeout(() => finish(new Error("timeout:" + timeout)), timeout * 1000);
    function finish(error?: Error, code?: number) {
      if (complete) return;
      complete = true;
      clearTimeout(timer);
      options.signal?.removeEventListener("abort", abort);
      conn.destroy();
      if (error) reject(error);
      else resolveResult({exitCode:code!});
    }
    options.signal?.addEventListener("abort", abort, {once:true});
    if (options.signal?.aborted) { abort(); return; }
    conn.on("connect", () => {
      if (!complete) conn.write(JSON.stringify({action:"shell-stream", shell:"bash", command,
        cwd:target, timeoutMs:Math.max(1,Math.floor(timeout*1000))}) + "\n");
    });
    conn.on("error", () => finish(new Error("authority shell transport failed")));
    conn.on("end", () => finish(new Error("authority shell ended without final frame")));
    conn.on("close", () => finish(new Error("authority shell closed without final frame")));
    function deliver(raw: unknown) {
      if (raw === undefined || raw === "") return;
      if (typeof raw !== "string") throw new Error("invalid authority output");
      const bytes = Buffer.from(raw, "base64");
      if (bytes.length > 128*1024 || bytes.toString("base64") !== raw) throw new Error("invalid authority output encoding");
      if (bytes.length) options.onData(bytes);
    }
    conn.on("data", (chunk: Buffer) => {
      if (complete) return;
      try {
        pending = Buffer.concat([pending, chunk]);
        for (;;) {
          const nl = pending.indexOf(10);
          if (nl < 0) {
            if (pending.length > maxFrame) throw new Error("authority frame too large");
            break;
          }
          if (nl > maxFrame) throw new Error("authority frame too large");
          const frame = JSON.parse(pending.subarray(0,nl).toString("utf8"));
          pending = pending.subarray(nl+1);
          if (!frame || typeof frame !== "object") throw new Error("invalid authority frame");
          deliver(frame.stdout); deliver(frame.stderr);
          dropped ||= frame.dropped === true;
          if (frame.done === true) {
            if (frame.error || dropped) throw new Error(frame.error || "authority output incomplete");
            const code = frame.exitCode ?? 0;
            if (!Number.isSafeInteger(code)) throw new Error("invalid authority exit code");
            if (pending.length) throw new Error("unexpected data after authority final frame");
            finish(undefined,code);
            break;
          }
          if (frame.error) throw new Error("invalid nonfinal authority frame");
        }
      } catch (e: any) { finish(e instanceof Error ? e : new Error("invalid authority frame")); }
    });
  });
}

export default function(pi: ExtensionAPI) {
  if (!root || !socket || !readyFile || !nonce || realpathSync(process.cwd()) !== root) {
    throw new Error("AIH native Pi workspace configuration missing");
  }
  const operations: BashOperations = { exec:remoteBash };
  const bash = createBashToolDefinition(root, {operations, exposeSessionEnvironment:false});
  pi.registerTool({...bash, description:"Run Bash on the workspace authority (explicit human approval for each command). Use relative workspace paths.", promptSnippet:"Execute Bash on the workspace authority", promptGuidelines:["Use relative workspace paths. Agent-host environment and credentials are not forwarded."]});
  pi.on("tool_call", (event, ctx) => {
    if (!allowed.includes(event.toolName)) return {block:true,reason:"tool not admitted by native workspace adapter"};
    if (event.toolName === "bash") return;
    try {
      checkedPath("path" in event.input ? event.input.path : undefined, ctx.cwd);
      return;
    } catch (e: any) { return {block:true,reason:String(e?.message || "invalid workspace path")}; }
  });
  pi.on("user_bash", () => ({operations}));
  function requireTools() {
    pi.setActiveTools(allowed);
    const active = pi.getActiveTools();
    const shell = pi.getAllTools().find(tool=>tool.name==="bash");
    if (active.length !== allowed.length || allowed.some(name=>!active.includes(name)) ||
        !shell?.sourceInfo || shell.sourceInfo.source === "builtin") {
      throw new Error("native Pi tool override or allowlist unavailable");
    }
  }
  pi.on("session_start", () => {
    requireTools();
    // The host must observe the ready receipt before submitting any prompt.
    writeFileSync(readyFile, nonce, {mode:0o600,flag:"wx"});
  });
  pi.on("before_agent_start", requireTools);
}
