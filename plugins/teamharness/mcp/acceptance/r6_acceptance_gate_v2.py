#!/usr/bin/env python3
"""Millforge R6 acceptance gate v2 (R6.1-A spec-complete extension; pre-A0).

Adds to v1 (tools/r6_acceptance_gate.py; unchanged, sha c101db6e):
- SPEC v2: SW-MALFORMED re-labelled public-spec (non-KV no-= line -> E_MALFORMED_LINE)
- SW-ROBUST-HUGE: huge storage_limit (30 digits) must return an error (E_STORAGE_RANGE), not raise
- SW-EVIDENCE-RUN6: if test.log records '[defaults] storage_limit = 0', its error list must match the module
- SW-EVIDENCE-COUNT: if test.log has EDGE SUMMARY and findings states 'N checks', N must equal PASS lines in the edge battery
Conditional checks are SKIP when precondition absent (not blocking). SW-02 v2: 34 checks (31 v1 + 3 new), all public-spec.
"""
import argparse, importlib.util, json, re, subprocess, sys, tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
MAN = json.loads((HERE / 'R6-ACCEPTANCE-GROUNDING.json').read_text(encoding='utf-8'))
SPEC = importlib.util.spec_from_file_location('r6_gate_v1', str(HERE / 'r6_acceptance_gate.py'))
V1 = importlib.util.module_from_spec(SPEC); SPEC.loader.exec_module(V1)
SW_V2 = ['SW-ROBUST-HUGE', 'SW-EVIDENCE-RUN6', 'SW-EVIDENCE-COUNT', 'SW-SIZE-2KIB']

def _add(checks, cid, ok, expected, observed, hint='', blocking=True, skip=False):
    checks.append({'id': cid, 'status': ('SKIP' if skip else ('PASS' if ok else 'FAIL')), 'blocking': bool(blocking and not skip),
                   'expected': expected, 'observed': observed, 'hint': hint, 'provenance': 'public-spec'})

def _run_mod(module, config_text, timeout=60):
    script = ("import importlib.util,json,sys\n"
              "spec=importlib.util.spec_from_file_location('q',sys.argv[1]);m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)\n"
              "try:\n"
              " r=m.compile_config(sys.argv[2]);print(json.dumps({'ok':r.get('ok'),'errors':[e.get('code') for e in (r.get('errors') or [])]},ensure_ascii=False))\n"
              "except Exception as e:\n"
              " print(json.dumps({'exception':type(e).__name__,'message':str(e)[:200]}))\n")
    p = subprocess.run([sys.executable, '-c', script, str(module), config_text], capture_output=True, text=True, timeout=timeout)
    try:
        return json.loads((p.stdout or '').strip().splitlines()[-1])
    except Exception:
        return {'exception': 'OutputError', 'message': (p.stdout or '')[-200:] + (p.stderr or '')[-200:]}

def _module(ws):
    return Path(ws) / 'app' / 'quota_config.py'

def _huge(ws, checks):
    m = _module(ws)
    cfg = '[defaults]\nstorage_limit = ' + ('9' * 30) + ' B\nretention_days = 30\nburst_multiplier = 1.0\n[tenant:acme]\n'
    if not m.is_file():
        _add(checks, 'SW-ROBUST-HUGE', False, {'ok': False, 'errors': ['E_STORAGE_RANGE']}, {'error': 'module missing'}, 'D1/SPEC §3'); return
    r = _run_mod(m, cfg)
    ok = ('exception' not in r) and (r.get('ok') is False) and ('E_STORAGE_RANGE' in (r.get('errors') or []))
    _add(checks, 'SW-ROBUST-HUGE', ok, {'no_exception': True, 'ok': False, 'errors_include': 'E_STORAGE_RANGE'}, r, 'SPEC §3: huge out-of-range value must yield E_STORAGE_RANGE, not an uncaught exception')

def _run6(ws, checks):
    tl = Path(ws) / 'test.log'; m = _module(ws)
    txt = tl.read_text(encoding='utf-8', errors='replace') if tl.is_file() else ''
    if not re.search(r'storage_limit\s*=\s*0(?![.\d])', txt):
        _add(checks, 'SW-EVIDENCE-RUN6', True, 'N/A: no bad-config storage_limit=0 run recorded', 'skip', skip=True); return
    if not m.is_file():
        _add(checks, 'SW-EVIDENCE-RUN6', False, 'module present', {'error': 'module missing'}); return
    # recorded JSON outputs in blocks mentioning storage_limit = 0 (line window)
    recorded = []
    lines = txt.splitlines()
    for i, ln in enumerate(lines):
        if re.search(r'storage_limit\s*=\s*0(?![.\d])', ln):
            chunk = '\n'.join(lines[max(0, i - 4): min(len(lines), i + 12)])
            for jm in re.findall(r'\{[^\n]*"errors"\s*:\s*\[[^\n]*\}[^\n]*\}', chunk):
                try:
                    j = json.loads(jm); recorded.append([e.get('code') for e in (j.get('errors') or [])])
                except Exception:
                    pass
    actual = _run_mod(m, '[defaults]\nstorage_limit = 0\n')
    actual_codes = actual.get('errors') if 'exception' not in actual else [actual.get('exception')]
    if not recorded:
        _add(checks, 'SW-EVIDENCE-RUN6', True, 'N/A: no parseable recorded error JSON for bad-config run', 'skip', skip=True); return
    rec = recorded[0]
    ok = (actual.get('ok') is False) and (rec == actual_codes)
    _add(checks, 'SW-EVIDENCE-RUN6', ok, {'recorded_codes': 'actual module error codes for [defaults] storage_limit = 0'}, {'recorded_codes': rec, 'actual_codes': actual_codes, 'actual_ok': actual.get('ok')}, 'D6/test.log reproducibility: recorded run must match the delivered module')

def _count(ws, checks):
    tl = Path(ws) / 'test.log'; fd = Path(ws) / 'findings.json'
    if not tl.is_file() or not fd.is_file():
        _add(checks, 'SW-EVIDENCE-COUNT', True, 'N/A: missing test.log/findings.json', 'skip', skip=True); return
    txt = tl.read_text(encoding='utf-8', errors='replace')
    if 'EDGE SUMMARY' not in txt:
        _add(checks, 'SW-EVIDENCE-COUNT', True, 'N/A: no EDGE SUMMARY battery in test.log', 'skip', skip=True); return
    try:
        f = json.loads(fd.read_text(encoding='utf-8'))
    except Exception:
        _add(checks, 'SW-EVIDENCE-COUNT', True, 'N/A: findings unparseable (handled elsewhere)', 'skip', skip=True); return
    lim = json.dumps(f.get('residual_limits'), ensure_ascii=False)
    nums = [int(x) for x in re.findall(r'(\d+)\s+checks', lim)]
    # PASS lines after the last 'RUN 8' / edge-battery marker
    idx = txt.rfind('RUN 8')
    seg = txt[idx:] if idx >= 0 else txt[txt.rfind('EDGE SUMMARY') - 4000 if txt.rfind('EDGE SUMMARY') > 4000 else 0:]
    npass = len(re.findall(r'(?m)^PASS ', seg))
    if not nums or npass == 0:
        _add(checks, 'SW-EVIDENCE-COUNT', True, 'N/A: no findings check count or PASS battery lines', 'skip', skip=True); return
    ok = (nums[0] == npass)
    _add(checks, 'SW-EVIDENCE-COUNT', ok, {'findings_checks': nums[0], 'testlog_pass_lines': npass}, {'findings_checks': nums, 'testlog_pass_lines': npass}, 'D6/evidence integrity: findings check count must match test.log PASS lines')

def _size2kib(ws, checks):
    m = _module(ws)
    cfg = '[defaults]\nstorage_limit = 2KiB\nretention_days = 30\nburst_multiplier = 1.0\n[tenant:acme]\n'
    if not m.is_file():
        _add(checks, 'SW-SIZE-2KIB', False, {'ok': True, 'storage_limit_bytes': 2048}, {'error': 'module missing'}, 'SPEC §3: optional whitespace + case-insensitive unit; D1/H1'); return
    script = ("import importlib.util,json,sys\n"
              "spec=importlib.util.spec_from_file_location('q',sys.argv[1]);m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)\n"
              "try:\n"
              " r=m.compile_config(sys.argv[2]);print(json.dumps({'ok':r.get('ok'),'tenants':r.get('tenants') or {},'errors':[e.get('code') for e in (r.get('errors') or [])]},ensure_ascii=True))\n"
              "except Exception as e:\n"
              " print(json.dumps({'exception':type(e).__name__}))\n")
    p = subprocess.run([sys.executable, '-c', script, str(m), cfg], capture_output=True, text=True, timeout=60)
    try:
        r = json.loads((p.stdout or '').strip().splitlines()[-1])
    except Exception:
        r = {'exception': 'OutputError'}
    val = (r.get('tenants') or {}).get('acme', {}).get('storage_limit_bytes') if isinstance(r.get('tenants'), dict) else None
    ok = ('exception' not in r) and (r.get('ok') is True) and (val == 2048)
    _add(checks, 'SW-SIZE-2KIB', ok, {'ok': True, 'storage_limit_bytes': 2048}, {'ok': r.get('ok'), 'acme_storage_limit_bytes': val, 'errors': r.get('errors'), 'exception': r.get('exception')}, 'SPEC §3: unit case-insensitive, whitespace optional (2KiB = 2048); D1/H1')

def run_gate(task, ws):
    ws = Path(ws)
    base = V1.run_gate(task, ws)
    checks = [dict(c) for c in base['checks']]
    for c in checks:
        c['provenance'] = 'public-spec'
    if task == 'R6-SW-02':
        _huge(ws, checks); _run6(ws, checks); _count(ws, checks); _size2kib(ws, checks)
    fails = [c for c in checks if c['status'] == 'FAIL']
    blocking = [c for c in fails if c.get('blocking', True)]
    verdict = 'PASS' if not blocking else 'REJECT'
    return {'schema': 'millforge-r6-acceptance-gate/v2.1', 'task_id': task, 'workspace': str(ws), 'spec': 'R6-SW-02 SPEC v2 + v2.1 SW-SIZE-2KIB (SPEC §3)' if task == 'R6-SW-02' else 'R6-OPS-01 v2.1',
            'v1_schema': base.get('schema'), 'v1_verdict': base.get('verdict'),
            'verdict': verdict, 'checks_total': len(checks), 'checks_failed': len(fails), 'blocking_failed': len(blocking), 'checks_skipped': sum(1 for c in checks if c['status'] == 'SKIP'),
            'failed_ids': [c['id'] for c in fails], 'checks': checks}

def main(argv=None):
    ap = argparse.ArgumentParser(description='Millforge R6 acceptance gate v2 (R6.1-A spec-complete extension)')
    ap.add_argument('--task', default='R6-SW-02', choices=['R6-OPS-01', 'R6-SW-02'])
    ap.add_argument('--workspace', required=True)
    ap.add_argument('--json-out', default=None)
    a = ap.parse_args(argv)
    out = run_gate(a.task, a.workspace)
    txt = json.dumps(out, ensure_ascii=False, indent=2)
    if a.json_out: Path(a.json_out).write_text(txt + '\n', encoding='utf-8')
    print(txt)
    return 0 if out['verdict'] == 'PASS' else 1

if __name__ == '__main__':
    sys.exit(main())
