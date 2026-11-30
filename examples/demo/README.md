# Grove demo host

The demo installs tarballs for the document, workbook, and agent SDKs in a separate build environment. A single Go process serves the compiled app, the Grove REST API, and both collaboration WebSockets. The headless agent runs as a short-lived Node process when a demo user requests a suggestion.

## Start locally

From the repository root, use Go 1.26 and Node.js 26 with npm.

```sh
bash examples/demo/build.sh
go run ./cmd/grove-demo
```

Open the loopback URL printed by the server. The default is `http://127.0.0.1:8080`. Use `-port 8081` if port 8080 is already in use.

The host trusts local persona selection and only listens on IPv4 loopback. Maya Chen and Jon Bell receive separate Grove tokens with editor access to the two seeded files. The agent credential is scoped to the seeded document and passed to the headless process over standard input.

## Try the workflow

1. Open **Field notes** as Maya Chen. Use **Open as Jon** in the sidebar to open the same document as Jon Bell in a separate tab. Presence avatars in the top bar show who is connected.
2. In either tab, add a comment. Both tabs should display it and show the other connected editor.
3. Click **Propose edit**. Grove Agent inspects the sample paragraph and proposes “weekly feedback loop” in place of “short feedback loop.” Click again before editing to replay the same proposal.
4. Click **Accept** in the suggestions panel. Both tabs should show the new wording at the same confirmed revision. Reload one tab, then use **Version history** to compare with an older revision.
5. Open **Launch budget**. Select B3, change the travel quantity from 3 to 4 in the formula bar, and press Enter. D3 should recalculate to 1400 and D5 to 3000. Reload to verify the saved value.

Stop and restart the Go host to reset the sample workspace. The default SQLite database lives in a temporary directory for the lifetime of the host. Browser reloads retain saved edits during that run.

## Run with PostgreSQL

Start a fresh PostgreSQL 18 database dedicated to the demo.

```sh
docker run --detach --rm --name grove-demo-postgres \
  --publish 127.0.0.1:55432:5432 \
  --env POSTGRES_USER=grove \
  --env POSTGRES_PASSWORD=grove_demo \
  --env POSTGRES_DB=grove_demo postgres:18
```

Wait for `docker exec grove-demo-postgres pg_isready -h 127.0.0.1 -U grove -d grove_demo` to report that the server accepts connections. Apply the migrations from the repository root and start the host.

```sh
(
  set -e
  for migration in migrations/*.sql; do
    docker exec -i grove-demo-postgres psql -X -v ON_ERROR_STOP=1 -U grove -d grove_demo < "$migration"
  done
  export GROVE_DEMO_POSTGRES_DSN='postgres://grove:grove_demo@127.0.0.1:55432/grove_demo?sslmode=disable'
  go run ./cmd/grove-demo
)
```

Each host launch seeds a new workspace. Existing demo rows in PostgreSQL stay in the database until you discard it. Stop your disposable container with `docker stop grove-demo-postgres` when finished.

[SDK documentation](../../README.md#sdk-documentation) · [Agent HTTP API](../../docs/architecture/AGENT_API.md) · [Collaboration](../../docs/architecture/COLLABORATION.md)
