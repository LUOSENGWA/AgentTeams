#!/usr/bin/env python3
"""T-68 5-chain isolated stack deploy (t68c-*).

Builds a fresh AgentTeams stack on its own network/volumes/ports from the
12-27 local images, reusing only structural (non-secret) config from the live
r185 stack. Every secret is regenerated; the LLM API key and model/max-token
values are read read-only from live env at runtime (never printed).

Never touches r185 containers/volumes/network/ports; only `docker inspect`
(read-only) of r185-embedded/r185-service/r185-rustfs for config shape.

Usage:
  python3 deploy_iso.py [--force] [--stage up|bootstrap|health]
"""
import argparse
import json
import os
import secrets
import string
import subprocess
import sys
import time
import urllib.request

EV = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
L = os.path.join(EV, "logs")
WORK = "/tmp/t68c-iso"

NET = "t68c-net"
SUBNET = "172.29.66.0/24"
PORTS = {
    "matrix": 24267,   # embedded 6167
    "console": 24201,  # embedded 8001
    "gateway": 24280,  # embedded 8080
    "controller": 24281,  # embedded 8090
    "minio": 24290,    # embedded 9000
    "minio_console": 24291,  # embedded 9001
    "service": 24282,  # service 18080
    "rustfs": 24893,   # rustfs 9000
}
IMAGES = {
    "embedded": "agentteams/agentteams-embedded:t68-d41e2e2-20261229",
    "service": "agentteams/agentteams-service:t68-d41e2e2-20261229",
    "qwenpaw": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
    "deepseek": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
    "pi": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
    "hermes": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
    "openhuman": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
    "openclaw": "agentteams/agentteams-harness-qwenpaw:t68-d41e2e2-20261229",
}
MFGRAPH_BUNDLE = (
    "/mnt/ntfs/990Pro1/QwenPaw/qwenpaw-data/workspaces/AgentTeamGuide/"
    "state/r1-2/mfgraph-0.1.0"
)
LOGFILE = os.path.join(L, "deploy-iso.log")


def log(msg):
    line = "[%s] %s" % (time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), msg)
    print(line, flush=True)
    with open(LOGFILE, "a") as f:
        f.write(line + "\n")


def run(args, **kw):
    return subprocess.run(args, capture_output=True, text=True, **kw)


def sh(args, check=True):
    r = run(args)
    if check and r.returncode != 0:
        raise RuntimeError("command failed: %s\nstdout: %s\nstderr: %s" % (" ".join(args), r.stdout[-2000:], r.stderr[-2000:]))
    return r


def inspect(name):
    r = sh(["docker", "inspect", name])
    return json.loads(r.stdout)[0]


def live_env(name):
    c = inspect(name)
    out = {}
    for kv in c["Config"].get("Env") or []:
        if "=" in kv:
            k, v = kv.split("=", 1)
            out[k] = v
    return out, c


def gen_secrets():
    def pw(n):
        alphabet = string.ascii_letters + string.digits
        return "".join(secrets.choice(alphabet) for _ in range(n))

    return {
        "internal": secrets.token_hex(13),      # 26 chars, shared by 3 tokens
        "claims": secrets.token_hex(13)[:25],   # 25 chars, shared by taskforge/service claims
        "access": secrets.token_hex(5),         # 10 chars, S3 access key
        "secret": secrets.token_hex(16),        # 32 chars, S3 secret key
        "adminpw": pw(18),
        "miniopw": pw(18),
        "gwkey": secrets.token_hex(32),         # 64
        "reg": secrets.token_hex(32),           # 64
        "as": secrets.token_hex(32),            # 64
        "hs": secrets.token_hex(32),            # 64
    }


def transform(value, S):
    return value.replace("r185-", "t68c-")


def iso_env(name, S, kind):
    env, _ = live_env(name)
    out = dict(env)
    out["AGENTTEAMS_RESOURCE_PREFIX"] = "t68c-"
    if kind == "embedded":
        out["AGENTTEAMS_DOCKER_NETWORK"] = NET
        out["AGENTTEAMS_HOST_SHARE_DIR"] = "/tmp/t68c-home"
        out["AGENTTEAMS_WORKSPACE_DIR"] = "/tmp/t68c-manager"
        out["AGENTTEAMS_CORS_ALLOWED_ORIGINS"] = (
            "http://127.0.0.1:%d,http://127.0.0.1:%d" % (PORTS["gateway"], PORTS["controller"])
        )
        out["AGENTTEAMS_MATRIX_DOMAIN"] = "matrix-local.agentteams.io:%d" % PORTS["gateway"]
        out["AGENTTEAMS_PORT_MANAGER_CONSOLE"] = "24288"
        out["AGENTTEAMS_AI_GATEWAY_URL"] = "https://higress.sat.cctechstudio.com:7113"
        out["AGENTTEAMS_OPENAI_BASE_URL"] = "https://higress.sat.cctechstudio.com:7113/v1"
        # AGENTTEAMS_DEFAULT_MODEL / OPENAI_BASE_URL / LLM_API_KEY inherited read-only from live env (dict(env) above)
        for k in ("AGENTTEAMS_MANAGER_IMAGE", "AGENTTEAMS_WORKER_IMAGE", "AGENTTEAMS_QWENPAW_WORKER_IMAGE"):
            out[k] = IMAGES["qwenpaw"]
        out["AGENTTEAMS_DEEPSEEK_HARNESS_WORKER_IMAGE"] = IMAGES["deepseek"]
        out["AGENTTEAMS_PI_WORKER_IMAGE"] = IMAGES["pi"]
        # fresh secrets
        out["AGENTTEAMS_ADMIN_PASSWORD"] = S["adminpw"]
        out["AGENTTEAMS_MINIO_PASSWORD"] = S["miniopw"]
        out["AGENTTEAMS_FS_ACCESS_KEY"] = S["access"]
        out["AGENTTEAMS_FS_SECRET_KEY"] = S["secret"]
        out["AGENTTEAMS_INTERNAL_TOKEN"] = S["internal"]
        out["AGENTTEAMS_TASKFORGE_INTERNAL_TOKEN"] = S["internal"]
        out["AGENTTEAMS_TASKFORGE_CLAIMS_SECRET"] = S["claims"]
        out["AGENTTEAMS_MANAGER_GATEWAY_KEY"] = S["gwkey"]
        out["AGENTTEAMS_MATRIX_APPSERVICE_AS_TOKEN"] = S["as"]
        out["AGENTTEAMS_MATRIX_APPSERVICE_HS_TOKEN"] = S["hs"]
        out["AGENTTEAMS_REGISTRATION_TOKEN"] = S["reg"]
    elif kind == "service":
        e2, _ = live_env("r185-embedded")
        if e2.get("AGENTTEAMS_OPENAI_BASE_URL"): out["LLM_BASE_URL"] = e2["AGENTTEAMS_OPENAI_BASE_URL"]
        if e2.get("AGENTTEAMS_DEFAULT_MODEL"): out["LLM_MODEL_NAME"] = e2["AGENTTEAMS_DEFAULT_MODEL"]
        if e2.get("AGENTTEAMS_LLM_API_KEY"): out["LLM_API_KEY"] = e2["AGENTTEAMS_LLM_API_KEY"]
        out["AGENTTEAMS_SERVICE_INTERNAL_TOKEN"] = S["internal"]
        out["AGENTTEAMS_SERVICE_CLAIMS_SECRET"] = S["claims"]
        out["AGENTTEAMS_SERVICE_SERVICE_ID"] = "t68c-svc-1"
        out["AGENTTEAMS_SERVICE_KNOWLEDGE_S3_ACCESS_KEY"] = S["access"]
        out["AGENTTEAMS_SERVICE_KNOWLEDGE_S3_SECRET_KEY"] = S["secret"]
        # (LLM_BASE_URL set from live env above)
        # LLM_* inherited read-only from live env (dict(env) above); override from embedded live env below
    # non-secret host/port rewrites
    for k, v in list(out.items()):
        out[k] = transform(v, S)
    return out


def write_env_file(path, env):
    os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        for k in sorted(env):
            f.write("%s=%s\n" % (k, env[k]))
    return path


def http_code(url, timeout=5):
    try:
        with urllib.request.urlopen(url, timeout=timeout) as r:
            return r.status, r.read(200).decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        return 0, str(e)


def wait_http(url, expect=200, timeout=420, label=""):
    t0 = time.time()
    last = None
    while time.time() - t0 < timeout:
        code, body = http_code(url)
        last = (code, body)
        if code == expect:
            return True, last
        time.sleep(4)
    return False, last


def exists(kind, name):
    r = run(["docker", kind, "inspect", name])
    return r.returncode == 0


def preflight():
    for name in ["t68c-embedded", "t68c-service", "t68c-seekdb", "t68c-rustfs", "t68c-manager"]:
        if exists("container", name):
            raise SystemExit("refusing: container %s already exists (run teardown first)" % name)
    if exists("network", NET):
        raise SystemExit("refusing: network %s already exists (run teardown first)" % NET)
    for p in PORTS.values():
        r = run(["ss", "-H", "-ltn", "sport = :%d" % p])
        if r.returncode == 0 and r.stdout.strip():
            raise SystemExit("refusing: host port %d already in use: %s" % (p, r.stdout.strip()))
    for k, img in IMAGES.items():
        if k in ("hermes", "openhuman", "openclaw") and not exists("image", img):
            log("NOTE: image %s not present yet (harness build may still be running)" % img)
    os.makedirs(WORK, mode=0o700, exist_ok=True)
    os.makedirs(os.path.join(WORK, "secrets"), mode=0o700, exist_ok=True)


def stage_up():
    S = gen_secrets()
    # persist for later steps (mode 600, outside evidence)
    sec_path = os.path.join(WORK, "secrets", "t68c-secrets.json")
    fd = os.open(sec_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump(S, f)
    log("generated fresh iso secrets (not printed) at %s" % sec_path)

    log("creating network %s (%s)" % (NET, SUBNET))
    sh(["docker", "network", "create", "--driver", "bridge", "--subnet", SUBNET, NET])
    for v in ["t68c-embedded-data", "t68c-service-data", "t68c-service-sock", "t68c-seekdb-data", "t68c-rustfs-data"]:
        sh(["docker", "volume", "create", v])
    os.makedirs("/tmp/t68c-home", exist_ok=True)
    os.makedirs("/tmp/t68c-manager", exist_ok=True)

    # ---- seekdb ----
    log("starting t68c-seekdb")
    sh(["docker", "run", "-d", "--name", "t68c-seekdb", "--network", NET,
        "--restart", "unless-stopped", "--hostname", "t68c-seekdb",
        "-e", "REPORTER=docker-seekdb",
        "-v", "t68c-seekdb-data:/var/lib/seekdb",
        "--label", "io.agentteams.iso=t68c-5chain-20261229",
        "oceanbase/seekdb:latest"])

    # ---- rustfs ----
    renv, _ = live_env("r185-rustfs")
    rnew = {
        "RUSTFS_ACCESS_KEY": S["access"],
        "RUSTFS_SECRET_KEY": S["secret"],
        "RUSTFS_ADDRESS": ":9000",
        "RUSTFS_VOLUMES": "/data",
        "RUSTFS_CONSOLE_ENABLE": "false",
        "RUSTFS_CONSOLE_CORS_ALLOWED_ORIGINS": "*",
        "RUSTFS_OBS_ENVIRONMENT": "production",
        "RUSTFS_OBS_LOGGER_LEVEL": "warn",
        "RUSTFS_OBS_LOG_DIRECTORY": "/logs",
    }
    rpath = write_env_file(os.path.join(WORK, "secrets", "t68c-rustfs.env"), rnew)
    log("starting t68c-rustfs")
    sh(["docker", "run", "-d", "--name", "t68c-rustfs", "--network", NET,
        "--restart", "unless-stopped", "--user", "rustfs", "--hostname", "t68c-rustfs",
        "--env-file", rpath,
        "-v", "t68c-rustfs-data:/data",
        "-p", "127.0.0.1:%d:9000" % PORTS["rustfs"],
        "--label", "io.agentteams.iso=t68c-5chain-20261229",
        "rustfs/rustfs:1.0.4"])

    # ---- embedded ----
    e_env = iso_env("r185-embedded", S, "embedded")
    epath = write_env_file(os.path.join(WORK, "secrets", "t68c-embedded.env"), e_env)
    log("starting t68c-embedded (%s)" % IMAGES["embedded"])
    sh(["docker", "run", "-d", "--name", "t68c-embedded", "--network", NET,
        "--restart", "unless-stopped", "--hostname", "t68c-embedded",
        "--shm-size", "64m",
        "--env-file", epath,
        "-v", "t68c-embedded-data:/data",
        "-v", "/tmp/t68c-manager:/root/agentteams-fs/agents/manager",
        "-v", "/tmp/t68c-home:/root/agentteams-fs/human",
        "-v", "/var/run/docker.sock:/var/run/docker.sock",
        "-p", "127.0.0.1:%d:6167" % PORTS["matrix"],
        "-p", "127.0.0.1:%d:8001" % PORTS["console"],
        "-p", "127.0.0.1:%d:8080" % PORTS["gateway"],
        "-p", "127.0.0.1:%d:8090" % PORTS["controller"],
        "-p", "127.0.0.1:%d:9000" % PORTS["minio"],
        "-p", "127.0.0.1:%d:9001" % PORTS["minio_console"],
        "--label", "io.agentteams.iso=t68c-5chain-20261229",
        IMAGES["embedded"]])

    # ---- service ----
    s_env = iso_env("r185-service", S, "service")
    spath = write_env_file(os.path.join(WORK, "secrets", "t68c-service.env"), s_env)
    log("starting t68c-service (%s)" % IMAGES["service"])
    sh(["docker", "run", "-d", "--name", "t68c-service", "--network", NET,
        "--restart", "unless-stopped", "--user", "app", "--hostname", "t68c-service",
        "--shm-size", "64m",
        "--env-file", spath,
        "-v", "t68c-service-data:/data",
        "-v", "t68c-service-sock:/sock",
        "-v", "%s:/data/mfgraph-bundle" % MFGRAPH_BUNDLE,
        "-p", "127.0.0.1:%d:18080" % PORTS["service"],
        "--label", "io.agentteams.iso=t68c-5chain-20261229",
        IMAGES["service"]])


def stage_bootstrap():
    """Wait for seekdb, create schemas, wait for rustfs."""
    log("waiting for t68c-seekdb mysql (:2881)")
    ok = False
    for _ in range(90):
        r = run(["docker", "exec", "t68c-seekdb", "mysql", "-h127.0.0.1", "-P2881", "-uroot", "-N", "-e", "select 1"])
        if r.returncode == 0 and "1" in r.stdout:
            ok = True
            break
        time.sleep(4)
    if not ok:
        raise RuntimeError("seekdb not ready: %s %s" % (r.stdout[-500:], r.stderr[-500:]))
    log("seekdb ready; creating schemas")
    for db in ["cfg", "res", "work", "ops", "mfgraph", "mem", "powercontext"]:
        sh(["docker", "exec", "t68c-seekdb", "mysql", "-h127.0.0.1", "-P2881", "-uroot", "-e",
            "CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci" % db])
    r = sh(["docker", "exec", "t68c-seekdb", "mysql", "-h127.0.0.1", "-P2881", "-uroot", "-N", "-e",
            "show databases"])
    log("seekdb schemas now: " + " ".join(x for x in r.stdout.split() if x not in ("information_schema", "mysql", "oceanbase")))
    log("waiting for t68c-rustfs health")
    for _ in range(60):
        code, _ = http_code("http://127.0.0.1:%d/health" % PORTS["rustfs"])
        if code in (200, 401, 403, 404):
            break
        time.sleep(3)


def stage_health():
    checks = [
        ("matrix", "http://127.0.0.1:%d/_matrix/client/versions" % PORTS["matrix"]),
        ("gateway", "http://127.0.0.1:%d/healthz" % PORTS["gateway"]),
        ("controller", "http://127.0.0.1:%d/healthz" % PORTS["controller"]),
        ("service", "http://127.0.0.1:%d/healthz" % PORTS["service"]),
        ("service-ready", "http://127.0.0.1:%d/readyz" % PORTS["service"]),
    ]
    results = []
    for label, url in checks:
        ok, last = wait_http(url, 200, timeout=480, label=label)
        line = "%s %s -> %s" % ("PASS" if ok else "FAIL", label, last)
        log(line)
        results.append((label, ok, last))
    return results


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--stage", choices=["up", "bootstrap", "health", "all"], default="all")
    ap.add_argument("--force", action="store_true")
    a = ap.parse_args()
    if a.stage in ("up", "all"):
        preflight()
        stage_up()
    if a.stage in ("bootstrap", "all"):
        stage_bootstrap()
    if a.stage in ("health", "all"):
        res = stage_health()
        if not all(ok for _, ok, _ in res):
            log("HEALTH FAILED: " + "; ".join("%s=%s" % (l, last) for l, ok, last in res if not ok))
            return 1
        log("ALL HEALTH CHECKS PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
