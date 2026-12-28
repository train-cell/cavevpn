## What changes, and why

## How you checked it

Name the commands you ran and what they showed. Say which systems you tested on, and what you could not test.

## Checklist

- [ ] `python3 tools/task.py test` passes
- [ ] `python3 tools/task.py test-ui` passes, if the interface changed
- [ ] `python3 tools/secret_scan.py` passes
- [ ] New behaviour has a test that fails without the change
- [ ] User-visible changes are in `CHANGELOG.md`
- [ ] No protection claim without evidence, and no weaker default
