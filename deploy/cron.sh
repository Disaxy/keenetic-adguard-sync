#!/bin/sh
# Install as /opt/etc/cron.5mins/keenetic-adguard-sync (chmod 755).
LOG=/opt/var/log/keenetic-adguard-sync.log
/opt/bin/keenetic-adguard-sync >>"$LOG" 2>&1
# Keep the log small: the router flash is not for history.
if [ "$(wc -l <"$LOG")" -gt 1000 ]; then
	tail -n 500 "$LOG" >"$LOG.tmp" && mv "$LOG.tmp" "$LOG"
fi
