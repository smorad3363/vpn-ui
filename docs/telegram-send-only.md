# Share a Telegram backup / notification bot across panels

Each Telegram bot token can have only one active long-polling receiver. Multiple
panels may send messages using the same token. Keep the existing Telegram bot
enabled on each panel that sends reports, backups or login notifications.

On every panel that should **only send** messages, create a systemd service
drop-in (use the actual unit name if it was customized):

```bash
sudo systemctl edit stargate-ui
```

Add:

```ini
[Service]
Environment=VPNUI_TELEGRAM_SEND_ONLY=true
```

Then reload systemd and restart the panel during a maintenance window:

```bash
sudo systemctl daemon-reload
sudo systemctl restart stargate-ui
sudo journalctl -u stargate-ui --since '5 minutes ago' --no-pager
```

Expect the log message "Telegram bot started in send-only mode (polling disabled)".
Existing notification, report and backup preferences remain in effect. The panel
does not register or receive interactive Telegram bot commands in this mode.
If interactive commands are needed, leave exactly one panel in the default
receiving mode (unset the variable, or set it to false). If the bot is only
used for backup/notifications, all panels may use send-only mode.

This is a per-service runtime setting; it does not change the panel's HTTP API,
Telegram token, or database schema. Existing installs default to interactive
mode. Roll back the mode by removing the drop-in's environment assignment and
restarting the panel.
