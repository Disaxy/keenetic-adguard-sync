# keenetic-adguard-sync

[English](README.md)

Переносит зарегистрированные устройства роутера Keenetic в постоянные клиенты AdGuard Home. Один
статический бинарник, запускается по cron на самом роутере (KeeneticOS 4/5, Entware).

- Каждому зарегистрированному устройству с именем соответствует клиент AdGuard с тем же именем и IP.
- Расписание родительского контроля, описание которого указано в `groups` (например, `Kids`),
  становится одним клиентом с IP всех его устройств.
- У существующих клиентов меняются только `name` и `ids`. Клиенты не удаляются, IP у заведённых
  вручную не забирается (в лог пишется предупреждение).
- Клиенты определяются только по IP: AdGuard Home узнаёт MAC лишь через собственный DHCP-сервер.
  Закрепите за устройствами адреса в Keenetic.
- `--dry-run` показывает разницу и ничего не пишет. Лог — `/opt/var/log/keenetic-adguard-sync.log`,
  время в UTC.

## Проверено на
Keenetic Ultra (KN-1811), KeeneticOS 5.2.1 (5.02.C.1.0-1), aarch64, бинарник `linux_arm64`, Entware,
AdGuard Home v1.0.3 на самом роутере (не DHCP-сервер).

Сборки `mips`, `mipsle`, `armv7` собираются, но на железе не проверены, как и KeeneticOS 4. Отчёты
приветствуются: [создайте issue](https://github.com/Disaxy/keenetic-adguard-sync/issues).

## Установка
Бинарники — в [релизах](https://github.com/Disaxy/keenetic-adguard-sync/releases/latest).
Установка, настройки и FAQ — в [английском README](README.md#install).

Лицензия — [MIT](LICENSE).
