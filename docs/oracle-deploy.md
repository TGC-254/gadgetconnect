# Oracle VM Deployment

This repo can deploy to a small Oracle Cloud VM over SSH and run the Zoho to Attio sync every night with `systemd`.

## VM Requirements

- Oracle Linux or Ubuntu VM with outbound internet access.
- A sudo-capable SSH user, usually `opc` on Oracle Linux.
- Go matching `go.mod` and `gcc` installed. The app uses `github.com/mattn/go-sqlite3`, so CGO needs a compiler.
- Persistent disk space for `/var/lib/gadgetconnect/sync_state.db`.

## One-Time VM Setup

Create the runtime environment file on the VM:

```bash
sudo mkdir -p /etc/gadgetconnect
sudo nano /etc/gadgetconnect/gadgetconnect.env
```

Use this shape:

```bash
ATTIO_API_KEY=...
ZOHO_CLIENT_ID=...
ZOHO_CLIENT_SECRET=...
ZOHO_REFRESH_TOKEN=...
ZOHO_ORG_ID=...
LOW_STOCK_THRESHOLD=10
FORCE_FULL_SYNC=false
RUN_ONCE=true
STATE_DB_PATH=/var/lib/gadgetconnect/sync_state.db
```

If you already bootstrapped locally and want to avoid a large first Oracle run, copy `sync_state.db` to the VM:

```bash
scp sync_state.db opc@YOUR_ORACLE_HOST:/tmp/sync_state.db
ssh opc@YOUR_ORACLE_HOST 'sudo mkdir -p /var/lib/gadgetconnect && sudo mv /tmp/sync_state.db /var/lib/gadgetconnect/sync_state.db'
```

The deploy script will create the `gadgetconnect` system user and fix ownership when it runs.

## GitHub Secrets

Add these in `Settings -> Secrets and variables -> Actions`:

- `ORACLE_HOST`: VM public IP or DNS name.
- `ORACLE_USER`: SSH user, for example `opc`.
- `ORACLE_SSH_KEY`: private SSH key that can log in to the VM.
- `ORACLE_PORT`: optional, defaults to `22`.
- `ORACLE_APP_DIR`: optional, defaults to `/opt/gadgetconnect`.
- `ORACLE_KNOWN_HOSTS`: optional but recommended. Output from `ssh-keyscan -H YOUR_ORACLE_HOST`.

Do not add Zoho or Attio credentials to the repo. Keep them only in `/etc/gadgetconnect/gadgetconnect.env` on the VM.
For a public repository, keep GitHub write access restricted to trusted users because pushes to `main` can trigger deployment with these secrets.

## What Deployment Does

On every push to `main`, `.github/workflows/deploy-oracle.yml`:

1. Archives the repository without local env files, logs, or `sync_state.db`.
2. Uploads the archive to the Oracle VM.
3. Replaces `/opt/gadgetconnect`.
4. Builds `./cmd/sync` on the VM.
5. Installs/updates:
   - `gadgetconnect-sync.service`
   - `gadgetconnect-sync.timer`

The timer defaults to:

```text
23:37 UTC daily
```

That is `02:37` in Africa/Nairobi.

## Useful VM Commands

Check timer status:

```bash
systemctl list-timers gadgetconnect-sync.timer
```

Run immediately:

```bash
sudo systemctl start gadgetconnect-sync.service
```

View logs:

```bash
journalctl -u gadgetconnect-sync.service -n 100 --no-pager
sudo tail -n 100 /var/log/gadgetconnect/sync.log
```

Disable nightly runs:

```bash
sudo systemctl disable --now gadgetconnect-sync.timer
```
