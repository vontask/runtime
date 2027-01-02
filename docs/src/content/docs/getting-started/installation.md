---
title: Install the server
description: Build Runtime from source and run the server with PostgreSQL behind a reverse proxy with TLS.
status: experimental
sidebar:
    order: 2
---

This page installs the Runtime server on a Linux machine with Docker Compose. Compose runs three containers:
PostgreSQL, the server, and Caddy as a reverse proxy that obtains a certificate. At the end you can sign in to the
dashboard, and the machine is ready for its first agent.

Only alpha releases have been published so far. This page builds the images from source instead, so that you can run the
current state of the project.

## Requirements

- A Linux machine with [Docker Engine](https://docs.docker.com/engine/install/) and its Compose plugin. The machine
  needs internet access to build the images.
- Git, OpenSSL, and `curl`.
- A domain name that points to the machine, and ports 80 and 443 reachable from the internet, so that Caddy can obtain a
  certificate. The examples use `runtime.example.com`. If you only want to try Runtime on one machine, see
  [Without a domain](#without-a-domain).

Run the commands as root, for example in a shell from `sudo --login`. Whoever controls Docker controls the machine in any
case.

## 1. Build the images and the client

Clone the repository, and name the version after the commit. You will need the name again to upgrade.

```sh
git clone https://github.com/vontask/runtime.git /usr/local/src/runtime
cd /usr/local/src/runtime
VERSION="0.0.0-$(git rev-parse --short=12 HEAD)"
```

Build the server, which includes the dashboard, and the agent:

```sh
docker build --file deploy/server.Dockerfile \
  --build-arg VERSION="$VERSION" --build-arg COMMIT="$(git rev-parse HEAD)" \
  --tag "ghcr.io/vontask/runtime-server:$VERSION" .
docker build --file deploy/agent.Dockerfile \
  --build-arg VERSION="$VERSION" --build-arg COMMIT="$(git rev-parse HEAD)" \
  --tag "ghcr.io/vontask/runtime-agent:$VERSION" .
```

The images do not contain the command-line client. Build it as a single file, which you can also copy to other Linux
machines with the same processor architecture:

```sh
docker run --rm --volume "$PWD:/source" --workdir /source --env CGO_ENABLED=0 \
  golang:1.27 go build -o bin/runtime ./cmd/runtime
install -m 0755 bin/runtime /usr/local/bin/runtime
```

`runtime version` now prints the version of the client, and that it knows no server yet.

## 2. Prepare the settings

Keep the installation in a directory of its own, apart from the source:

```sh
install -d -m 0700 /opt/runtime
cp deploy/compose.yaml /opt/runtime/
cd /opt/runtime
```

Create the master key. The server encrypts every secret with it, and nothing can recover the secrets without it.

```sh
openssl rand -base64 32 > master.key
chmod 0444 master.key
```

The file is readable by every user because the server in its container is not root. The directory above it admits only
root, so no other account on the machine can reach it.

Compose reads the remaining settings from a file named `.env`:

```sh
cat > .env <<EOF
RUNTIME_VERSION=$VERSION
RUNTIME_PUBLIC_URL=https://runtime.example.com
RUNTIME_DATABASE_PASSWORD=$(openssl rand -hex 24)
RUNTIME_SETUP_TOKEN=$(openssl rand -hex 24)
RUNTIME_TRUSTED_PROXIES=172.30.250.10/32
EOF
chmod 0600 .env
```

| Setting | Meaning |
| --- | --- |
| `RUNTIME_VERSION` | The tag of the images to run |
| `RUNTIME_PUBLIC_URL` | The address people open. The server refuses changes from a browser page at any other address |
| `RUNTIME_DATABASE_PASSWORD` | The password that Compose gives to PostgreSQL and to the server. It becomes part of an address, so use only letters and digits |
| `RUNTIME_SETUP_TOKEN` | Proves that the first administrator is you, and not somebody who found the page first |
| `RUNTIME_TRUSTED_PROXIES` | The networks whose `X-Forwarded-For` header the server believes, here only the proxy added in the next step. A single address needs its `/32` |

Without the last setting everything appears to come from the proxy. The audit log would then name the proxy instead of
the caller, and all callers together would share one limit on failed sign-ins.

## 3. Add the reverse proxy

The server listens without TLS on the machine's loopback address. Passwords and secrets pass through it, so anything
beyond a trial on one machine needs a proxy with TLS in front.

Compose adds a file named `compose.override.yaml` to the original by itself, which keeps your additions separate from
later versions of `compose.yaml`. This one adds Caddy with a fixed address in the network, the one that you declared
trusted:

```sh
cat > compose.override.yaml <<'EOF'
services:
  proxy:
    image: caddy:2-alpine
    restart: unless-stopped
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - proxy:/data
    networks:
      default:
        ipv4_address: 172.30.250.10

networks:
  default:
    ipam:
      config:
        - subnet: 172.30.250.0/24

volumes:
  proxy:
EOF
cat > Caddyfile <<'EOF'
runtime.example.com {
    reverse_proxy server:8080
}
EOF
```

If `172.30.250.0/24` is already in use in your network, choose another private range here and in `.env`.

You can use a proxy that you already run instead. It has to pass long responses on as they arrive, because consoles and progress are streamed, and send
`X-Forwarded-For`. Set `RUNTIME_TRUSTED_PROXIES` to the address from which it reaches the server's container.

### Proxies with request limits

Some proxies and content delivery networks refuse large requests and give up on silent ones. Cloudflare, for example,
[limits the time it waits for a response](https://developers.cloudflare.com/fundamentals/reference/connection-limits/)
to about two minutes, and limits the size of a request according to your plan, 100 MB on the smaller ones. Tell Runtime
the size, in bytes:

```properties
RUNTIME_TRANSFER_REQUEST_BYTES=100000000
```

Runtime then sends large files in parts that fit, and repeats parts that the proxy loses. A file that would need more
than 9,000 such parts is refused before it is sent. With this figure that is a file above about 835 GiB.

Some actions in the dashboard answer only when the work is done: deleting, copying, compressing, extracting, and
fetching files on a machine, and checking or accepting storage. A proxy cuts those that take longer than it waits, and
the work is cancelled. Do them through an address that reaches the server directly, and check the folder before you
repeat one. Downloading a folder as an archive works through the proxy.

If your machines can reach the server at a private address, set it, and the command for adding a machine uses it:

```properties
RUNTIME_AGENT_URL=https://runtime.internal.example.com
```

## 4. Start the server

```sh
docker compose up --detach
```

The server creates its tables on the first start and is ready after a few seconds. The following command waits for that
and then prints nothing:

```sh
until curl --fail --silent https://runtime.example.com/readyz; do sleep 1; done
```

If it does not end within a minute, `docker compose logs server` usually names the setting that is wrong. The server
stops at once when a setting is invalid, and Compose keeps starting it again.

## 5. Create the first administrator

Open the public address in a browser. A new installation shows a setup page that asks for the setup token, your name,
your email address, and a password of at least 12 characters. Print the token with:

```sh
grep RUNTIME_SETUP_TOKEN /opt/runtime/.env
```

The email address is only the name you sign in with. Runtime sends no email. Setup works once, so the token is worthless
afterwards.

You can do the same from a terminal. Tell the client about the server, and then answer its questions for the token and a
password:

```cli
runtime context add home --server https://runtime.example.com --no-token
```

```cli
runtime setup --name Ada --email ada@example.com
```

If you used the browser, sign the client in with `runtime login --email ada@example.com` instead.

## 6. Create a workspace

Everything you configure belongs to a [workspace](/docs/runtime/concepts/workspaces-and-environments), and applications
run in one of its environments. The dashboard asks for a workspace after the first sign-in. With the client:

```cli
runtime workspace create tidewater --name Tidewater
```

```cli
runtime environment create production
```

## Check the installation

`runtime version` prints the versions of the client and of the server when the client can reach it. `docker compose ps`
shows three containers that are up. The dashboard at your public address shows the workspace, still without machines or
applications.

Copy `master.key` to a place outside this machine now, such as a password manager. Every backup of the database is
useless without it. Then continue with [Add a machine](/docs/runtime/getting-started/add-a-machine).

## Without a domain

To try Runtime on one machine, leave out step 3, and use these two settings in `.env` without `RUNTIME_TRUSTED_PROXIES`:

```properties
RUNTIME_PUBLIC_URL=http://127.0.0.1:8080
RUNTIME_VERSION=0.0.0-0123456789ab
```

Replace the version with yours, and use `http://127.0.0.1:8080` wherever this page says `https://runtime.example.com`.
The address works only on the machine itself. From another computer, open a tunnel with
`ssh -L 8080:127.0.0.1:8080 user@machine` and use the same address there.

In a private network without a public name, Caddy can issue the certificate itself. Add the line `tls internal` to the
block in the `Caddyfile`, and copy the certificate of its authority out of the container after the first start:

```sh
docker compose cp proxy:/data/caddy/pki/authorities/local/root.crt runtime-ca.crt
```

Browsers have to trust that certificate. The client and agents do when the environment variable `SSL_CERT_FILE` names
it.

If you add the proxy to an installation that is already running, stop it first with `docker compose --profile agent
down`, because Compose cannot change the range of a network in use. The data is kept, and running applications are not
affected.

## Remove the installation

The following commands delete the server with its database, stored files, and settings. They cannot be undone, and the
secrets are lost with them. Applications that agents started keep running until you remove their containers.

```sh
cd /opt/runtime
docker compose --profile agent down --volumes
rm -r /opt/runtime
```
