# keenetic-adguard-sync

Static Go binary that runs on a Keenetic router (Entware, aarch64) from cron and mirrors
registered devices into AdGuard Home persistent clients.

## Rules
- Standard library only. Keep it small and readable.
- On existing AdGuard clients change only `name` and `ids`; send every other field back as received.
- Never delete a client, never take an id from a client the synchronizer does not manage.
- Never enable AdGuard parental control or safe search.
- No real device names, MACs, addresses or credentials in the repository: it will be public.
- Keep `README.md` and `README.ru.md` in step.
- Public repository: github.com/Disaxy/keenetic-adguard-sync. Releases are built by GoReleaser from `v*` tags.

## Layout
- `sync.go`: pure planning logic (`plan`), covered by `sync_test.go`.
- `main.go`: config, RCI and AdGuard HTTP calls, state file, output.
- `deploy/`: cron script and example config.

## Commands
- `make check`: gofmt, vet, tests (at most 4 parallel workers).
- `make build`: static arm64 binary in `dist/`.
