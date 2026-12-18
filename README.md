# Theterian

Theterian is a self-hosted Linux management platform for inventory, secure
agent enrollment, runbooks, configuration deployment, monitoring integrations,
and auditable task execution.

It is designed to run as a Docker deployment with a Go server and lightweight
agents. Agent traffic is protected with mutual TLS, while data can be stored in
PostgreSQL or SQLite.

> **Made in Germany.**

## Installation

Requirements:

- Docker Engine
- Docker Compose v2
- Ports `443`, `44322`, and `44323` available to the clients that need them

Use the two installation files from the same Theterian release. The release
bundle contains `.env.example` and `docker-compose.yml`. Copy them into an
empty installation directory, then create the active environment file:

```sh
cp .env.example .env
```

When installing from a source checkout instead, first run
`cp compose.yaml docker-compose.yml`.

Edit `.env`, set a strong database password, and replace the example network
addresses:

```dotenv
SERVER_ADDRESS=thetherian.example.org
BROWSER_ORIGIN=https://thetherian.example.org
POSTGRES_PASSWORD=<strong-unique-password>
```

Protect `.env` because it contains credentials:

```sh
chmod 600 .env
```

Start Theterian:

```sh
docker compose up -d
docker compose logs --tail=50 thetherian
```

After the server has started, create the one-time administrator setup token:

```sh
docker compose exec -T thetherian /usr/local/bin/auth-bootstrap
```

Open `https://thetherian.example.org/_auth/setup` and use the token to create the
administrator account. The initial web certificate is self-signed; verify it
before trusting it, or configure a reverse proxy with a managed certificate.

Only expose the documented ports to intended administrators and agents. Back up
the database, PKI, web certificate, and audit data before upgrades. For reverse
proxies, PostgreSQL, agent enrollment, certificate rotation, recovery, and
version-specific behavior, see the [operations guide](docs/OPERATIONS.md).

## Minimum system requirements

For a small installation and basic evaluation:

| Resource | Minimum |
| --- | ---: |
| CPU | 2 cores |
| RAM | 4 GB |
| Storage | 40 GB |

For approximately 100 managed VMs running 10 jobs per VM per week, start with:

| Resource | Planning baseline |
| --- | ---: |
| CPU | 4 cores |
| RAM | 8 GB |
| Storage | 100 GB SSD |

These values are planning estimates, not a measured performance guarantee.
Task output, retained audit logs, PostgreSQL data, backups, and generated PDF
reports all consume storage. For longer retention periods or jobs with large
output, increase disk capacity and monitor CPU, memory, database growth, and
free space. Keep backups on storage separate from the Docker host.

## Technologies

| Area | Technology |
| --- | --- |
| Backend and agents | Go |
| Web UI | Server-rendered HTML, CSS, and JavaScript |
| Data | PostgreSQL 18, SQLite |
| Persistence | SQL migrations, WAL-enabled SQLite |
| Packaging and deployment | Docker, Docker Compose, Alpine Linux |
| Agent security | HTTPS, mutual TLS, X.509 certificates |
| Runbooks and configuration | YAML |
| Browser tests | Playwright |
| CI and releases | GitHub Actions, GitHub Container Registry |

## Development

```sh
make test
make vet
make build
make e2e
```

The end-to-end suite expects a suitable local Theterian instance. See
[CONTRIBUTING.md](CONTRIBUTING.md) for the complete development workflow.

## Documentation

- [Operations, security, backup, and recovery](docs/OPERATIONS.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)
- [GNU Affero General Public License v3](LICENSE)

## License

Theterian is licensed under the GNU Affero General Public License v3.0. See
[LICENSE](LICENSE).
