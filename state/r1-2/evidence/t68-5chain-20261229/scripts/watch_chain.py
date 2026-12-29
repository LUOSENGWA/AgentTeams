#!/usr/bin/env python3
"""T-64 isolated E2E chain watcher.

Polls the iso stack task API via `agt` in the t68c-embedded container and
writes a numbered snapshot under evidence/chain/ whenever the (main, execs)
status tuple changes. Also keeps a rolling raw list snapshot per change.

Usage: python3 watch_chain.py [--seconds 1800] [--interval 8]
"""
import argparse
import json
import os
import subprocess
import sys
import time

EV = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CHAIN = os.path.join(EV, "chain")
os.makedirs(CHAIN, exist_ok=True)


def agt(args, timeout=25):
    r = subprocess.run(["docker", "exec", "t68c-embedded", "sh", "-c", "agt " + args],
                       capture_output=True, text=True, timeout=timeout)
    return r.stdout, r.stderr, r.returncode


def tasks():
    out, err, rc = agt("get tasks --all --limit 30")
    try:
        return json.loads(out)
    except Exception:
        return {"_error": out[:500] + err[:500], "_rc": rc}


def signature(d):
    # status-only: lease/heartbeat version bumps are not chain transitions
    rows = []
    for t in d.get("tasks", []):
        rows.append((t.get("id"), t.get("status")))
    return tuple(sorted(rows))


def snap(write=True):
    d = tasks()
    gets = {}
    for t in d.get("tasks", []):
        tid = t.get("id")
        if not tid:
            continue
        out, _, _ = agt("task get " + tid)
        try:
            gets[tid] = json.loads(out)
        except Exception:
            gets[tid] = {"_raw": out[:800]}
    doc = {"ts": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "list": d, "get": gets}
    if write:
        n = len([f for f in os.listdir(CHAIN) if f.startswith("snap-")])
        path = os.path.join(CHAIN, "snap-%02d.json" % n)
        with open(path, "w") as f:
            json.dump(doc, f, ensure_ascii=False, indent=1)
        print("[%s] snap-%02d" % (doc["ts"], n), flush=True)
    return d, doc


def brief(d):
    return " ; ".join("%s=%s(v%s)" % (t.get("task_kind"), t.get("status"), t.get("version"))
                      for t in d.get("tasks", []))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--seconds", type=int, default=1800)
    ap.add_argument("--interval", type=int, default=8)
    a = ap.parse_args()
    t0 = time.time()
    last = None
    last_sig = None
    while time.time() - t0 < a.seconds:
        d = tasks()
        sig = signature(d)
        if sig != last_sig:
            d, doc = snap()
            last_sig = sig
            print("[%s] %s" % (doc["ts"], brief(d)), flush=True)
        last = d
        time.sleep(a.interval)
    print("watch done", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
