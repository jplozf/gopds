# gopds

A small, self-hosted **OPDS server for Calibre libraries**, written in Go.

gopds reads one or more Calibre libraries (`metadata.db`) and exposes them over HTTPS so that e-reader apps such as **Librera** (Android) can browse, search and download your books. It also provides a simple HTML page to browse the library from any web browser.

## Features

- OPDS 1.x catalog (Atom) with covers, authors and one download link per available format (EPUB, PDF, MOBI, …)
- Pagination (50 books per page) and search by title or author
- Newest books first in the OPDS feed
- Built-in web page with cover grid, search and pagination
- Multiple Calibre libraries and multiple users
- Token-based authentication (the token is part of the URL)
- HTTPS only, with a certificate obtained from Let's Encrypt using [lego](https://go-acme.github.io/lego/)
- Download events are logged with the user name

## Project layout

| File | Purpose |
|------|---------|
| `main.go` | Configuration loading, database connections, authentication middleware, routes |
| `opds.go` | OPDS feed (pagination, search) and OpenSearch description |
| `web.go` | HTML page, cover handler and per-format file download handler |

## Requirements

- Go 1.22 or newer (the server uses `http.Request.PathValue` and method-less path patterns)
- A C compiler (`gcc`), because the SQLite driver `github.com/mattn/go-sqlite3` uses cgo
- One or more Calibre libraries (folders containing `metadata.db`)
- A domain name, if you want a certificate trusted by Android (see below)

On Fedora:

```bash
sudo dnf install golang gcc
```

## Build

```bash
git clone https://github.com/jplozf/gopds gopds
cd gopds
go mod init gopds        # only if there is no go.mod yet
go mod tidy
go build -o gopds .
```

## Configuration

gopds keeps all of its files in a hidden directory in the home directory of the user running it:

```
~/.gopds/
├── config.json      # configuration (see below)
├── server.crt       # TLS certificate (or .lego/certificates/…)
├── server.key       # TLS private key
└── gopds.log        # application log
```

The directory is created on first start. Create `~/.gopds/config.json`:

```json
{
    "Title": "My Beautiful Library",
    "Port": ":8443",
    "CertFile": ".lego/certificates/opds.example.com.crt",
    "KeyFile": ".lego/certificates/opds.example.com.key",
    "LogFile": "gopds.log",
    "Libraries": {
        "Novels": "/home/youruser/Calibre/Novels",
        "Essays": "/home/youruser/Calibre/Essays"
    },
    "Users": {
        "alice": "5f1c0e9a7b3d4c2e8a6f0b1d9c7e3a52",
        "bob": "c3a9d71e0b5f48a2961e7d4c8b0f3a15"
    }
}
```

| Key | Description |
|-----|-------------|
| `Title` | Title that will be displayed as a description or tab title. |
| `Port` | Listening address. Keep the leading colon (`":8443"`). |
| `CertFile`, `KeyFile` | TLS certificate chain and private key, **relative to `~/.gopds`**. |
| `LogFile` | Log file name, relative to `~/.gopds`. All logs go to this file, not to the terminal. |
| `Libraries` | Map of *library name* → *absolute path of the Calibre library folder*. The name is used in URLs, so prefer simple names without spaces. |
| `Users` | Map of *user name* → *secret token*. At least one user is required. |

**About tokens.** A token is part of every URL, so use long, random, URL-safe strings (hexadecimal is a good choice):

```bash
openssl rand -hex 16
```

Anyone who knows a token can read your library, so do not share URLs publicly.

The configuration is read **only at startup**. After any change, restart the server (`sudo systemctl restart gopds` if you use the service below).

## Certificates with lego

Android applications generally refuse self-signed certificates, so the most reliable option is a real certificate from Let's Encrypt. The DNS-01 challenge works even if your server is **not reachable from the Internet**, which is ideal for a home server used on the local network only.

The example below uses [lego](https://go-acme.github.io/lego/) (v5) with the **OVH** DNS provider and the domain `opds.example.com`. Other providers work the same way; only the `--dns` value and the environment variables change (see `lego dnshelp`).

### 1. Create OVH API credentials

1. Open <https://eu.api.ovh.com/createToken/> and log in.
2. Give the application a name and a validity of **Unlimited**.
3. Grant these rights:
   ```
   GET    /domain/zone/*
   PUT    /domain/zone/*
   POST   /domain/zone/*
   DELETE /domain/zone/*
   ```
4. Note the **Application Key**, **Application Secret** and **Consumer Key**.

Store them in a private file:

```bash
cat > ~/.gopds/ovh.env <<'EOF'
OVH_ENDPOINT=ovh-eu
OVH_APPLICATION_KEY=xxxxxxxx
OVH_APPLICATION_SECRET=xxxxxxxx
OVH_CONSUMER_KEY=xxxxxxxx
EOF
chmod 600 ~/.gopds/ovh.env
```

### 2. Create the certificate

lego stores its data in a `.lego` directory inside the current directory, so run it from `~/.gopds`. Create a helper script `~/.gopds/generate-cert.sh`:

```bash
#!/bin/sh
cd "$(dirname "$0")" || exit 1
set -a; . ./ovh.env; set +a
lego run --accept-tos --dns ovh -d opds.example.com
```

```bash
chmod +x ~/.gopds/generate-cert.sh
~/.gopds/generate-cert.sh
```

With lego v5, `lego run` obtains a certificate **or renews it when it is close to expiry**, so the same script can be used for the first issue and for renewals. The files are written to:

```
~/.gopds/.lego/certificates/opds.example.com.crt   # full chain
~/.gopds/.lego/certificates/opds.example.com.key
```

These are the paths used in the `config.json` example above. Back up `~/.gopds/.lego/accounts` and restrict access to the directory:

```bash
chmod 700 ~/.gopds/.lego
```

### 3. Point the domain to your server

Create an `A` record in your DNS zone that points to the **local IP address** of the server:

```
opds   IN  A   192.168.1.XX
```

A private IP address is fine. If your phone cannot resolve the name, your router may be applying "DNS rebinding protection": whitelist the domain in the router, or add a local DNS entry.

### 4. Schedule the renewal

Let's Encrypt certificates are short-lived, and Go loads the certificate only at startup, so the server must be restarted after a renewal. Add this to the **root** crontab (`sudo crontab -e`):

```cron
0 4 * * 1 runuser -u youruser -- sh -c 'cd /home/youruser/.gopds && ./generate-cert.sh' && systemctl restart gopds
```

`0 4 * * 1` means **every Monday at 04:00**. Running the script weekly is harmless: lego only requests a new certificate when the current one is close to expiry. The server is restarted every Monday, which takes a second or two.

## Run gopds as a systemd service

gopds reads `~/.gopds` of the user it runs as, so the service must run under your own account, not root.

### 1. Install the binary

```bash
sudo install -m 755 gopds /usr/local/bin/gopds
sudo restorecon -v /usr/local/bin/gopds
```

Installing into `/usr/local/bin` instead of your home directory avoids SELinux refusing to execute the binary on Fedora (`status=203/EXEC`).

### 2. Create the unit

`/etc/systemd/system/gopds.service`:

```ini
[Unit]
Description=gopds - Calibre OPDS server
After=network-online.target
Wants=network-online.target

[Service]
User=youruser
Group=youruser
ExecStart=/usr/local/bin/gopds
Restart=on-failure
RestartSec=5
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

### 3. Enable and start it

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now gopds
systemctl status gopds
```

Useful commands:

```bash
sudo systemctl restart gopds    # after a new build or a configuration change
journalctl -u gopds -f          # startup errors
tail -f ~/.gopds/gopds.log      # application log
```

After rebuilding, run `go build`, reinstall the binary with `sudo install …`, then restart the service.

## Firewall (Fedora / firewalld)

Open the port used by gopds (here `8443`):

```bash
sudo firewall-cmd --permanent --add-port=8443/tcp
sudo firewall-cmd --reload
```

To allow only your local network:

```bash
sudo firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="192.168.1.0/24" port port="8443" protocol="tcp" accept'
sudo firewall-cmd --reload
```

## Using gopds

### From Librera (Android)

1. In Librera, open the network / OPDS catalogs section and add a new catalog.
2. Enter the URL of the library, **including your token**:
   ```
   https://opds.example.com:8443/YOUR_TOKEN/opds/Novels
   ```
3. Browse the list (newest books first). Scroll down and use **next** to load more books.
4. Use the search function to look for a title or an author.
5. Tap a book to download it in one of its available formats.

Notes:

- From page 2 on, the feed starts with an entry **"⬅ Page précédente"** that goes back one page, because Librera does not display the standard `previous` link.
- If search does not show up after an update, remove and re-add the catalog so that Librera reloads the links.

### From a web browser

```
https://opds.example.com:8443/YOUR_TOKEN/web/Novels
```

The page shows a grid of covers with title, author and one download button per format, plus a search box and pagination (24 books per page, sorted alphabetically).

### URL reference

| URL | Description |
|-----|-------------|
| `/{token}/opds/{library}` | OPDS catalog. Query parameters: `page` (page number) and `q` (search terms) |
| `/{token}/opds/{library}/opensearch` | OpenSearch description document |
| `/{token}/web/{library}` | HTML page. Query parameters: `page` and `q` |
| `/{token}/cover/{library}/{id}` | Cover image of a book |
| `/{token}/file/{library}/{id}/{format}` | Book file in the given format (e.g. `EPUB`) |

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| `http: TLS handshake error … tls: unknown certificate` in `gopds.log` | The client does not trust the certificate. Use a Let's Encrypt certificate as described above. |
| `404` or "Unauthorized" | Missing or wrong token in the URL, or unknown library name. |
| The phone cannot resolve `opds.example.com` | DNS rebinding protection on the router, or the `A` record is missing. |
| Nothing is reachable from the phone | Check the firewall, and that `ss -tlnp \| grep 8443` shows gopds listening on `*:8443`. |
| `status=203/EXEC` in `systemctl status gopds` | SELinux blocking the binary. Install it in `/usr/local/bin` and run `restorecon`. |
| Changes in `config.json` are ignored | The configuration is only read at startup: restart the service. |

Changes made in Calibre itself (new books, metadata, covers) are visible immediately, without restarting gopds, because every request queries `metadata.db` directly.

## Security notes

- Tokens are part of the URL. Keep them secret, and use HTTPS only (gopds only serves HTTPS).
- Prefer exposing gopds on your local network only, and restrict the firewall rule to your subnet.
- Keep `~/.gopds/ovh.env`, the private key and `~/.gopds/.lego` readable only by the service user.
- gopds only reads the Calibre libraries; it never modifies them.

