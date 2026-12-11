## What and why

Fixes #

## Checks

- [ ] `mise run test` passes; for changes under `frontend/` also `mise run test:e2e`, for the journal or FOCUS also `mise run test:db`.
- [ ] `CHANGELOG.md` has an entry under `Unreleased`, or the change is invisible to users.

## Compatibility

See [docs/compatibility.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/compatibility.md).

- [ ] Backwards compatible: an existing installation keeps working after the upgrade without a change on its side.
- [ ] Forwards compatible: the previous release keeps working with the Secrets, ConfigMaps and journal rows this version writes, so a downgrade is safe.
- [ ] Journal migrations are only added, never edited; 001 and 002 are unchanged.
- [ ] `docs/compatibility.md` is updated, or no contract there changes (key Secret, revision, `/api/v1`, FOCUS view, migrations, Helm values).
- [ ] No key value, token or session cookie appears in logs, test output, fixtures or snapshots.
- [ ] A new dependency carries a licence that `hack/licenses.sh` allows.
