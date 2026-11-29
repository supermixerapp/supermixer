# Supermixer

An on-premise management plane for self-hosted Supabase: organizations, projects, users and access control, in a
console that looks and works like supabase.com/dashboard. It connects to Supabase stacks you already run, and can
create new ones on the same server.

## Quick start

You need a Linux server (amd64 or arm64) used only for Supermixer, Docker Engine with Compose 2.24.4 or later, and a
DNS name pointing at the server. The full steps, with nginx, the certificate, the firewall and backups, are in
[DEPLOY.md](https://github.com/supermixerapp/supermixer/blob/main/DEPLOY.md).

```sh
# The install files come in the image
sudo mkdir -p /opt/supermixer && cd /opt/supermixer
id=$(sudo docker create supermixer/supermixer:latest)
sudo docker cp "$id":/usr/share/supermixer/. .
sudo docker rm "$id"

sudo cp env.example .env
sudoedit .env        # SUPERMIXER_VERSION and SUPERMIXER_DOMAIN

sudo docker compose up -d
sudo docker compose logs supermixer | grep 'one-time password'
```

Then put nginx in front (`supermixer.conf`), get a certificate, and sign in as `admin` with the one-time password.

## What's in the image

- The `supermixer` server, with the web app built in.
- The Docker install, in `/usr/share/supermixer`:
  - `compose.yml`: Supermixer, its own Postgres 17, and a one-time step that creates the secrets;
  - `env.example` and `config.toml`: the settings;
  - `supermixer.conf`: nginx in front of Supermixer, for HTTPS;
  - `certbot-hook.sh`: hands each renewed certificate to Supermixer and its stacks.

## How it runs

- **Web app:** port 8080, published on 127.0.0.1 only, for nginx in front.
- **Data:** `/var/lib/supermixer` on the server (secrets, certificate, stacks and backups).
- **Docker socket:** Supermixer creates and runs Supabase stacks with it. That's root-equivalent on the host, so use
  a server dedicated to Supermixer.
- **Stacks:** each one publishes three ports, from 8200–8299 (API), 54400–54499 (Postgres) and 64400–64499 (pooler),
  and accepts only encrypted connections once a certificate is set up.

## Tags

- `X.Y.Z`: a release, such as `0.1.1`.
- `X.Y`: the newest release in that line.
- `latest`: the newest release.

Every tag is built for `linux/amd64` and `linux/arm64` by GitHub Actions, with an SBOM and provenance attached.

## Links

- Source: [github.com/supermixerapp/supermixer](https://github.com/supermixerapp/supermixer)
- Install and upgrade guide: [DEPLOY.md](https://github.com/supermixerapp/supermixer/blob/main/DEPLOY.md)
- License: Apache 2.0
