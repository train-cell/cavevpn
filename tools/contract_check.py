#!/usr/bin/env python3
"""Contract checks for packages/contracts/v1 (P01-03, P01-06, E01-01).

Verifies:
1. Every schema has a matching fixture and validates cleanly.
2. Every BE-03 command (all 49) appears in commands.json AND has an executable
   envelope fixture in fixtures/commands-all.json that passes envelope validation.
3. Unknown major schemaVersion (e.g. 2) is rejected (E01-01).
4. Generated TypeScript types (packages/contracts/ts/types.d.ts) match current
   schemas without drift.
Exit 0 when healthy.
"""
import json
import os
import re
import shutil
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
V1 = Path(os.environ.get("CAVEVPN_V1", ROOT / "packages" / "contracts" / "v1"))

BE03_COMMANDS = [
    "core.snapshot", "capabilities.get", "operations.get",
    "profiles.list", "exits.list", "favorites.set", "preferences.patch",
    "profiles.save", "profiles.clone", "profiles.remove",
    "filters.list", "filters.setCategory", "filters.update", "resolver.setUpstream",
    "exceptions.list", "exceptions.add", "exceptions.remove",
    "gateway.inspect", "gateway.enroll", "gateway.confirm", "gateway.leave",
    "gatewayAdmin.open", "gatewayAdmin.close", "gatewayAdmin.request",
    "updates.check", "updates.verify", "updates.install",
    "exits.inspect", "exits.save", "exits.remove",
    "connection.connect", "connection.switch", "connection.cancel",
    "connection.disconnect", "connection.pause", "connection.resume",
    "policy.preview", "policy.apply", "policy.confirm", "policy.rollback",
    "health.run", "dns.explain", "metrics.summary", "history.clear",
    "diagnostics.preview", "diagnostics.save",
    "recovery.inspect", "recovery.restore", "service.status",
]


SCHEMAS = {}


def validate(inst, sch, path="$"):
    errs = []
    if "$ref" in sch:
        return validate(inst, SCHEMAS[sch["$ref"].replace(".schema.json", "")], path)
    if "anyOf" in sch:
        tries = [validate(inst, x, path) for x in sch["anyOf"]]
        return [] if any(not t for t in tries) else min(tries, key=len)
    t = sch.get("type")
    if t:
        types = t if isinstance(t, list) else [t]
        ok = False
        for tt in types:
            if tt == "object" and isinstance(inst, dict):
                ok = True
            elif tt == "array" and isinstance(inst, list):
                ok = True
            elif tt == "string" and isinstance(inst, str):
                ok = True
            elif tt == "integer" and isinstance(inst, int) and not isinstance(inst, bool):
                ok = True
            elif tt == "number" and isinstance(inst, (int, float)) and not isinstance(inst, bool):
                ok = True
            elif tt == "boolean" and isinstance(inst, bool):
                ok = True
            elif tt == "null" and inst is None:
                ok = True
            if ok:
                break
        if not ok:
            return [f"{path}: expected {t}, got {type(inst).__name__}"]
    if "const" in sch and inst != sch["const"]:
        errs.append(f"{path}: const {sch['const']!r}, got {inst!r}")
    if "enum" in sch and inst not in sch["enum"]:
        errs.append(f"{path}: {inst!r} not in enum")
    if isinstance(inst, str):
        if "minLength" in sch and len(inst) < sch["minLength"]:
            errs.append(f"{path}: too short")
        if "pattern" in sch and not re.search(sch["pattern"], inst):
            errs.append(f"{path}: pattern mismatch ({inst!r})")
    if isinstance(inst, (int, float)) and not isinstance(inst, bool):
        if "minimum" in sch and inst < sch["minimum"]:
            errs.append(f"{path}: below minimum")
    if isinstance(inst, dict):
        for r in sch.get("required", []):
            if r not in inst:
                errs.append(f"{path}: missing {r}")
        props = sch.get("properties", {})
        for k, v in inst.items():
            if k in props:
                errs += validate(v, props[k], f"{path}.{k}")
            elif sch.get("additionalProperties") is False:
                errs.append(f"{path}: extra key {k}")
    if isinstance(inst, list) and "items" in sch:
        for i, v in enumerate(inst):
            errs += validate(v, sch["items"], f"{path}[{i}]")
    return errs


def main():
    errs = []
    schemas = {p.stem.replace(".schema", ""): json.loads(p.read_text(encoding="utf-8"))
               for p in sorted(V1.glob("*.schema.json"))}

    SCHEMAS.clear()
    SCHEMAS.update(schemas)

    # 1. Every schema must have a valid fixture
    whole = []
    for name, sch in schemas.items():
        fx = V1 / "fixtures" / f"{name}.json"
        if not fx.exists():
            errs.append(f"schema {name}: missing fixture {fx.name}")
            continue
        inst = json.loads(fx.read_text(encoding="utf-8"))
        errs += [f"fixture {name}: {e}" for e in validate(inst, sch)]
        if name in ("envelope", "event"):
            whole.append((name, inst))

    # 2. All fixture files (except commands-all.json) must have a schema
    for fx in sorted((V1 / "fixtures").glob("*.json")):
        if fx.stem == "commands-all":
            continue
        if fx.stem not in schemas:
            errs.append(f"fixture {fx.stem}: no schema")

    # 3. All 49 BE-03 commands in commands.json and commands-all.json
    man = json.loads((V1 / "commands.json").read_text(encoding="utf-8"))
    cmds = {c["command"]: c for c in man["commands"]}
    for c in BE03_COMMANDS:
        if c not in cmds:
            errs.append(f"command {c}: missing from commands.json")
    # Every command and event carries a typed schema and a matching example.
    for c, meta in cmds.items():
        if meta["kind"] not in ("read", "mutate", "operation"):
            errs.append(f"command {c}: unknown kind {meta['kind']!r}")
        errs += validate(meta["example"]["request"], meta["request"], f"{c}.request")
        errs += validate(meta["example"]["response"], meta["response"], f"{c}.response")
    for e in man["events"]:
        errs += validate(e["example"], e["data"], f"event {e['event']}")
    # The two examples of a whole message also fit what they carry.
    events = {e["event"]: e["data"] for e in man["events"]}
    for name, inst in whole:
        sch, part = (cmds.get(inst["command"], {}).get("request"), "payload") if name == "envelope" else (events.get(inst["event"]), "data")
        if sch is None:
            errs.append(f"fixture {name}: unknown name")
        else:
            errs += validate(inst[part], sch, f"fixture {name}.{part}")

    cmd_fx_path = V1 / "fixtures" / "commands-all.json"
    if not cmd_fx_path.exists():
        errs.append("missing fixtures/commands-all.json")
    else:
        cmd_fixtures = json.loads(cmd_fx_path.read_text(encoding="utf-8"))
        seen_cmds = set()
        for i, env in enumerate(cmd_fixtures):
            errs += validate(env, schemas["envelope"], f"commands-all[{i}]")
            if env.get("command") in cmds:
                errs += validate(env["payload"], cmds[env["command"]]["request"], f"commands-all[{i}].payload")
            if isinstance(env, dict) and "command" in env:
                seen_cmds.add(env["command"])
        for c in BE03_COMMANDS:
            if c not in seen_cmds:
                errs.append(f"command {c}: missing from fixtures/commands-all.json")

    # 4. E01-01 negative check: schemaVersion 2 must fail validation
    bad_env = {
        "schemaVersion": 2,
        "requestId": "req-future",
        "command": "core.snapshot",
        "payload": {},
    }
    if not validate(bad_env, schemas["envelope"]):
        errs.append("E01-01: schemaVersion 2 was NOT rejected by envelope schema")

    # 5. TypeScript drift check (when running against default repo V1)
    if V1.resolve() == (ROOT / "packages" / "contracts" / "v1").resolve():
        sys.path.insert(0, str(ROOT / "tools"))
        import gen_types
        expected_ts = gen_types.render_ts(V1)
        actual_ts_path = ROOT / "packages" / "contracts" / "ts" / "types.d.ts"
        if not actual_ts_path.exists() or actual_ts_path.read_text(encoding="utf-8") != expected_ts:
            errs.append("schema drift: packages/contracts/ts/types.d.ts out of sync (run tools/gen_types.py)")
        if shutil.which("gofmt"):
            expected_go = gen_types.gofmt(gen_types.render_go(V1))
            if not gen_types.OUT_GO.exists() or gen_types.OUT_GO.read_text(encoding="utf-8") != expected_go:
                errs.append("schema drift: internal/contracts/types_gen.go out of sync (run tools/gen_types.py)")
        if shutil.which("rustfmt"):
            expected_rs = gen_types.rustfmt(gen_types.render_rs(V1))
            if not gen_types.OUT_RS.exists() or gen_types.OUT_RS.read_text(encoding="utf-8") != expected_rs:
                errs.append("schema drift: crates/contracts/src/types_gen.rs out of sync (run tools/gen_types.py)")

    if errs:
        print("CONTRACTS FAIL")
        for e in errs:
            print(" -", e)
        return 1
    print(f"contracts ok: {len(schemas)} schemas, {len(cmds)} commands, {len(cmd_fixtures)} command fixtures, E01-01 checked, 0 drift")
    return 0


if __name__ == "__main__":
    sys.exit(main())
