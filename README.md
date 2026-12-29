# keenetic-adguard-sync

[![CI](https://github.com/Disaxy/keenetic-adguard-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/Disaxy/keenetic-adguard-sync/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Disaxy/keenetic-adguard-sync)](https://github.com/Disaxy/keenetic-adguard-sync/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/Disaxy/keenetic-adguard-sync)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go Report Card](https://goreportcard.com/badge/github.com/Disaxy/keenetic-adguard-sync)](https://goreportcard.com/report/github.com/Disaxy/keenetic-adguard-sync)

[Русский](README.ru.md)

Mirrors the devices registered on a [Keenetic](https://keenetic.com) router into
[AdGuard Home](https://github.com/AdguardTeam/AdGuardHome) persistent clients.

## Why
You already named your devices and set up parental control in Keenetic. AdGuard Home on the same
router knows none of that: its query log shows bare IP addresses, and per-client rules mean typing
every device in by hand and fixing the addresses whenever they change. This tool does it for you.
It is one static binary with no dependencies beyond the Go standard library, run by cron on the
router itself.

## How it works
```
Keenetic RCI                    keenetic-adguard-sync            AdGuard Home API
/rci/show/ip/hotspot  ─ devices ─▶   plan the difference   ─▶   /control/clients/add
/rci/schedule         ─ groups  ─▶   (state.json)          ─▶   /control/clients/update
```
It reads Keenetic through RCI, the router's HTTP interface, which the router itself can reach
without a password. No `ndmc` parsing is involved.

- Each registered, named device gets an AdGuard client with the same name and its current IP.
- A Keenetic **schedule** is how parental control groups devices. A schedule whose description is
  listed in `groups` (for example `Kids`) becomes **one** AdGuard client with that name, holding the
  IPs of all its devices. Rules such as `$client='Kids'` then cover the whole group.
- Offline devices keep their last known IP. A device never seen online is added once it appears.
- When a device moves into a group, its old client is kept and its only id becomes the MAC.

### What it changes and what it never touches
| | |
|---|---|
| Changes | `name` and `ids` of clients it manages; creates new clients with global settings |
| Never touches | upstreams, blocked services, safe search, parental control, tags and every other setting |
| Never does | delete a client, or take an IP from a client you maintain by hand (it logs a warning) |

To hand a manual client over to the tool, rename it to the device name from Keenetic: the next run
adopts it with all its settings.

### Limitation: clients are matched by IP only
AdGuard Home resolves an IP to a MAC only through the leases of **its own DHCP server**
(`internal/client/storage.go`, `findByIP` → `dhcp.MACByIP`, checked in v1.0.3); the system ARP
table is used only to name runtime clients. With Keenetic as the DHCP server a MAC id never
matches, so this tool writes IP addresses. Give devices a static DHCP reservation in Keenetic:
after an address change a client is wrong until the next run.

## Requirements
- A Keenetic router with KeeneticOS 4 or 5 (see [Tested on](#tested-on)).
- [Entware](https://help.keenetic.com/hc/en-us/articles/360021214160) with the `cron` package.
- AdGuard Home reachable from the router.

## Tested on
| | |
|---|---|
| Router | Keenetic Ultra (KN-1811), aarch64 |
| Firmware | KeeneticOS 5.2.1 (5.02.C.1.0-1) |
| Binary | `linux_arm64`, run through Entware |
| AdGuard Home | v1.0.3 on the router itself, not acting as the DHCP server |

The `mips`, `mipsle` and `armv7` binaries and KeeneticOS 4 have **not** been tested on hardware:
the binaries are only built. If you try one, please
[open an issue](https://github.com/Disaxy/keenetic-adguard-sync/issues) with the result.

## Install
All commands run on the router over SSH unless said otherwise.

**1. Download the binary.** `opkg print-architecture` tells which one you need:

| Entware architecture | Archive |
|---|---|
| `aarch64-*` | `linux_arm64` |
| `mipsel-*` | `linux_mipsle` |
| `mips-*` | `linux_mips` |
| `armv7*` | `linux_armv7` |

```sh
opkg install curl cron ca-bundle
cd /tmp
ARCH=linux_arm64
BASE=https://github.com/Disaxy/keenetic-adguard-sync/releases/latest/download
curl -fLO $BASE/keenetic-adguard-sync_$ARCH.tar.gz -fLO $BASE/checksums.txt
grep "_$ARCH.tar.gz" checksums.txt | sha256sum -c
mkdir -p kas && tar -xzf keenetic-adguard-sync_$ARCH.tar.gz -C kas
cp kas/keenetic-adguard-sync /opt/bin/
```

**2. Add a separate AdGuard Home user** so that your own password is not stored anywhere. Create a
bcrypt hash on your computer:

```sh
htpasswd -nB keenetic-sync   # asks for a password, prints keenetic-sync:<hash>
```

Then on the router stop AdGuard Home, back up its config, add the user and start it again. DNS is
down while it is stopped.

```sh
/opt/etc/init.d/S99adguardhome stop
cd /opt/etc/AdGuardHome && cp -p AdGuardHome.yaml AdGuardHome.yaml.bak
vi AdGuardHome.yaml
/opt/etc/init.d/S99adguardhome start
```

```yaml
users:
  - name: keenetic-sync
    password: <hash>
  # keep your existing users
```

**3. Configure.**

```sh
mkdir -p /opt/etc/keenetic-adguard-sync
cp /tmp/kas/deploy/config.example.json /opt/etc/keenetic-adguard-sync/config.json
chmod 600 /opt/etc/keenetic-adguard-sync/config.json
vi /opt/etc/keenetic-adguard-sync/config.json
```

**4. Look at the difference first** (writes nothing):

```sh
keenetic-adguard-sync --dry-run
```

**5. Run it, then schedule it** every five minutes:

```sh
keenetic-adguard-sync
cp /tmp/kas/deploy/cron.sh /opt/etc/cron.5mins/keenetic-adguard-sync
chmod 755 /opt/etc/cron.5mins/keenetic-adguard-sync
/opt/etc/init.d/S10cron start
```

To uninstall, remove the cron script, the binary, its directories under `/opt/etc` and
`/opt/var/lib`, and the AdGuard user. The clients stay.

## Configuration
`/opt/etc/keenetic-adguard-sync/config.json` (another path: `--config`):

```json
{
  "adguard_url": "http://192.168.1.1:3000",
  "username": "keenetic-sync",
  "password": "change-me",
  "groups": ["Kids"],
  "exclude_segments": []
}
```

| Key | Default | Meaning |
|-----|---------|---------|
| `adguard_url` | `http://127.0.0.1:3000` | AdGuard Home web address |
| `username`, `password` | | AdGuard Home user |
| `groups` | `[]` | schedule descriptions that become one client each; a missing schedule stops the run |
| `exclude_segments` | `[]` | segments (for example `Guest`) whose devices get no client of their own; group devices are still included |
| `rci_url` | `http://127.0.0.1:79/rci` | Keenetic RCI |
| `state_file` | `/opt/var/lib/keenetic-adguard-sync/state.json` | managed clients and ids, last known IPs |

## Dry run
`--dry-run` prints all warnings and changes and writes neither to AdGuard Home nor to the state file.

```
2026-01-01T10:00:00Z warning: 192.168.1.20 of "Laptop" (02:00:00:00:00:03) is held by manual client "desk": left there
2026-01-01T10:00:00Z add "Phone": 192.168.1.21
2026-01-01T10:00:00Z update "Kids": +192.168.1.32 -192.168.1.31 (kept: 192.168.1.30)
2026-01-01T10:00:00Z dry run: 2 changes, nothing written
```

## Logs
The cron script writes to `/opt/var/log/keenetic-adguard-sync.log` and keeps it short. Changes are
logged every time, warnings only when the set of warnings changes. Time is in UTC, because the
router has no time zone database.

## FAQ
**A phone shows up as a new device with a random MAC.** Android and iOS can use a random MAC per
network. For your home Wi-Fi switch the phone to its device MAC (or to a fixed random one). If the
MAC has already changed, register the new one in Keenetic under the same name and remove the old
registration: the AdGuard client carries over.

**A device is missing.** It has to be registered in Keenetic, have a name, have been online at
least once, be outside `exclude_segments`, and its IP must not belong to a manual client. The log
and `--dry-run` show the conflicts.

**Rules do not apply to a device.** Check the query log for the address it really uses. Private DNS
(DoT/DoH) on the device or a VPN bypasses AdGuard Home altogether.

**I renamed a Keenetic schedule.** Update `groups` to match, and your `$client` rules if the name is
used there. Until then the tool stops with an error rather than breaking the group apart.

## Contributing
Issues and pull requests are welcome. `make check` runs the format check, vet and tests;
`make build` builds the arm64 binary. CI also runs golangci-lint. Keep it small, keep it on the
standard library, and use made-up device data in tests (`192.168.1.x`, `02:00:00:…`).

## License
[MIT](LICENSE)
