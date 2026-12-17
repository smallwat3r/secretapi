# SecretAPI

SecretAPI is a lightweight (image <10MB on [Docker Hub](https://hub.docker.com/r/smallwat3r/secretapi)), self-hostable API for securely sharing short-lived secrets such as passwords, tokens, or messages. Each secret is encrypted with a server-generated passcode and stored temporarily in Redis with a chosen expiry time (1 hour, 6 hours, 1 day, or 3 days).

A secret can only be read once with the correct passcode. After that, it is deleted automatically. If a wrong passcode is used too many times, the secret is permanently removed.

## How it works

When a secret is created:

1. A plaintext message is sent to the `/create` endpoint.
2. The server generates a passcode by combining three random words from a word list (e.g., `shore-outdoors-letter`).
3. A unique salt (16 bytes) is generated, and a 256-bit encryption key is derived from the passcode using the Argon2id key derivation function.
4. The message is encrypted using AES-256 in Galois/Counter Mode (GCM).
5. The salt, nonce, and ciphertext are combined and Base64-encoded for safe storage as a single string.
6. The encoded blob is stored in Redis under a unique UUID key, with an expiry time set according to user choice.
7. The secret's ID and the generated passcode are returned to the user.

When someone retrieves the secret through `POST /read/{id}`, the service:
- Fetches the encrypted blob.
- Extracts the salt and nonce.
- Recreates the encryption key using Argon2id from the passcode in the `X-Passcode` header.
- Decrypts the ciphertext using AES-GCM.

If the passcode matches, the decrypted secret is returned and deleted immediately from Redis. If the passcode is wrong three times, the secret is also deleted.

## Security Warning: Use HTTPS in Production

When a secret is created, the server returns the generated passcode in the response. To protect this passcode from being intercepted, it is **critical** that you use this API over an **HTTPS** connection in any production or real-world environment. Without HTTPS, both the initial message when creating the secret and the passcode required to read it can be intercepted.

Without HTTPS, the response containing the passcode will be sent in plaintext, allowing anyone on the network to see it and decrypt your secret.

Always terminate TLS/SSL and serve the API over HTTPS, for example, by using a reverse proxy like Nginx or Caddy.

## Running SecretAPI

### Prerequisites
- Docker and Docker Compose
- (Optional) Go 1.26 and Node 20 if building manually

### Quick start with Docker Compose
Clone the repository, create a `.env` with a Redis password and run:

    cp .env.example .env    # then set REDIS_PASSWORD, e.g. to: openssl rand -hex 32
    docker compose up --build

The service will be available at `http://localhost:8080`, on this machine only. The compose file is meant for local use: HTTPS enforcement is off unless `NO_HTTPS=0`, and Redis keeps secrets in memory only, so they are lost when it restarts.

### Manual build and run

    make build
    ./secretapi

Environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | HTTP server port |
| `REDIS_URL` | `redis://localhost:6379/0` | Redis connection URL |
| `REDIS_POOL_SIZE` | `10` | Redis connection pool size |
| `REDIS_MIN_IDLE` | `2` | Minimum idle Redis connections |
| `SHUTDOWN_TIMEOUT` | `5s` | Graceful shutdown timeout |
| `NO_HTTPS` | (unset) | Set to `1` to disable HTTPS enforcement (for development) |
| `CANONICAL_HOST` | (unset) | Canonical hostname for HTTPS redirects; prevents open redirect via a spoofed `Host` header. Example: `secretapi.example.com` |
| `TRUSTED_PROXY_CIDR` | (unset) | CIDR range of your trusted reverse proxy. Rate limiting only reads the client IP from proxy headers on connections from this range: `X-Real-IP` first, which the proxy must overwrite on every request, then the rightmost `X-Forwarded-For` entry outside the range. Example: `10.0.0.0/8` |
| `DEFAULT_THEME` | (unset) | UI theme preference. Set to `light` or `dark`. |
| `REDIS_PASSWORD` | (unset) | Redis password. Used by `docker-compose` to configure Redis and embedded in `REDIS_URL` (`redis://:password@host:port/db`). Not read directly by the Go binary. |

## Usage

You can interact with SecretAPI through the web interface, a command-line client, or the REST API.

### Web UI

- **Create a secret**: Navigate to the root URL to write a secret and generate a shareable link with an auto-generated passcode.
- **Read a secret**: Browse to the generated URL. You will be prompted to enter the passcode to view the message.

### CLI Usage

A command-line client (`secret-cli`) is provided for easy terminal-based interaction.

#### Installation

**1. Using Go**

This command will build and install the binary to your Go bin path (`$GOPATH/bin` or `$HOME/go/bin`).

```bash
go install github.com/smallwat3r/secretapi/cmd/secret-cli@latest
```

`@latest` installs the most recent release, use `@v1.2.3` to pin one. Run `secret-cli version` to see which version is installed.

**2. Build from Source**

If you have cloned the repository, you can build and install it using the `Makefile`:

```bash
make build-cli
sudo mv secret-cli /usr/local/bin/
```

#### Configuration

By default, the CLI uses `https://secret.smallwat3r.com` as the API server. You can specify a different server by setting the `SECRET_API_URL` environment variable. The CLI only talks to servers over HTTPS, plain `http://` is accepted for `localhost` alone, and it will not follow a redirect to another host.

Example:
```bash
export SECRET_API_URL="https://<my_domain>"
secret-cli create "a secret value"
```

#### Create a secret

    secret-cli create [secret|-] [expiry]

Example:
```bash
$ secret-cli create "This is top secret" 1h
Your secret is ready to share:
URL: http://localhost:8080/read/d47ef7c1-4a3b-412f-b6ab-5c25b2b68d33
Passcode: lemon-nemesis-onshore
Expires: Fri, 24 Oct 2025 16:00:00 UTC
```

Passing the secret as an argument stores it in your shell history. To avoid that, omit it (or pass `-`) and the CLI reads the secret from stdin instead:

```bash
secret-cli create - 1h < my_secret.txt
# or type it in, then press Ctrl-D
secret-cli create
```

#### Read a secret

    secret-cli read <url> [passcode]

Example:
```bash
$ secret-cli read http://localhost:8080/read/d47ef7c1-4a3b-412f-b6ab-5c25b2b68d33 lemon-nemesis-onshore
This is top secret
```

Omit the passcode to be prompted for it, which keeps it out of your shell history and off the screen.

### API Usage

#### Create a secret

- **Endpoint**: `POST /create`
- **Body**: `{"secret": "...", "expiry": "1h"}`

Example response:
```json
{
    "id": "d47ef7c1-4a3b-412f-b6ab-5c25b2b68d33",
    "passcode": "lemon-nemesis-onshore",
    "expires_at": "2025-10-24T16:00:00Z",
    "read_url": "http://localhost:8080/read/d47ef7c1-4a3b-412f-b6ab-5c25b2b68d33"
}
```

#### Read a secret

- **Endpoint**: `POST /read/{id}`
- **Header**: `X-Passcode: <passcode>`

Example response:
```json
{"secret": "This is top secret"}
```


## Hosting SecretAPI

You can host SecretAPI on any server or container platform that supports Docker. Images on Docker Hub are tagged per release (`1.2.3`, `1.2`) as well as `latest`, pin a release in production. The server logs its version at startup.  
For production deployments:
1. Use HTTPS through a reverse proxy like Nginx or Caddy.  
2. Protect access to Redis with a password or private network.  
3. Set `TRUSTED_PROXY_CIDR` to your proxy's range, or every client shares the proxy's IP and its rate limit. Make sure the proxy overwrites `X-Real-IP` with the address it sees, as a client could otherwise send its own and dodge the limit. Nginx does this with `proxy_set_header X-Real-IP $remote_addr;`. Caddy passes the client's header through unless you add `header_up X-Real-IP {remote_host}` to `reverse_proxy`.  
4. Consider turning off Redis persistence (`--save "" --appendonly no`). Secrets are short-lived and stored encrypted, but snapshots put the ciphertexts on disk and in backups, where the passcode can be brute-forced offline at leisure. The trade-off is that pending secrets are lost when Redis restarts.  
5. Size memory for key derivation: each one needs 64 MiB, and at most `GOMAXPROCS` run at once, which defaults to the container's CPU limit. Allow that many times 64 MiB on top of the server's own needs, or lower `GOMAXPROCS`.  

## Security notes

- Encryption: AES-256-GCM.  
- Key derivation: [Argon2id](https://pkg.go.dev/golang.org/x/crypto/argon2#hdr-Argon2id).  
- Ephemerality: Secrets expire automatically and are deleted after reading or too many read attempts.  
- Passcode: A memorable passcode is generated on the server for each secret by combining three random words (e.g., `word1-word2-word3`). With a word list of 7,775 words, this results in over 470 billion possible passcodes (7,775³, about 39 bits). Guessing through the API is hopeless, as a secret is deleted after 3 wrong attempts, even when they are sent in parallel. Someone holding a copy of the Redis data could try passcodes offline instead, at the cost of one Argon2id derivation each, so keep Redis private and its data off disk (see [Hosting SecretAPI](#hosting-secretapi)).
- Stateless: The API stores no passcodes, only encrypted data in Redis.

The encryption protects secrets at rest: Redis, its snapshots and its backups only ever hold ciphertext. It does not hide secrets from the server itself, which receives the plaintext, generates the passcode and returns both the link and the passcode to the creator. Anyone who controls the server, or compromises it, can read secrets as they are created, so only use an instance whose operator you trust.

## Releasing

1. Tag the release on `main` and push the tag, `go install ...@latest` picks it up from then on:

        git tag v1.2.3 && git push origin v1.2.3

2. Publish the image from a clean checkout of that tag. This pushes `1.2.3`, `1.2` and `latest`, and refuses to run anywhere else:

        make docker-release

## License

SecretAPI is open source under the MIT License.
