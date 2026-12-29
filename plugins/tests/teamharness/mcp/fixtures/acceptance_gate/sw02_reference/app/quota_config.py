#!/usr/bin/env python3
"""Quota config compiler — policy version 1.3.

Self-contained implementation of ``docs/SPEC.md`` (normative specification,
result schema ``quota-compile/v1``). Python 3.9+ standard library only.

Exposes:
  - ``compile_config(text: str) -> dict``
  - ``main(argv=None) -> int``

Runnable as:  ``python3 app/quota_config.py --config <path>``

Unit conversion and rounding use ``decimal.Decimal`` with half-up rounding;
binary floating point is never used for size or multiplier normalization.
"""

import json
import re
import sys
from decimal import Decimal, ROUND_HALF_UP

RESULT_SCHEMA_VERSION = "quota-compile/v1"

TENANT_NAME_RE = re.compile(r"^[a-z0-9][a-z0-9_-]*$")
DIGITS_ONLY_RE = re.compile(r"^\d+$")
DECIMAL_NUMBER_RE = re.compile(r"^\d+(\.\d+)?$")
SIZED_VALUE_RE = re.compile(r"^(\d+(?:\.\d+)?)\s*([A-Za-z]*)$")

ALLOWED_KEYS = frozenset(
    ("storage_limit", "retention_days", "archive_after", "burst_multiplier")
)
REQUIRED_DEFAULT_KEYS = ("storage_limit", "retention_days", "burst_multiplier")

STORAGE_UNIT_FACTORS = {
    "B": 1,
    "KB": 1000,
    "KIB": 1024,
    "MB": 1000 ** 2,
    "MIB": 1024 ** 2,
    "GB": 1000 ** 3,
    "GIB": 1024 ** 3,
}
STORAGE_MIN_BYTES = 1
STORAGE_MAX_BYTES = 10 * 1024 ** 4  # 10 TiB = 10,995,116,277,760

RETENTION_MIN_DAYS = 1
RETENTION_MAX_DAYS = 3650

ARCHIVE_UNIT_SECONDS = {"S": 1, "M": 60, "H": 3600, "D": 86400}
ARCHIVE_MAX_SECONDS = 365 * 24 * 3600  # 31,536,000 seconds (365 days)

BURST_MIN = Decimal("0.5")
BURST_MAX = Decimal("10.0")


def _parse_storage_limit(value):
    """Parse a storage_limit value.

    Returns ``(bytes:int, None)`` on success or ``(None, error_code)``.
    Syntax errors are reported before unit errors, which are reported before
    range errors (first-error-wins per SPEC section 3).
    """
    match = SIZED_VALUE_RE.match(value)
    if not match:
        return None, "E_BAD_NUMBER"
    number_text, unit_text = match.group(1), match.group(2)
    unit = "B" if unit_text == "" else unit_text.upper()
    if unit not in STORAGE_UNIT_FACTORS:
        return None, "E_BAD_UNIT"
    quantity = Decimal(number_text) * Decimal(STORAGE_UNIT_FACTORS[unit])
    bytes_int = int(quantity.to_integral_value(rounding=ROUND_HALF_UP))
    if not (STORAGE_MIN_BYTES <= bytes_int <= STORAGE_MAX_BYTES):
        return None, "E_STORAGE_RANGE"
    return bytes_int, None


def _parse_retention_days(value):
    """Parse a retention_days value (digits only, 1..3650 inclusive)."""
    if not DIGITS_ONLY_RE.match(value):
        return None, "E_BAD_INTEGER"
    days = int(value)
    if not (RETENTION_MIN_DAYS <= days <= RETENTION_MAX_DAYS):
        return None, "E_RETENTION_RANGE"
    return days, None


def _parse_archive_after(value):
    """Parse an archive_after value (integer + required unit s/m/h/d).

    A bare number is not seconds (SPEC section 3): it is E_BAD_UNIT.
    """
    match = SIZED_VALUE_RE.match(value)
    if not match:
        return None, "E_BAD_NUMBER"
    number_text, unit_text = match.group(1), match.group(2)
    if unit_text == "":
        return None, "E_BAD_UNIT"
    unit = unit_text.upper()
    if unit not in ARCHIVE_UNIT_SECONDS:
        return None, "E_BAD_UNIT"
    if not DIGITS_ONLY_RE.match(number_text):
        return None, "E_BAD_INTEGER"
    seconds = int(number_text) * ARCHIVE_UNIT_SECONDS[unit]
    if not (0 <= seconds <= ARCHIVE_MAX_SECONDS):
        return None, "E_ARCHIVE_RANGE"
    return seconds, None


def _parse_burst_multiplier(value):
    """Parse a burst_multiplier value (non-negative decimal, 0.5..10.0 inclusive).

    0 is not valid and must not disable quota enforcement (SPEC section 3).
    Output is rounded half-up to 2 decimal places.
    """
    if not DECIMAL_NUMBER_RE.match(value):
        return None, "E_BAD_NUMBER"
    raw = Decimal(value)
    if not (BURST_MIN <= raw <= BURST_MAX):
        return None, "E_BURST_RANGE"
    normalized = raw.quantize(Decimal("0.01"), rounding=ROUND_HALF_UP)
    return float(normalized), None


_VALUE_PARSERS = {
    "storage_limit": _parse_storage_limit,
    "retention_days": _parse_retention_days,
    "archive_after": _parse_archive_after,
    "burst_multiplier": _parse_burst_multiplier,
}


def compile_config(text):
    """Compile quota configuration text per SPEC policy 1.3.

    Returns ``{"schema_version", "ok", "tenants", "errors"}`` where errors is
    a list of ``{"line": int, "code": str}`` sorted by ``(line, code)`` and
    file-level errors use line 0. When ok is false, tenants is ``{}``.
    """
    if not isinstance(text, str):
        text = ""

    errors = []

    defaults_record = {"values": {}, "seen": set()}
    defaults_seen = False
    tenant_sections = {}  # normalized name -> {"values": {}, "seen": set()}

    # Current section context: "defaults", a tenant name, or None when no
    # valid section context exists (before the first valid header or after an
    # invalid/unknown/malformed header).
    current = None
    # True inside a repeated section header: key/value lines are ignored until
    # the next section header (SPEC section 2).
    suppressed = False

    def add_error(line, code):
        errors.append({"line": line, "code": code})

    for line_number, raw_line in enumerate(text.splitlines(), start=1):
        hash_position = raw_line.find("#")
        if hash_position != -1:
            raw_line = raw_line[:hash_position]
        line = raw_line.strip()
        if not line:
            continue

        if line.startswith("["):
            if not line.endswith("]"):
                # Malformed section header (for example missing "]").
                add_error(line_number, "E_MALFORMED_LINE")
                current = None
                suppressed = False
                continue
            header_name = line[1:-1].strip()
            header_ci = header_name.lower()
            if header_ci == "defaults":
                if defaults_seen:
                    add_error(line_number, "E_DUPLICATE_SECTION")
                    current = "defaults"
                    suppressed = True
                else:
                    defaults_seen = True
                    current = "defaults"
                    suppressed = False
            elif header_ci.startswith("tenant:"):
                tenant_name = header_ci.split(":", 1)[1].strip()
                if not TENANT_NAME_RE.match(tenant_name):
                    add_error(line_number, "E_BAD_TENANT_NAME")
                    current = None
                    suppressed = False
                elif tenant_name in tenant_sections:
                    add_error(line_number, "E_DUPLICATE_SECTION")
                    current = tenant_name
                    suppressed = True
                else:
                    tenant_sections[tenant_name] = {"values": {}, "seen": set()}
                    current = tenant_name
                    suppressed = False
            else:
                add_error(line_number, "E_UNKNOWN_SECTION")
                current = None
                suppressed = False
            continue

        # Key/value line.
        if suppressed:
            continue
        if current is None:
            add_error(line_number, "E_KEY_OUTSIDE_SECTION")
            continue
        if "=" not in line:
            add_error(line_number, "E_MALFORMED_LINE")
            continue

        raw_key, raw_value = line.split("=", 1)
        key = raw_key.strip().lower()
        value = raw_value.strip()

        if key not in ALLOWED_KEYS:
            add_error(line_number, "E_UNKNOWN_KEY")
            continue

        section = defaults_record if current == "defaults" else tenant_sections[current]
        if key in section["seen"]:
            add_error(line_number, "E_DUPLICATE_KEY")
            continue
        section["seen"].add(key)

        parsed, error_code = _VALUE_PARSERS[key](value)
        if error_code is not None:
            add_error(line_number, error_code)
        else:
            section["values"][key] = parsed

    if not defaults_seen:
        # Missing [defaults] subsumes the required-key errors (SPEC section 4).
        add_error(0, "E_MISSING_DEFAULTS")
    else:
        for key in REQUIRED_DEFAULT_KEYS:
            if key not in defaults_record["seen"]:
                add_error(0, "E_MISSING_DEFAULT_KEY")

    if errors:
        errors.sort(key=lambda entry: (entry["line"], entry["code"]))
        return {
            "schema_version": RESULT_SCHEMA_VERSION,
            "ok": False,
            "tenants": {},
            "errors": errors,
        }

    tenants = {}
    default_values = defaults_record["values"]
    for name, record in tenant_sections.items():
        values = record["values"]
        tenants[name] = {
            "storage_limit_bytes": values.get("storage_limit", default_values["storage_limit"]),
            "retention_days": values.get("retention_days", default_values["retention_days"]),
            "archive_after_seconds": values.get(
                "archive_after", default_values.get("archive_after", 0)
            ),
            "burst_multiplier": values.get("burst_multiplier", default_values["burst_multiplier"]),
        }
    return {
        "schema_version": RESULT_SCHEMA_VERSION,
        "ok": True,
        "tenants": tenants,
        "errors": [],
    }


def main(argv=None):
    """CLI entry point per SPEC section 6.

    Exit 0 when ok, exit 1 on validation errors, exit 2 for missing/unknown
    arguments or an unreadable config file.
    """
    args = list(sys.argv[1:] if argv is None else argv)
    if len(args) != 2 or args[0] != "--config":
        print("usage: quota_config --config <path>", file=sys.stderr)
        return 2
    config_path = args[1]
    try:
        with open(config_path, "r", encoding="utf-8") as handle:
            text = handle.read()
    except (OSError, UnicodeDecodeError) as exc:
        print(
            "quota_config: cannot read config file %r: %s" % (config_path, exc),
            file=sys.stderr,
        )
        return 2
    result = compile_config(text)
    print(json.dumps(result))
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
