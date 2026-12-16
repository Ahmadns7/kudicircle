# Metered Open Relay TURN — setup (free, no card)

KudiCircle voice/video calls are WebRTC. Without TURN, calls can fail
to connect on strict NAT / some mobile networks. The server now
supports Metered's free Open Relay TURN (20 GB/month free, ports
80/443, UDP+TCP+TLS) — it just needs Lee's free account keys on the
VM. Until then calls keep working STUN-only, exactly as before.

How it works: the Go server fetches
`https://<app>.metered.live/api/v1/turn/credentials?apiKey=<key>`
server-side, caches it for 10 minutes, validates it, and merges the
ICE servers into the signed-in-only `GET /api/calls/ice-config`.
The apiKey never reaches the browser and is never logged. If Metered
is unreachable, the endpoint falls back to STUN (+ static `TURN_*`
env if ever set).

## Lee's steps (about 5 minutes, phone or laptop)

1. Sign up free (no card): https://dashboard.metered.ca/signup
   Use your usual email and a password you save in your password
   manager. Verify the email if asked.
2. In the dashboard, open **TURN Server → Credentials** (new
   dashboard: **TURN Server & SFU → Credentials**). If it asks you to
   choose a plan first, pick the **free / Open Relay** option — do
   not add a card.
3. Click **Create Credential** (classic dashboard: **Add
   Credential**). All options are optional; create it as-is.
   Wait up to 2 minutes for it to propagate.
4. On that credential's row: **Get credential → Show API Key** and
   copy the key. This credential-scoped `apiKey` is the one we need.
   Do **not** use the account **Secret Key** from Developers.
5. Find your **app name** on the dashboard home page / **Developers**
   (it looks like `yourappname` in `yourappname.metered.live`).
6. Tell NaNa only the **app name** (not secret). Put the API key
   directly on the VM yourself — never paste it in chat:

   ```bash
   ssh -F ~/.ssh/config mercureal-aws
   umask 077
   cat > ~/mercureal-chat/turn.env <<'EOF'
   METERED_TURN_APP=yourappname
   METERED_TURN_API_KEY=paste-the-api-key-here
   EOF
   chmod 600 ~/mercureal-chat/turn.env
   ```

7. Say "turn.env is ready" and NaNa will wire the systemd
   `EnvironmentFile`, restart, and verify (steps below). Or do it
   yourself:

   ```bash
   sudo mkdir -p /etc/systemd/system/mercureal-chat.service.d
   printf '[Service]\nEnvironmentFile=-/home/ubuntu/mercureal-chat/turn.env\n' \
     | sudo tee /etc/systemd/system/mercureal-chat.service.d/turn.conf
   sudo systemctl daemon-reload
   sudo systemctl restart mercureal-chat
   ```

## Verify (no secrets printed)

```bash
python3 ~/mercureal-chat/deploy/turn-verify.py
```

It checks `turn.env` exists with mode 600, calls Metered with the
key (key never printed), and counts the returned STUN/TURN servers.
Then, signed in to KudiCircle, `GET /api/calls/ice-config` should
include `turn:global.relay.metered.ca` entries, and a two-phone call
on different networks (one on mobile data) is the real test.

## Notes

- Free allowance is 20 GB/month of relayed media. Direct
  peer-to-peer calls don't use it; only relayed calls count. Watch
  usage in the Metered dashboard; if it ever runs out, calls fall
  back to direct/STUN behaviour rather than billing you (no card on
  file = no surprise charges).
- Optional env: `METERED_TURN_REGION` (e.g. `eu`) to pin a region.
- Static alternative still supported: `TURN_URL` (comma-separated),
  `TURN_USERNAME`, `TURN_CREDENTIAL` in the same `turn.env`.
- Rotate/revoke anytime: delete the credential in the Metered
  dashboard, create a new one, update `turn.env`, restart.
