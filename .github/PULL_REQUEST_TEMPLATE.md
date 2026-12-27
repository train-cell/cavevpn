## Summary
Describe what changed and which task/edge IDs are addressed.

## Verification Checklist
- [ ] `python3 tools/task.py test` passes
- [ ] `python3 tools/task.py test-ui` passes (if UI/atlas touched)
- [ ] `python3 tools/secret_scan.py` passes (0 secrets, 0 personal paths)
- [ ] `python3 tools/gen_sbom.py --check` passes (if dependencies changed)
- [ ] No weakening of CSP, kill switch, loopback-only admin, or WireGuard hook rejection
- [ ] Regression test added for any bug or security fix
