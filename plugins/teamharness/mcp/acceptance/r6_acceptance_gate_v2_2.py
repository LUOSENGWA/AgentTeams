#!/usr/bin/env python3
"""Millforge R6 acceptance gate v2.2 (SPEC §8 test.log pairing + BOM check).

Adds to v2.1 (tools/r6_acceptance_gate_v2.py; unchanged):
- SW-EVIDENCE-PAIR: public SPEC §8 says every recorded run in test.log must
  include a line beginning with '$ ' (the command) and a line 'exit: <int>'
  (its exit code), and at least the visible-suite run plus a post-fix check
  must be recorded. A UTF-8 BOM that prefixes the first '$ ' command is a
  violation: that line does not begin with '$ ', and the following exit line
  is seen without a preceding command by the content contract. A BOM before
  prose is not by itself a violation when the recorded pairs remain valid.

The v2.1 checks and evidence remain unchanged; this file is a new version so
historical v2.1 artifacts stay reproducible. SW-02 v2.2: 36 checks (35 v2.1
+ 1 new), all public-spec. OPS-01 remains 13 checks.
"""
import argparse
import importlib.util
import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location('r6_gate_v2', str(HERE / 'r6_acceptance_gate_v2.py'))
V2 = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(V2)

SW_V2_2 = ['SW-EVIDENCE-PAIR']


def _add(checks, cid, ok, expected, observed, hint='', blocking=True, skip=False):
    checks.append({
        'id': cid,
        'status': ('SKIP' if skip else ('PASS' if ok else 'FAIL')),
        'blocking': bool(blocking and not skip),
        'expected': expected,
        'observed': observed,
        'hint': hint,
        'provenance': 'public-spec',
    })


def _pair(ws, checks):
    """Mirror the public SPEC §8 / H6 contract for test.log command/exit pairs.

    Deliberately does not decode with utf-8-sig to mirror the content contract.
    A BOM that prefixes the first '$ ' line is a violation; a BOM before prose
    is tolerated when the recorded command/exit pairs remain valid (A3 r3).
    """
    tl = Path(ws) / 'test.log'
    if not tl.is_file():
        _add(checks, 'SW-EVIDENCE-PAIR', False,
             {'test_log': 'test.log', 'pairs_min': 2, 'zero_exit_seen': True, 'no_bom_before_command': True},
             {'error': 'test.log missing'},
             'SPEC §8: write test.log at workspace root with command/exit pairs')
        return
    raw = tl.read_bytes()
    bom = raw.startswith(b'\xef\xbb\xbf')
    text = raw.decode('utf-8', errors='replace')
    issues = []
    pairs = 0
    zero_seen = False
    pending = False
    pending_line = 0
    lines = text.splitlines()
    first_unbom = (lines[0].lstrip('\ufeff').strip() if lines else '')
    bom_blocks_command = bool(bom and first_unbom.startswith('$ '))
    if bom_blocks_command:
        issues.append('line 1: UTF-8 BOM before the first "$ " command; remove the BOM so line 1 begins with "$ "')
    for lineno, raw_line in enumerate(lines, 1):
        line = raw_line.strip()
        if lineno == 1 and line.startswith('\ufeff'):
            line = line.lstrip('\ufeff')
        if line.startswith('$ '):
            if pending:
                issues.append('line %d: previous command at line %d has no exit line' % (lineno, pending_line))
            if len(line) <= 3:
                issues.append('line %d: empty command after "$ "' % lineno)
            pending = True
            pending_line = lineno
        elif re.match(r'^exit:\s*-?\d+$', line):
            if not pending:
                issues.append('line %d: exit line without a preceding command' % lineno)
            else:
                pairs += 1
                pending = False
            code = int(line.split(':', 1)[1].strip())
            if code == 0:
                zero_seen = True
    if pending:
        issues.append('line %d: command has no exit line' % pending_line)
    if pairs < 2:
        issues.append('recorded command/exit pairs=%d; SPEC §8 requires at least the visible-suite run and a post-fix check' % pairs)
    if not zero_seen:
        issues.append('no recorded exit 0 run; SPEC §8 requires a successful post-fix run')
    ok = not issues
    _add(checks, 'SW-EVIDENCE-PAIR', ok,
         {'no_bom_before_command': True, 'pairs_min': 2, 'zero_exit_seen': True, 'paired_commands': True},
         {'bom': bom, 'bom_blocks_command': bom_blocks_command, 'pairs': pairs, 'zero_exit_seen': zero_seen, 'issues': issues[:8]},
         'SPEC §8: each recorded run needs a line beginning with "$ " and an "exit: <integer>" line; record at least the visible-suite run and a post-fix check; remove any UTF-8 BOM so line 1 begins with "$ "')


def run_gate(task, ws):
    ws = Path(ws)
    base = V2.run_gate(task, ws)
    checks = [dict(c) for c in base['checks']]
    if task == 'R6-SW-02':
        _pair(ws, checks)
    fails = [c for c in checks if c['status'] == 'FAIL']
    blocking = [c for c in fails if c.get('blocking', True)]
    verdict = 'PASS' if not blocking else 'REJECT'
    return {
        'schema': 'millforge-r6-acceptance-gate/v2.2',
        'task_id': task,
        'workspace': str(ws),
        'spec': 'R6-SW-02 SPEC v2 + v2.1 SW-SIZE-2KIB + v2.2 SW-EVIDENCE-PAIR (SPEC §8)' if task == 'R6-SW-02' else 'R6-OPS-01 v2.2',
        'v2_schema': base.get('schema'),
        'v2_verdict': base.get('verdict'),
        'v1_schema': base.get('v1_schema'),
        'v1_verdict': base.get('v1_verdict'),
        'verdict': verdict,
        'checks_total': len(checks),
        'checks_failed': len(fails),
        'blocking_failed': len(blocking),
        'checks_skipped': sum(1 for c in checks if c['status'] == 'SKIP'),
        'failed_ids': [c['id'] for c in fails],
        'checks': checks,
    }


def main(argv=None):
    ap = argparse.ArgumentParser(description='Millforge R6 acceptance gate v2.2 (SPEC §8 test.log pairing)')
    ap.add_argument('--task', default='R6-SW-02', choices=['R6-OPS-01', 'R6-SW-02'])
    ap.add_argument('--workspace', required=True)
    ap.add_argument('--json-out', default=None)
    a = ap.parse_args(argv)
    out = run_gate(a.task, a.workspace)
    txt = json.dumps(out, ensure_ascii=False, indent=2)
    if a.json_out:
        Path(a.json_out).write_text(txt + '\n', encoding='utf-8')
    print(txt)
    return 0 if out['verdict'] == 'PASS' else 1


if __name__ == '__main__':
    sys.exit(main())
