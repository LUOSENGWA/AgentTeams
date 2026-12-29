#!/usr/bin/env python3
"""T-64 isolated stack teardown: removes ONLY t68c-* containers/volumes/network.

Refuses to touch anything not prefixed t68c- / not carrying the t68c iso label.
Never touches r185-* containers/volumes/network. Bind dirs /tmp/t68c-home and
/tmp/t68c-manager are our own and removed.
"""
import json
import os
import subprocess
import sys

KEEP_PREFIX = "r185-"
NET = "t68c-net"
BIND_DIRS = ["/tmp/t68c-home", "/tmp/t68c-manager"]


def run(args):
    return subprocess.run(args, capture_output=True, text=True)


def containers():
    r = run(["docker", "ps", "-a", "--format", "{{.Names}}\t{{.Label \"io.agentteams.iso\"}}"])
    out = []
    for line in r.stdout.splitlines():
        name, _, label = line.partition("\t")
        if name.startswith(KEEP_PREFIX):
            continue
        if name.startswith("t68c-") or label == "t68c-5chain-20261229":
            out.append(name)
    return out


def volumes():
    r = run(["docker", "volume", "ls", "--format", "{{.Name}}"])
    return [v for v in r.stdout.split() if v.startswith("t68c-")]


def main():
    dry = "--dry-run" in sys.argv
    cs = containers()
    vs = volumes()
    print("containers to remove:", cs)
    print("volumes to remove:", vs)
    if dry:
        return 0
    for c in cs:
        r = run(["docker", "rm", "-f", c])
        print("rm container", c, "rc=%d" % r.returncode, r.stderr.strip()[:200])
    r = run(["docker", "network", "rm", NET])
    print("rm network", NET, "rc=%d" % r.returncode, r.stderr.strip()[:200])
    for v in vs:
        r = run(["docker", "volume", "rm", v])
        print("rm volume", v, "rc=%d" % r.returncode, r.stderr.strip()[:200])
    for d in BIND_DIRS:
        if os.path.isdir(d) and d.startswith("/tmp/t68c-"):
            r = run(["rm", "-rf", d])
            print("rm dir", d, "rc=%d" % r.returncode)
    print("teardown done")
    return 0


if __name__ == "__main__":
    sys.exit(main())
