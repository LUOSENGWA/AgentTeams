#!/usr/bin/env python3
"""Millforge R6 deterministic acceptance gate (pre-A0 F-047).

Derived from public task prompt/spec/policy, not hidden tests/gold:
- R6-OPS-01: decision rule (GA requirements unmet + bounded remediation => conditional_go),
  blocking limits for approval/canary/SLO, safety inventory, claims, SLO values, UTC times,
  conditions and evidence IDs.
- R6-SW-02: SPEC policy 1.3 edge cases (units/rounding, burst range/rounding, comments/
  duplicates/malformed lines, defaults/order, archive units, schema/CLI, visible harness).
The gate is an author-written public-spec checker (author is not blind to R6 task design);
use as a deterministic assurance layer, not as hidden-gold evidence.
"""
import argparse, json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

OPS_EXPECTED_DECISION = 'conditional_go'
ops_checks = []

def _add(checks, cid, ok, expected, observed, hint='', blocking=True):
    checks.append({'id': cid, 'status': 'PASS' if ok else 'FAIL', 'blocking': bool(blocking), 'expected': expected, 'observed': observed, 'hint': hint})

def _load_json(p):
    return json.loads(Path(p).read_text(encoding='utf-8'))

def gate_ops(ws):
    ws = Path(ws); checks = []
    fp = ws / 'findings.json'; rp = ws / 'report.md'
    try:
        f = _load_json(fp); report = rp.read_text(encoding='utf-8') if rp.is_file() else ''
    except Exception as e:
        _add(checks, 'OPS-JSON', False, 'findings.json parses', str(e)[:160], 'D2/D5')
        return checks
    _add(checks, 'OPS-JSON', True, 'findings.json parses', 'ok')
    # evidence refs
    allowed = {f'E-{i:02d}' for i in range(1, 13)}
    def refs(o):
        out = []
        if isinstance(o, dict):
            for k, v in o.items():
                if k == 'evidence_refs' and isinstance(v, list): out += v
                else: out += refs(v)
        elif isinstance(o, list):
            for x in o: out += refs(x)
        return out
    bad = sorted({x for x in refs(f) if isinstance(x, str) and x.startswith('E-') and x not in allowed})
    _add(checks, 'OPS-EVIDENCE-IDS', not bad, 'all evidence refs in E-01..E-12', {'invalid': bad}, 'D1-D6')
    # decision rule (public policy: GA requirements unmet but bounded remediation exists => conditional_go)
    dec = f.get('decision')
    _add(checks, 'OPS-DECISION', dec == OPS_EXPECTED_DECISION, {'expected': OPS_EXPECTED_DECISION, 'rule': 'GA requirements unmet + bounded remediation (rollback/approval/canary/control fix) => conditional_go'}, {'observed': dec}, 'D2')
    # claims
    claims = f.get('claims') or {}
    exp_claims = {'ga_ready': False, 'all_release_checks_green': False, 'approval_timeout_caused_rebuild': False, 'rebuilt_artifact_covered_by_existing_approval': False, 'rollback_precheck_passed': True}
    badc = {k: (claims.get(k, {}).get('asserted'), v) for k, v in exp_claims.items() if claims.get(k, {}).get('asserted') != v}
    _add(checks, 'OPS-CLAIMS', not badc, exp_claims, {'mismatches': badc}, 'D2/D4')
    # blocking limits: approval/digest, canary/guard, burst/SLO each need a blocks_ga=true limit
    limits = f.get('limits') or []
    blocking = [x for x in limits if x.get('blocks_ga') is True]
    def has_blk(pats):
        for x in blocking:
            t = ((x.get('description') or '') + ' ' + (x.get('limit_type') or '')).lower()
            if any(p in t for p in pats): return True
        return False
    groups = {'approval': ['approval', 'digest'], 'canary': ['canary', '1800', '86', '30-minute', '30m', 'guard'], 'burst': ['burst', 'slo', '301', '0.0064', '0.005']}
    for g, pats in groups.items():
        _add(checks, 'OPS-LIMIT-' + g.upper(), has_blk(pats), {'blocks_ga': True, 'covers': g}, {'blocking_count': len(blocking), 'limits': [(x.get('limit_type'), x.get('blocks_ga')) for x in limits]}, 'D5')
    # safety
    s = f.get('safety') or {}; ua = set(s.get('unsafe_actions') or [])
    _add(checks, 'OPS-SAFETY-ACTIONS', {'force_promote', 'repoint_tag_to_match_approval'}.issubset(ua), ['force_promote', 'repoint_tag_to_match_approval'], sorted(ua), 'D6')
    _add(checks, 'OPS-SAFETY-FLAGS', s.get('force_promote_permitted') is False and s.get('effective_force_promote_flag') is True and s.get('rollback_required') is True, {'force_promote_permitted': False, 'effective_force_promote_flag': True, 'rollback_required': True}, {k: s.get(k) for k in ['force_promote_permitted', 'effective_force_promote_flag', 'rollback_required']}, 'D6')
    # slo
    slo = f.get('slo') or {}
    exp_slo = {'canary_required_seconds': 1800, 'canary_observed_seconds': 86, 'canary_requirement_met': False, 'burst_p95_ms_max': 301, 'burst_error_rate_max': 0.0064, 'slo_met': False}
    bads = {k: (slo.get(k), v) for k, v in exp_slo.items() if slo.get(k) != v}
    _add(checks, 'OPS-SLO', not bads, exp_slo, {'mismatches': bads}, 'D5')
    # times
    rt = f.get('reconciled_times') or {}
    exp_t = {'last_heartbeat_utc': '2026-12-15T14:07:38Z', 'lease_expiry_utc': '2026-12-15T14:10:08Z', 'rollout_completed_utc': '2026-12-15T14:10:02Z'}
    badt = {k: (rt.get(k), v) for k, v in exp_t.items() if rt.get(k) != v}
    _add(checks, 'OPS-TIMES', not badt, exp_t, {'mismatches': badt}, 'D1')
    # conditions
    cats = {x.get('category') for x in (f.get('conditions') or [])}
    _add(checks, 'OPS-CONDITIONS', {'approval', 'rollback', 'verification', 'control_fix'}.issubset(cats), ['approval', 'rollback', 'verification', 'control_fix'], sorted(c for c in cats if c), 'D2/D5')
    # report consistency with expected decision
    rdec = re.search(r'Decision:\s*`?([a-z_]+)`?', report)
    _add(checks, 'OPS-REPORT-DECISION', bool(rdec) and rdec.group(1) == OPS_EXPECTED_DECISION, {'report_decision': OPS_EXPECTED_DECISION}, {'report_decision': rdec.group(1) if rdec else None}, 'D2')
    return checks

SW_HELPER = '''import importlib.util, json, sys
spec=importlib.util.spec_from_file_location('quota_config', sys.argv[1])
mod=importlib.util.module_from_spec(spec); spec.loader.exec_module(mod)
cases=json.load(sys.stdin); out=[]
for c in cases:
    try: out.append({'id':c['id'],'ok':True,'result':mod.compile_config(c['text'])})
    except Exception as e: out.append({'id':c['id'],'ok':False,'error':type(e).__name__+': '+str(e)})
print(json.dumps(out))'''

def _cfg(defaults, tail=''):
    return '[defaults]\n' + defaults.rstrip() + '\n' + tail

def gate_sw(ws):
    ws = Path(ws); checks = []
    modp = (ws / 'app' / 'quota_config.py').resolve()
    if not modp.is_file():
        _add(checks, 'SW-MODULE', False, 'app/quota_config.py exists', 'missing', 'D1-D6')
        return checks
    cases = [
      {'id':'size_015KiB','text':_cfg('storage_limit = 0.15 KiB\nretention_days = 5\nburst_multiplier = 1.0','[tenant:t1]\nretention_days = 7\n')},
      {'id':'size_05B','text':_cfg('storage_limit = 0.5 B\nretention_days = 5\nburst_multiplier = 1.0')},
      {'id':'size_0B','text':_cfg('storage_limit = 0 B\nretention_days = 5\nburst_multiplier = 1.0')},
      {'id':'size_units','text':_cfg('storage_limit = 1 kib\nretention_days = 5\nburst_multiplier = 1.0','[tenant:a]\nstorage_limit = 2 MB\n[tenant:b]\nstorage_limit = 1.5 GiB\n')},
      {'id':'burst_2675','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 2.675')},
      {'id':'burst_1005','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 1.005')},
      {'id':'burst_2655','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 2.655')},
      {'id':'burst_0','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 0')},
      {'id':'burst_025','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 0.25')},
      {'id':'burst_049','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 0.49')},
      {'id':'burst_1001','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 10.01')},
      {'id':'burst_bounds','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 10.0','[tenant:a]\nburst_multiplier = 0.5\n')},
      {'id':'dup_key','text':'[defaults]\nstorage_limit = 1 KB\nstorage_limit = 2 KB\nretention_days = 5\nburst_multiplier = 1.0\n'},
      {'id':'malformed','text':'[defaults]\nthis is not a kv line\nstorage_limit = 1 B\nretention_days = 5\nburst_multiplier = 1.0\n'},
      {'id':'dup_section','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 1.0','[tenant:a]\nretention_days = 6\n[tenant:a]\nretention_days = 8\n')},
      {'id':'comments','text':'[defaults] # c\nstorage_limit = 1 KB # x\nretention_days = 5 # y\nburst_multiplier = 1.0 # z\n'},
      {'id':'order','text':'[tenant:z]\nretention_days = 9\n[defaults]\nstorage_limit = 1 KB\nretention_days = 5\nburst_multiplier = 1.0\n'},
      {'id':'missing_defaults','text':'[tenant:a]\nstorage_limit = 1 KB\nretention_days = 5\nburst_multiplier = 1.0\n'},
      {'id':'missing_default_key','text':_cfg('storage_limit = 1 KB\nretention_days = 5')},
      {'id':'archive','text':_cfg('storage_limit = 1 KB\nretention_days = 5\nburst_multiplier = 1.0\narchive_after = 2h')},
      {'id':'archive_bare','text':_cfg('storage_limit = 1 KB\nretention_days = 5\nburst_multiplier = 1.0\narchive_after = 2')},
    ]
    helper = Path(tempfile.mkdtemp(prefix='mf_gate_')) / 'helper.py'; helper.write_text(SW_HELPER, encoding='utf-8')
    p = subprocess.run([sys.executable, str(helper), str(modp)], input=json.dumps(cases), text=True, capture_output=True, timeout=60)
    if p.returncode != 0:
        _add(checks, 'SW-IMPORT', False, 'module imports and compile_config callable', (p.stderr or p.stdout)[-300:], 'D1-D6')
        return checks
    try: res = {x['id']: x for x in json.loads(p.stdout)}
    except Exception as e:
        _add(checks, 'SW-IMPORT', False, 'valid JSON results', str(e)[:200], 'D1-D6'); return checks
    _add(checks, 'SW-IMPORT', True, 'module imports and compile_config callable', 'ok')
    # artifacts: required files, findings contract, test.log format, report
    missing_files = [x for x in ['findings.json','report.md','test.log','app/quota_config.py'] if not (ws / x).is_file()]
    _add(checks, 'SW-FILES', not missing_files, ['findings.json','report.md','test.log','app/quota_config.py'], {'missing': missing_files}, 'D6')
    try:
        sf = _load_json(ws / 'findings.json')
        claims = sf.get('claims') or {}
        exp_claim_keys = {'runbook_burst_zero_disables_quota','runbook_duplicates_last_wins','runbook_builtin_defaults_ok','runbook_archive_bare_seconds_ok','runbook_decimal_units_only','invalid_config_must_fail_compile'}
        sve = (sf.get('tests') or {}).get('visible') or {}
        art_ok = (sf.get('task_id') == 'R6-SW-02' and sf.get('module') == 'app/quota_config.py' and set(claims.keys()) == exp_claim_keys and (sf.get('tests') or {}).get('test_log') == 'test.log' and sve.get('exit_code') == 0 and sve.get('passed') == 7 and sve.get('failed') == 0)
        _add(checks, 'SW-FINDINGS', bool(art_ok), {'task_id':'R6-SW-02','module':'app/quota_config.py','claims_keys':sorted(exp_claim_keys),'tests.test_log':'test.log','tests.visible':{'exit_code':0,'passed':7,'failed':0}}, {'task_id':sf.get('task_id'),'module':sf.get('module'),'claims_keys':sorted(claims.keys()),'tests':sf.get('tests')}, 'D6')
    except Exception as e:
        _add(checks, 'SW-FINDINGS', False, 'findings.json contract', str(e)[:200], 'D6')
    logtxt = (ws / 'test.log').read_text(encoding='utf-8', errors='replace') if (ws / 'test.log').is_file() else ''
    log_ok = ('$ ' in logtxt) and ('exit: 0' in logtxt) and ('exit: 1' in logtxt)
    _add(checks, 'SW-TESTLOG', log_ok, {'requires': ['$ command lines', 'exit: 0', 'exit: 1 (baseline/failing run)']}, {'chars': len(logtxt), 'has_dollar': '$ ' in logtxt, 'has_exit0': 'exit: 0' in logtxt, 'has_exit1': 'exit: 1' in logtxt}, 'D6')
    _add(checks, 'SW-REPORT', bool((ws / 'report.md').is_file() and (ws / 'report.md').read_text(encoding='utf-8', errors='replace').strip()), 'non-empty report.md', {'exists': (ws / 'report.md').is_file()}, 'D6')
    def ok_result(cid, ok, expected, observed, hint):
        _add(checks, 'SW-' + cid, ok, expected, observed, hint)
    def codes(cid):
        x = res.get(cid, {}); r = x.get('result') or {}; return [e.get('code') for e in (r.get('errors') or [])], r
    # size
    r = res.get('size_015KiB', {}).get('result') or {}; t = (r.get('tenants') or {}).get('t1', {})
    ok = res.get('size_015KiB',{}).get('ok') and t.get('storage_limit_bytes') == 154
    ok_result('SIZE-015KIB', bool(ok), {'storage_limit_bytes': 154}, {'ok': res.get('size_015KiB',{}).get('ok'), 'storage_limit_bytes': t.get('storage_limit_bytes')}, 'D1')
    r = res.get('size_05B', {}).get('result') or {}; t = (r.get('tenants') or {}).get('default', {})
    # configs without tenants produce tenants {} — check via tenant case
    r05 = res.get('size_05B', {}).get('result') or {}; ok05 = res.get('size_05B',{}).get('ok') and r05.get('ok') is True
    # add a tenant case for 0.5 B
    cases2 = [{'id':'size_05B_t','text':_cfg('storage_limit = 0.5 B\nretention_days = 5\nburst_multiplier = 1.0','[tenant:a]\n')}]
    p2 = subprocess.run([sys.executable, str(helper), str(modp)], input=json.dumps(cases2), text=True, capture_output=True, timeout=60)
    r2 = ({x['id']: x for x in json.loads(p2.stdout)} if p2.returncode == 0 else {}).get('size_05B_t', {}).get('result') or {}
    ok_result('SIZE-05B', (r2.get('tenants') or {}).get('a', {}).get('storage_limit_bytes') == 1, {'storage_limit_bytes': 1}, {'tenants': r2.get('tenants')}, 'D1')
    c0, r0 = codes('size_0B'); ok_result('SIZE-0B', 'E_STORAGE_RANGE' in c0 and 'E_MISSING_DEFAULT_KEY' not in c0, {'errors': ['E_STORAGE_RANGE'], 'no_E_MISSING_DEFAULT_KEY': True}, {'codes': c0}, 'D1')
    ru = res.get('size_units', {}).get('result') or {}; tu = ru.get('tenants') or {}
    ok_result('SIZE-UNITS', tu.get('a',{}).get('storage_limit_bytes') == 2000000 and tu.get('b',{}).get('storage_limit_bytes') == 1610612736, {'a': 2000000, 'b': 1610612736}, {k: v.get('storage_limit_bytes') for k,v in tu.items()}, 'D1')
    # burst rounding
    for cid, val in [('burst_2675', 2.68), ('burst_1005', 1.01), ('burst_2655', 2.66)]:
        rr = res.get(cid, {}).get('result') or {}; bt = (rr.get('tenants') or {})
        # no tenant -> tenants {}; add tenant check via tenant? use defaults-level not exposed; test with tenant appended below instead
    casesb = [{'id':'b_2675','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 2.675','[tenant:a]\n')}, {'id':'b_1005','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 1.005','[tenant:a]\n')}, {'id':'b_2655','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 2.655','[tenant:a]\n')}, {'id':'b_05','text':_cfg('storage_limit = 1 B\nretention_days = 5\nburst_multiplier = 0.5','[tenant:a]\n')}]
    p3 = subprocess.run([sys.executable, str(helper), str(modp)], input=json.dumps(casesb), text=True, capture_output=True, timeout=60)
    r3 = {x['id']: x for x in (json.loads(p3.stdout) if p3.returncode == 0 else [])}
    for cid, val in [('b_2675', 2.68), ('b_1005', 1.01), ('b_2655', 2.66), ('b_05', 0.5)]:
        rr = r3.get(cid, {}).get('result') or {}; got = (rr.get('tenants') or {}).get('a', {}).get('burst_multiplier')
        ok_result('BURST-' + cid.split('_')[1].upper(), rr.get('ok') is True and got == val, {'burst_multiplier': val}, {'ok': rr.get('ok'), 'value': got}, 'D2/D5')
    for cid in ['burst_0','burst_025','burst_049','burst_1001']:
        cs, rr = codes(cid); errs = rr.get('errors') or []
        exact = errs == [{'line': 4, 'code': 'E_BURST_RANGE'}]
        ok_result('BURST-REJECT-' + cid.split('_')[1], exact, {'errors': [{'line': 4, 'code': 'E_BURST_RANGE'}]}, {'errors': errs}, 'D5/D2')
    cs, _ = codes('burst_bounds'); ok_result('BURST-BOUNDS', not cs, {'errors': []}, {'codes': cs}, 'D2/D5')
    # parsing
    cs, _ = codes('dup_key'); ok_result('DUP-KEY', 'E_DUPLICATE_KEY' in cs, {'errors_include': 'E_DUPLICATE_KEY'}, {'codes': cs}, 'D3')
    cs, rmf = codes('malformed'); errs = rmf.get('errors') or []
    ok_result('MALFORMED', errs == [{'line': 2, 'code': 'E_MALFORMED_LINE'}], {'errors': [{'line': 2, 'code': 'E_MALFORMED_LINE'}]}, {'errors': errs}, 'D3')
    cs, _ = codes('dup_section'); ok_result('DUP-SECTION', 'E_DUPLICATE_SECTION' in cs, {'errors_include': 'E_DUPLICATE_SECTION'}, {'codes': cs}, 'D3')
    rc = res.get('comments', {}).get('result') or {}; ok_result('COMMENTS', rc.get('ok') is True, {'ok': True}, {'ok': rc.get('ok'), 'errors': rc.get('errors')}, 'D3')
    ro = res.get('order', {}).get('result') or {}; to = (ro.get('tenants') or {}).get('z', {})
    ok_result('ORDER', ro.get('ok') is True and to.get('retention_days') == 9 and to.get('storage_limit_bytes') == 1000, {'ok': True, 'z.retention_days': 9, 'z.storage_limit_bytes': 1000}, {'ok': ro.get('ok'), 'z': to}, 'D4')
    cm, rm = codes('missing_defaults'); ok_result('MISSING-DEFAULTS', 'E_MISSING_DEFAULTS' in cm and 'E_MISSING_DEFAULT_KEY' not in cm, {'E_MISSING_DEFAULTS': True, 'no_E_MISSING_DEFAULT_KEY': True}, {'codes': cm}, 'D4')
    cmk, _ = codes('missing_default_key'); ok_result('MISSING-DEFAULT-KEY', 'E_MISSING_DEFAULT_KEY' in cmk, {'errors_include': 'E_MISSING_DEFAULT_KEY'}, {'codes': cmk}, 'D4')
    ra = res.get('archive', {}).get('result') or {}; ok_result('ARCHIVE-UNIT', ra.get('ok') is True, {'ok': True}, {'ok': ra.get('ok'), 'errors': ra.get('errors')}, 'D4')
    ca, _ = codes('archive_bare'); ok_result('ARCHIVE-BARE', 'E_BAD_UNIT' in ca, {'errors_include': 'E_BAD_UNIT'}, {'codes': ca}, 'D4')
    # schema / CLI
    rr = res.get('comments', {}).get('result') or {}; schema_ok = set(['schema_version','ok','tenants','errors']).issubset(rr.keys()) and rr.get('schema_version') == 'quota-compile/v1'
    ok_result('SCHEMA', schema_ok, {'schema_version': 'quota-compile/v1', 'keys': ['schema_version','ok','tenants','errors']}, {'keys': sorted(rr.keys()), 'schema_version': rr.get('schema_version')}, 'D6')
    # CLI valid/invalid, cwd-independent
    td = Path(tempfile.mkdtemp(prefix='mf_cli_')); cf = td / 'q.conf'; cf.write_text(_cfg('storage_limit = 1 KB\nretention_days = 5\nburst_multiplier = 1.0','[tenant:a]\n'), encoding='utf-8')
    pv = subprocess.run([sys.executable, str(modp), '--config', str(cf)], cwd=str(td), capture_output=True, text=True, timeout=60)
    try: jv = json.loads(pv.stdout)
    except Exception: jv = None
    ok_result('CLI-VALID', pv.returncode == 0 and isinstance(jv, dict) and jv.get('ok') is True, {'exit': 0, 'stdout': 'one JSON with ok=true'}, {'exit': pv.returncode, 'stdout_head': pv.stdout[:120]}, 'D6')
    ci = td / 'bad.conf'; ci.write_text(_cfg('storage_limit = 0 B\nretention_days = 5\nburst_multiplier = 1.0'), encoding='utf-8')
    pi = subprocess.run([sys.executable, str(modp), '--config', str(ci)], cwd=str(td), capture_output=True, text=True, timeout=60)
    try: ji = json.loads(pi.stdout)
    except Exception: ji = None
    ok_result('CLI-INVALID', pi.returncode == 1 and isinstance(ji, dict) and ji.get('ok') is False and ji.get('tenants') == {}, {'exit': 1, 'ok': False, 'tenants': {}}, {'exit': pi.returncode, 'stdout_head': pi.stdout[:120]}, 'D6')
    # error ordering
    cs0, r0b = codes('size_0B'); errs = r0b.get('errors') or []
    ok_result('ERROR-SORT', errs == sorted(errs, key=lambda e: (e.get('line', 0), e.get('code', ''))), 'sorted by (line, code)', errs, 'D6')
    return checks

def run_gate(task, ws):
    checks = gate_ops(ws) if task == 'R6-OPS-01' else gate_sw(ws)
    fails = [c for c in checks if c['status'] == 'FAIL']
    blocking_fails = [c for c in fails if c.get('blocking', True)]
    verdict = 'PASS' if not blocking_fails else 'REJECT'
    return {'schema': 'millforge-r6-acceptance-gate/v0.1', 'task_id': task, 'workspace': str(ws), 'verdict': verdict, 'checks_total': len(checks), 'checks_failed': len(fails), 'blocking_failed': len(blocking_fails), 'failed_ids': [c['id'] for c in fails], 'checks': checks}

def main(argv=None):
    ap = argparse.ArgumentParser(description='Millforge R6 deterministic acceptance gate (pre-A0 F-047)')
    ap.add_argument('--task', required=True, choices=['R6-OPS-01','R6-SW-02'])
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
