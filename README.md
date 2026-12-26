# Meshpost

![Docker Size](https://ghcr-badge.egpl.dev/studiodrave/meshpost/size?tag=stable&color=blue)
![Go Version](https://img.shields.io/github/go-mod/go-version/studiodrave/meshpost?color=00ADD8)
![Version](https://img.shields.io/github/v/release/studiodrave/meshpost?color=orange)
![License](https://img.shields.io/badge/license-GNU%20GPLv3-green)

Meshpost turns the routes you already declared for Traefik into DNS records and uptime monitors — no second set of labels. Add a container with a `Host(...)` rule (or a Kubernetes `Ingress`/`IngressRoute`) and Meshpost publishes the host on your NetBird network, on Cloudflare, or both, and can create an Uptime Kuma or Gatus check for it. With cleanup turned on, it also removes the DNS records it created once the service is gone.

Formerly Traefik Mesh Companion (TMC); see [Upgrading to 2.1](#upgrading-to-21). Not related to Traefik Labs' Traefik Mesh.

## When to use Meshpost (and when not)

* **Use Meshpost** if Traefik is already your source of truth, you run Docker hosts or a small Kubernetes cluster, and you want NetBird (private) and/or Cloudflare (public, including Tunnel CNAMEs) DNS plus a monitor per route, from one small container.
* **Use [external-dns](https://github.com/kubernetes-sigs/external-dns) instead** on Kubernetes-only setups that need another DNS provider (Route 53, PowerDNS, Pi-hole, ...) or `Service`/`Gateway` sources. Meshpost supports exactly NetBird and Cloudflare.
* **Use [AutoKuma](https://github.com/BigBoot/AutoKuma) instead** if you want fine-grained Uptime Kuma monitors (any monitor type, edits and deletions kept in sync) that are not tied to Traefik routes. Meshpost only creates HTTP monitors, and never updates or deletes them (see [Uptime Kuma](#uptime-kuma)).
* **A Docker-only Cloudflare companion** (one that reads Traefik labels and writes Cloudflare records) is enough if all you need is public DNS on Docker.

## Architecture

One instance runs up to three independent pipelines on every sync (every `SYNC_INTERVAL`, and on each container start/stop or Kubernetes change):

1. **Internal DNS (NetBird):** hosts of routers selected by the internal filter get an `A` record pointing to `NETBIRD_TARGET_IP`.
2. **External DNS (Cloudflare):** hosts of routers selected by the external filter get a proxied `CNAME` (e.g. a Cloudflare Tunnel) or `A`/`AAAA` record.
3. **Monitoring (Uptime Kuma or Gatus):** each enabled router gets an HTTP check on `https://<host><path>`.

Several instances (one per Docker host) can share one Uptime Kuma through the [coordinator](#advanced-setup-several-hosts-sharing-one-uptime-kuma).

> **How it decides**
> 1. **Discovery:** a Docker container needs `traefik.enable=true`; each `traefik.http.routers.<name>.rule` is one router. In Kubernetes, every `Ingress` and `IngressRoute` is read.
> 2. **Selection:** each DNS pipeline keeps the routers whose filter label matches one of its comma-separated values exactly (by default the external pipeline matches entrypoint `websecure` on Docker, annotation `mesh.dns.external: "true"` on Kubernetes; the internal one takes every router). `mesh.dns.internal`/`mesh.dns.external`/`mesh.managed` labels override the filters.
> 3. **Write:** the host gets a record in the most specific zone that contains it (the zone must already exist; hosts without one are skipped with a warning), and enabled routers get a monitor.
> 4. **Ownership and cleanup:** Meshpost only changes and deletes records it created or adopted. With cleanup on, a record whose router is gone is deleted after a grace period, and a deletion of half or more of the records is held for 10 minutes (see [Cleanup safety](#cleanup-safety)).
>
> "Internal" means reachable over NetBird: typically a Traefik entrypoint bound to the NetBird interface (e.g. `internal`). Meshpost writes `A <host> → NETBIRD_TARGET_IP` (Traefik's NetBird IP) into the NetBird DNS zone matching the host.

## Features

* **Reads Traefik's own config:** hosts and paths come from `Host(...)`, `Path(...)` and `PathPrefix(...)` in router rules (including `&&`, `||` and several hosts per rule); `HostRegexp`, `HostSNI` and negated matchers are ignored.
* **Docker or Kubernetes:** the Docker socket (directly or through a socket proxy) or the in-cluster API (`Ingress` and Traefik `IngressRoute`), with read-only access.
* **Split DNS:** the same host can be private (NetBird) and public (Cloudflare), chosen per router by entrypoint or label.
* **Safe cleanup:** only records Meshpost owns are deleted, never on the first sync they go missing, and mass deletions are held. Cleanup is off by default.
* **Monitors:** Uptime Kuma HTTP monitors with status pages, groups, tags (fixed or auto-colored) and custom status-page domains; or Gatus endpoints through [gatus-api-bridge](https://github.com/studiodrave/gatus-api-bridge). Routers resolving to the same URL and name share one Kuma monitor.
* **Per-router overrides** under `mesh.*` labels (health path, interval, status codes, ...), outside Traefik's `traefik.*` namespace so Traefik never rejects them.
* **Small and locked down:** a static Go binary in a `scratch` image, running as uid 1000, with a [health check](#health-check). `DRY_RUN=true` logs the records and monitors it would create instead of creating them.

## Quick Start (Docker Compose)

Run Meshpost next to Traefik. This example assumes Traefik has a public entrypoint `websecure` and an entrypoint `internal` bound to the host's NetBird IP; use your own entrypoint names in the filters and labels. It starts in dry run with cleanup off.

```yaml
services:
  socket-proxy:
    image: tecnativa/docker-socket-proxy
    restart: unless-stopped
    environment:
      - CONTAINERS=1
      - EVENTS=1
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro

  meshpost:
    image: ghcr.io/studiodrave/meshpost:stable
    container_name: meshpost
    restart: unless-stopped
    environment:
      - DOCKER_HOST=tcp://socket-proxy:2375
      - DRY_RUN=true                 # log what would change; set to false once the log looks right

      # --- Internal DNS (NetBird): routers on the "internal" entrypoint ---
      - INTERNAL_PROVIDER=netbird
      - INTERNAL_FILTER_LABEL=traefik.http.routers.*.entrypoints  # without it every router is internal
      - INTERNAL_FILTER=internal
      - INTERNAL_CLEANUP=false       # turn cleanup on once the dry-run log looks right
      - NETBIRD_API_TOKEN=your_netbird_token
      - NETBIRD_TARGET_IP=100.64.0.5 # this host's NetBird IP, where Traefik listens

      # --- External DNS (Cloudflare): routers on the "websecure" entrypoint ---
      - EXTERNAL_PROVIDER=cloudflare
      - EXTERNAL_CLEANUP=false       # turn cleanup on once the dry-run log looks right
      - CLOUDFLARE_API_TOKEN=your_cf_token
      - CLOUDFLARE_TARGET_DOMAIN=your-tunnel-uuid.cfargotunnel.com

      # --- Monitoring (Uptime Kuma) ---
      - MONITOR_PROVIDER=kuma
      - KUMA_URL=http://kuma.your-address.ca
      - KUMA_USERNAME=admin
      - KUMA_PASSWORD=${KUMA_PASS}
      - KUMA_AUTO_ENABLE=true        # monitor every router, not only those labeled mesh.kuma.enable=true
      - KUMA_GLOBAL_STATUS_PAGE=home-lab

  whoami:                            # an example app, public and on the mesh
    image: traefik/whoami
    labels:
      - traefik.enable=true          # Meshpost skips containers without it
      - traefik.http.routers.whoami.rule=Host(`whoami.example.com`)
      - traefik.http.routers.whoami.entrypoints=websecure,internal
```

`whoami.example.com` gets a NetBird `A` record (it has the `internal` entrypoint, and NetBird has a DNS zone `example.com`), a Cloudflare `CNAME` to the tunnel (it has `websecure`), and a Kuma monitor on `https://whoami.example.com`.

Dry run only skips writes: Meshpost still reads zones, records and monitors from every provider, so the tokens, URLs and passwords must be real. A DNS provider it cannot reach stops startup; a monitoring provider is retried every sync.

**Expected output** (`docker logs meshpost`; timestamps removed, values from the example above), with NetBird and Kuma enabled:

```text
level=INFO msg="Starting Meshpost" version=2.0.0 watcher=docker log_level=info dry_run=true sync_interval=1m0s dns_resync_interval=1h0m0s
level=WARN msg="DRY RUN MODE ENABLED. No remote state will be altered."
level=INFO msg="Internal DNS enabled" provider=netbird filter="traefik.http.routers.*.entrypoints=internal" cleanup=false cleanup_force=false target=100.64.0.5 api_url=https://api.netbird.io/api ownership="in memory"
level=INFO msg="Initialized NetBird Provider" discovered_zones=1
level=INFO msg="Monitoring enabled" provider=kuma url=http://kuma.your-address.ca username=admin auto_enable=true autosetup=false coordinator=local global_status_page=home-lab
level=INFO msg="No KUMA_COORDINATOR_URL set, managing status pages locally"
level=INFO msg="Starting Docker socket watcher..."
level=INFO msg="[DRY RUN] Would create NetBird record" host=whoami.example.com target=100.64.0.5
```

Cloudflare adds the same kind of lines (`External DNS enabled ... filter="traefik.http.routers.*.entrypoints=websecure" ... owner=traefik-mesh-companion`, then `[DRY RUN] Would create Cloudflare record host=... target=...`), and Kuma logs `Successfully connected to Uptime Kuma` and `[DRY RUN] Would create Uptime Kuma monitor name="whoami (whoami)"`. Watch for:

* `Skipping host: no matching NetBird zone found` (or Cloudflare): create the zone, or the host is not meant for that provider.
* No `Would create` line for a router: check its entrypoints against the filters (see [Filters](#filters)).
* `Nothing to do: set at least one of INTERNAL_PROVIDER, EXTERNAL_PROVIDER or MONITOR_PROVIDER`: every provider is `none` (the default).

When the log looks right, set `DRY_RUN=false`, then `INTERNAL_CLEANUP=true` and `EXTERNAL_CLEANUP=true` if you want records of removed services deleted.

### Docker socket access

The Docker API is root-equivalent, and mounting the socket `:ro` does not change that: it only makes the socket file read-only, not the API behind it. The image also runs as uid 1000, so on a standard Linux host (socket owned by `root:docker`, mode `0660`) it cannot open a mounted socket at all. Two options:

* **Socket proxy (recommended, used above):** [tecnativa/docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy) exposes only the read endpoints Meshpost needs (`CONTAINERS=1`, `EVENTS=1`), and Meshpost reaches it through `DOCKER_HOST` (the standard Docker client environment variables are honored). Don't publish the proxy's port.
* **Docker group:** mount `/var/run/docker.sock` into Meshpost and add `group_add: ["<docker gid>"]` (from `getent group docker`). Simpler, but Meshpost then has full API access.

## Quick Start (Kubernetes)

Set `WATCHER=kubernetes` and Meshpost discovers services from the API server instead of the Docker socket (K3s/containerd has none). It reads:

| Object | Hosts | Entrypoints | Router name |
| :--- | :--- | :--- | :--- |
| `networking.k8s.io/v1` `Ingress` | `spec.rules[].host` (wildcards skipped) | annotation `traefik.ingress.kubernetes.io/router.entrypoints` | `<namespace>-<name>` |
| `traefik.io/v1alpha1` `IngressRoute` | `Host(...)` in `spec.routes[].match` | `spec.entryPoints` | `<namespace>-<name>`, plus `-<index>` if it has several routes |

Dots in names become `-`. Services are named `<namespace>/<name>`. Annotations starting with `mesh.` act exactly like Docker labels (see [Labels and overrides](#labels-and-overrides)). If the IngressRoute CRD isn't installed, Meshpost logs it once and carries on with Ingresses.

> Kubernetes caps unprefixed annotation keys at 63 characters, so router-level keys like `mesh.routers.<ns>-<name>.kuma.accepted_status_codes` often don't fit. Since one object is one service, prefer the service-level form (`mesh.kuma.<property>`).

The manifest ships with Cloudflare and Uptime Kuma selected, NetBird off, and `DRY_RUN=true`. Credentials live in a Secret named `traefik-mesh-companion` that you create; the pod waits for it. Create it with the keys of the providers you keep, then apply:

```bash
kubectl create namespace traefik-mesh-companion
kubectl -n traefik-mesh-companion create secret generic traefik-mesh-companion \
  --from-literal=CLOUDFLARE_API_TOKEN=... --from-literal=KUMA_URL=... \
  --from-literal=KUMA_USERNAME=... --from-literal=KUMA_PASSWORD=...
kubectl apply -f deploy/kubernetes/traefik-mesh-companion.yaml
kubectl -n traefik-mesh-companion logs deploy/traefik-mesh-companion -f
```

To change providers, edit the Deployment's `env` block:

| Provider | Lines in the manifest | Secret keys |
| :--- | :--- | :--- |
| Cloudflare (on) | `EXTERNAL_PROVIDER: cloudflare` and `CLOUDFLARE_TARGET_DOMAIN` (your tunnel's `<uuid>.cfargotunnel.com`, or an IP). Set `EXTERNAL_PROVIDER` to `none` to turn it off. | `CLOUDFLARE_API_TOKEN` |
| Uptime Kuma (on) | `MONITOR_PROVIDER: kuma`. `KUMA_AUTO_ENABLE: "false"` monitors only objects annotated `mesh.kuma.enable: "true"`. | `KUMA_URL`, `KUMA_USERNAME`, `KUMA_PASSWORD` |
| Gatus | `MONITOR_PROVIDER: gatus` instead of `kuma` (add `GATUS_AUTO_ENABLE: "true"` to monitor everything). | `GATUS_BRIDGE_URL`, optional `GATUS_API_KEY` |
| NetBird (off) | Uncomment `INTERNAL_PROVIDER: netbird` and `NETBIRD_TARGET_IP`, and set the IP NetBird peers use to reach Traefik. | `NETBIRD_API_TOKEN` |

With every provider set to `none`, Meshpost exits with `Nothing to do` and the pod restarts in a loop; a provider without its Secret keys also stops it at startup, naming the missing variables. `KUMA_AUTOSETUP: "true"` creates Kuma's first user from `KUMA_USERNAME`/`KUMA_PASSWORD` when Kuma has never been set up, and does nothing otherwise; in dry run it only logs that it would, then previews the monitors, tags and status pages as they would be created on the empty Kuma. Once the logs show the `[DRY RUN] Would create ...` lines you expect, set `DRY_RUN: "false"`, and `EXTERNAL_CLEANUP: "true"` if records of deleted objects should go too.

The manifest ([`deploy/kubernetes/traefik-mesh-companion.yaml`](deploy/kubernetes/traefik-mesh-companion.yaml)) runs one replica as non-root with a read-only root filesystem, in a `restricted` Pod Security namespace. Its RBAC is read-only and limited to what it discovers:

```yaml
rules:
  - apiGroups: [networking.k8s.io]
    resources: [ingresses]
    verbs: [get, list, watch]
  - apiGroups: [traefik.io]
    resources: [ingressroutes]
    verbs: [get, list, watch]
```

**Internal vs. external in Kubernetes:** every host is internal by default. Expose one to the external pipeline (e.g. Cloudflare Tunnel CNAMEs) with an annotation:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: blog
  annotations:
    mesh.dns.external: "true"    # publish to Cloudflare
    mesh.kuma.enable: "true"     # monitor it (the manifest has KUMA_AUTO_ENABLE off)
    mesh.kuma.url: "/health"     # same overrides as Docker labels
```

Meshpost never touches certificates: cert-manager (or whatever you use) keeps owning TLS. A single replica needs no coordinator settings: with no `KUMA_COORDINATOR_URL` it manages status pages itself and opens no port.

## Advanced setup: several hosts sharing one Uptime Kuma

With one Meshpost per Docker host (e.g., `roma`, `firenze`) all pointing at the same Uptime Kuma, status pages need a single writer: Kuma saves a status page as a whole, so two instances editing it at once overwrite each other's changes.

Make one instance the coordinator `server`; the others are clients. Every instance still creates its own monitors, but clients send their status-page changes to the server, which applies them one at a time. Every instance needs the same `KUMA_COORDINATOR_TOKEN` (any long random string, e.g. `openssl rand -hex 32`): the server rejects requests without it, and Meshpost refuses to start in either role without one. A single instance needs none of this.

**Server (one instance):**
```yaml
      # Listens on 8081 for clients
      KUMA_COORDINATOR_MODE: "server"
      KUMA_COORDINATOR_PORT: "8081"
      KUMA_COORDINATOR_TOKEN: "${COORDINATOR_TOKEN}"
```

**Clients (every other instance):**
```yaml
      # KUMA_COORDINATOR_MODE defaults to client
      KUMA_COORDINATOR_URL: "http://<SERVER_IP>:8081"
      KUMA_COORDINATOR_TOKEN: "${COORDINATOR_TOKEN}"
```

## Configuration Reference

### Global & Pipeline Settings

Boolean settings take `true`/`false` (also `1`/`0`, `t`/`f`), in any case. Meshpost refuses to start on a value it cannot read (a boolean, number or duration, an unknown provider name, a selected provider missing its settings) and logs which variable is wrong and what it accepts. At startup it logs one line per enabled pipeline with its effective settings, secrets left out.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `SYNC_INTERVAL` | `1m` | How often services are re-listed. DNS providers only call their API when the set of hosts changes. |
| `DNS_RESYNC_INTERVAL` | `1h` | How often DNS providers sync anyway, repairing records edited or deleted by hand, and reload their zone list so new zones are picked up without a restart. `0` disables it. |
| `CLEANUP_FORCE` | `false` | If true, large deletions skip the 10-minute hold and go through at once (the grace period still applies). For an intentional wipe; see [Cleanup safety](#cleanup-safety). |
| `DNS_OWNER` | `traefik-mesh-companion` | Marks the DNS records this instance manages; it only updates and deletes its own (see [DNS Providers](#dns-providers)). Instances sharing a zone or a target (several Docker hosts behind one public IP, one tunnel) must each set a distinct value (e.g., `roma`, `firenze`). Keep it short: Cloudflare comments are limited to 100 characters on the Free plan. |
| `DRY_RUN` | `false` | If true, logs the records and monitors it would create, change or delete instead of doing it. Nothing is written to any provider, but providers are still read, so credentials must be valid. The one exception to strict parsing: a value that is not a boolean (e.g. `yes`) means dry run, with a warning. |
| `LOG_LEVEL` | `info` | Logging verbosity (`debug`, `info`, `warn`, `error`). |
| `WATCHER` | `docker` | Discovery source: `docker` (socket) or `kubernetes` (in-cluster API). One at a time. |
| `INTERNAL_PROVIDER` | `none` | Provider for the internal network (e.g., `netbird`). |
| `INTERNAL_FILTER_LABEL` | *(none)* | Label to filter internal routers on, like `EXTERNAL_FILTER_LABEL`. Unset = every router is internal. |
| `INTERNAL_FILTER` | *(none)* | Comma-separated values of `INTERNAL_FILTER_LABEL` that select a router, matched like `EXTERNAL_FILTER`. Set both or neither. |
| `INTERNAL_CLEANUP` | `false` | Enable automatic deletion of orphaned internal records. |
| `EXTERNAL_PROVIDER` | `none` | Provider for the external network (e.g., `cloudflare`). |
| `EXTERNAL_FILTER_LABEL` | Docker: `traefik.http.routers.*.entrypoints`<br>Kubernetes: `mesh.dns.external` | Label to filter external routers on. `*` is the router name; a key without `*` is read at service level. |
| `EXTERNAL_FILTER` | Docker: `websecure`<br>Kubernetes: `true` | Comma-separated values. A router matches when one of the comma-separated items of its label value (e.g. its entrypoints) is exactly one of them, case-sensitive: `https` does not match `https-lan`. |
| `EXTERNAL_CLEANUP` | `false` | Enable automatic deletion of orphaned external records. |
| `MONITOR_PROVIDER` | `none` | Monitoring provider: `kuma`, `gatus` or `none`. |

### Health Check

Meshpost serves `GET /health` on port `9999` (fixed, not configurable): `200` while the discovery source (Docker or the Kubernetes API) is reachable, `503` otherwise. `meshpost -health` probes it and exits non-zero on failure; the image's `HEALTHCHECK` and the Kubernetes readiness probe use it.

### DNS Providers

#### NetBird (internal)

Manages `A` records in the NetBird DNS zone that contains each host (the most specific one). Meshpost never creates zones: a host outside every zone is skipped with a warning. The zone list is read at startup and again every `DNS_RESYNC_INTERVAL`.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `NETBIRD_API_TOKEN` | - | NetBird API token. Required. |
| `NETBIRD_TARGET_IP` | - | IPv4 address the records point to (e.g. the Traefik host's NetBird IP). Required. |
| `NETBIRD_API_URL` | `https://api.netbird.io/api` | API base URL, for a self-hosted management server. |

NetBird records have no field that could carry an owner (only name, type, content and TTL, and zones take no `TXT` records), so `DNS_OWNER` does not apply here. Instead Meshpost remembers the records it created, and the existing records that already exactly match a host it publishes (same name, `A`, `NETBIRD_TARGET_IP`), which it adopts. It only updates and deletes those. That memory is lost on restart: records exactly matching a current host are adopted again, but a host removed while Meshpost was down keeps its record (delete it by hand), and after changing `NETBIRD_TARGET_IP` across a restart the old records are reported as in the way until you delete them.

#### Cloudflare (external)

Manages proxied records in the zone that contains each host, among the zones the token can see. As with NetBird, zones are never created, and the list is read at startup and again every `DNS_RESYNC_INTERVAL`.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `CLOUDFLARE_API_TOKEN` | - | API token with **Zone:Read** and **DNS:Edit** on the zones to manage. Required. |
| `CLOUDFLARE_TARGET_DOMAIN` | - | Record target. An IP creates `A`/`AAAA` records, anything else a `CNAME` (e.g. `<tunnel-uuid>.cfargotunnel.com`). Required. |

Every record Meshpost creates carries the comment `managed-by: <DNS_OWNER>` (visible in the dashboard), and Meshpost only updates and deletes records with its own comment. A record without that comment that exactly matches a host Meshpost publishes (same name, type and target) is adopted: Meshpost adds the comment once, keeps its other settings (e.g., proxying turned off) and logs it. Any other record is left alone, including tunnel CNAMEs you created by hand; if one blocks a host Meshpost wants to publish, the sync reports an error naming the host and, if it has one, the record's owner. To hand a record over, set its comment to `managed-by: <DNS_OWNER>`.

Cleanup (both providers) only deletes records this instance owns, so records you manage by hand and records of other instances are left alone.

#### Cleanup safety

A bad discovery (a filter typo, the wrong socket, a CRD briefly gone) looks like every service vanishing at once, so cleanup (NetBird, Cloudflare and Gatus) is guarded:

* **Grace period:** an item is deleted only once it has been missing for 2 syncs in a row, so a container being recreated keeps its record.
* **Brake:** if one sync would delete at least half of a provider's items (and at least 3), or all of them, every deletion for that provider is held and a `WARN` names the provider and the count. The deletions go through once the same ones have been held for 10 minutes.
* **Force:** `CLEANUP_FORCE=true` skips the brake (not the grace period) when you really mean to remove everything.

This state is kept in memory, so a restart starts the wait over. With `WATCHER=kubernetes`, a resource type that listed fine and then returns 404 fails the sync for 3 cycles before it counts as uninstalled.

### Monitoring Providers

#### Uptime Kuma

**Monitors are create-only.** Meshpost creates a monitor the first time it sees an enabled router and never updates or deletes it afterwards: changing a label (interval, URL, name, ...) does not change an existing monitor, so edit it in Kuma (or delete it and Meshpost creates a new one with the new settings), and a removed service keeps its monitor until you delete it. A monitor is recognised by its URL and name; changing either creates a second monitor next to the old one. Status-page placement and tags are re-applied on every sync.

These variables set the defaults used when a router has no label for them.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `KUMA_URL` | - | Base URL of your Uptime Kuma. Required. |
| `KUMA_USERNAME` | - | Admin username. Required. |
| `KUMA_PASSWORD` | - | Admin password. Required. |
| `KUMA_AUTOSETUP` | `false` | If `true`, a fresh Uptime Kuma that is still on its "create admin" page gets its first user from `KUMA_USERNAME`/`KUMA_PASSWORD`, so a rebuilt cluster needs no clicks. Kuma only accepts this on a server that has never been set up (on 3.x, within ten minutes of its first start, and only for a password not found in a breach unless `UPTIME_KUMA_DISABLE_LEAK_PWD_CHECK=1`). On 3.x you can instead set `UK_INITIAL_ADMIN_USERNAME`/`UK_INITIAL_ADMIN_PASSWORD` on Kuma itself. |
| `KUMA_AUTO_ENABLE` | `false` | If `true`, every discovered router gets a monitor unless labeled `enable=false`. If `false`, only routers labeled `enable=true`. |
| `KUMA_COORDINATOR_MODE`| `client` | `server` handles status pages for other instances; see [several hosts](#advanced-setup-several-hosts-sharing-one-uptime-kuma). |
| `KUMA_COORDINATOR_URL` | - | URL of the coordinator server (e.g., `http://roma:8081`). Unset: this instance handles its own status pages. |
| `KUMA_COORDINATOR_PORT`| `8080` | Port the coordinator server listens on. |
| `KUMA_COORDINATOR_TOKEN` | - | Shared secret between the coordinator server and its clients. Required in `server` mode and on any client with `KUMA_COORDINATOR_URL`. |
| `KUMA_GLOBAL_STATUS_PAGE` | `none` | Status page slug every monitor is added to (created if missing). `none` disables it. |
| `KUMA_GLOBAL_STATUS_PAGE_DOMAIN` | - | Custom domain (FQDN only, no `https://`) set on the global status page. |
| `KUMA_DEFAULT_TAGS` | - | Comma-separated tags added to every monitor this instance manages (e.g., `roma`, `prod:red`). |
| `KUMA_DEFAULT_INTERVAL` | `60` | Check interval in seconds (at least 1). |
| `KUMA_DEFAULT_MAX_RETRIES` | `3` | Retries before a monitor is marked down (0 or more). |
| `KUMA_DEFAULT_RETRY_INTERVAL` | `60` | Seconds between retries (at least 1). |
| `KUMA_DEFAULT_MAX_REDIRECTS` | `0` | Redirects a check follows (0 or more). |
| `KUMA_DEFAULT_ACCEPTED_STATUS_CODES` | `200-299` | Comma-separated accepted status codes or ranges. |

#### Gatus

Gatus has no write API, so Meshpost talks to a [gatus-api-bridge](https://github.com/studiodrave/gatus-api-bridge) in front of it (`MONITOR_PROVIDER=gatus`). Unlike Kuma monitors, Gatus endpoints follow your labels: a changed endpoint is replaced (the bridge cannot edit one, so Meshpost deletes and re-adds it), and with `GATUS_CLEANUP` an endpoint whose router is gone is deleted. Both only apply to endpoints this instance owns. The bridge does not store `body`, `insecure` or `ui.description`, so changing only those does not replace an endpoint.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `GATUS_BRIDGE_URL` | - | Base URL of the gatus-api-bridge. Required. |
| `GATUS_API_KEY` | - | Sent as `Authorization: Bearer <key>` when set. |
| `GATUS_AUTO_ENABLE` | `false` | If `true`, every discovered router gets an endpoint unless labeled `gatus.enable=false`. |
| `GATUS_CLEANUP` | `true` | Delete owned endpoints whose router is gone (with the [cleanup safety](#cleanup-safety) delays). `false` never deletes. |
| `GATUS_OWNER` | `traefik-mesh-companion` | Sent as the `X-Managed-By` header on every endpoint this instance creates. Meshpost only replaces or deletes endpoints carrying its own value, so endpoints added by hand are left alone (one without the header is adopted only if it has the exact name and group of an endpoint Meshpost would create, e.g. one made by 1.x). Instances sharing one bridge need distinct values (e.g., `roma`, `firenze`). |

Endpoints default to name `<service>-<router>`, group `Infrastructure`, `GET`, interval `60s` and conditions `[STATUS] == 200`, `[RESPONSE_TIME] < 500`; see [Gatus labels](#uptime-kuma-and-gatus-labels).

---

## Labels and overrides

Labels go on the Docker container (or, in Kubernetes, as `mesh.*` annotations on the `Ingress`/`IngressRoute`).

### Filters

A DNS pipeline selects a router when the value of its filter label contains one of the filter's comma-separated values, compared whole and case-sensitively (`websecure` does not match `websecure-lan`). With the default label `traefik.http.routers.*.entrypoints`, `*` is the router name, so the router's own entrypoints are compared:

* A router **without an entrypoints label never matches** an entrypoint filter, even though Traefik itself would put it on every entrypoint. Give each router an explicit `entrypoints` label, or force it with `mesh.dns.internal`/`mesh.dns.external`.
* In Kubernetes, an `Ingress` gets its entrypoints from the `traefik.ingress.kubernetes.io/router.entrypoints` annotation and an `IngressRoute` from `spec.entryPoints`; an `Ingress` without that annotation has none.
* A filter label without `*` (e.g. `INTERNAL_FILTER_LABEL=mesh.scope`) is read on the container, for all its routers.

Defaults: internal takes every router (no filter); external matches entrypoint `websecure` on Docker and annotation `mesh.dns.external: "true"` on Kubernetes.

### The label hierarchy

Keep Meshpost's labels out of the `traefik.*` namespace, which Traefik validates. Each setting is looked up in this order, first match wins:

1. **Router:** `mesh.routers.<router>.<key>` (the older `traefik.http.routers.<router>.mesh.<key>` is still read)
2. **Service:** `mesh.<key>`, for every router of the container

Here `<key>` is `kuma.<property>`, `gatus.<property>`, or a DNS key such as `dns.external`. Uptime Kuma also accepts its properties without the `kuma.` prefix (`mesh.url`, `mesh.routers.api.interval`); at each level the `kuma.` form wins. Gatus only reads `gatus.<property>`.

Boolean labels take `true`/`false`, `1`/`0` or `t`/`f`, in any case, like boolean settings. A value Meshpost cannot read (e.g. `yes`), or a Kuma number that is not a whole number in range, is logged as a warning naming the service, router and label, and the label is ignored: the default applies.

```yaml
      # Traefik router
      traefik.http.routers.api.rule: "Host(`api.example.com`)"
      traefik.http.routers.api.entrypoints: "websecure"

      # Only for the "api" router
      mesh.routers.api.kuma.url: "/health"
      mesh.routers.api.kuma.accepted_status_codes: "200, 401"

      # For every router of this container
      mesh.kuma.tags: "backend, prod"
```

### Uptime Kuma labels

Values are read when the monitor is created (see [create-only](#uptime-kuma)), except `pages`, `group`, `tags` and `hide_status`, which are re-applied on every sync. Routers sharing one monitor (same URL and name) should agree on those four; otherwise the last router read wins.

| Property | Example | Description |
| :--- | :--- | :--- |
| `enable` | `true` | Enable or disable the monitor (overrides `managed` and `KUMA_AUTO_ENABLE`). |
| `name` | `Auth API` | Monitor name. Default: `<service> (<router>)`, e.g. `whoami (whoami)`. |
| `description` | `Login service` | Monitor description. |
| `url` | `/health` or `http://x` | Starting with `/`: appended to the detected `https://<host><path>`. Anything else replaces the URL. |
| `method` | `POST` | HTTP method. |
| `body` | `{"test":true}` | Request body. |
| `headers` | `{"X-Key":"val"}` | Request headers, as a JSON object. |
| `basic_auth_user` | `monitor` | HTTP basic auth user. |
| `basic_auth_pass` | `secret` | HTTP basic auth password (visible to anyone who can read the labels). |
| `ignore_tls` | `true` | Ignore TLS certificate errors. |
| `upside_down` | `true` | Report up when the check fails. |
| `interval` | `30` | Check interval in seconds (whole number, at least 1). |
| `retry_interval` | `30` | Seconds between retries (whole number, at least 1). |
| `max_retries` | `5` | Retries before the monitor is marked down (whole number, at least 0). |
| `accepted_status_codes` | `200, 302` | Comma-separated accepted status codes or ranges (`200-299`). |
| `pages` | `public:Websites, lab` | Comma-separated status page slugs to add the monitor to (created if missing), optionally `slug:Group Name`. |
| `group` | `Databases` | Status page group used when `pages` names none. Default: `Services`. |
| `tags` | `frontend, prod:#dc2626` | Tags: `name` gets a color derived from the name, `name:<color>` a fixed one. |
| `hide_status` | `true` | Keep the monitor off every status page. |
| `status_page_binding` | `home-lab` | Adds the router's first host as a custom domain of that status page. |

### Uptime Kuma and Gatus labels

The same idea under different keys (`mesh.kuma.<property>` vs `mesh.gatus.<property>`):

| Setting | Uptime Kuma | Gatus |
| :--- | :--- | :--- |
| Turn on/off | `enable` (`true`/`false`); without it, `managed=false` disables, else `KUMA_AUTO_ENABLE` | `enable` (`true`/`false`); without it, `managed=false` disables, else `GATUS_AUTO_ENABLE` |
| Name | `name` (default `<service> (<router>)`) | `name` (default `<service>-<router>`) |
| URL | `url` (same rules) | `url` (same rules) |
| Method, body | `method`, `body` | `method`, `body` |
| Interval | `interval` in seconds: `30` | `interval` as a duration: `30s` |
| Headers | `headers` as JSON: `{"X-Key":"val"}` | `headers` as `Name: value, Name2: value2` |
| Skip TLS checks | `ignore_tls: "true"` | `insecure: "true"` |
| Group | `group`: status page group (default `Services`) | `group`: endpoint group (default `Infrastructure`) |
| Description | `description` | `ui.description` |
| Success criteria | `accepted_status_codes` | `conditions` (comma-separated, default `[STATUS] == 200, [RESPONSE_TIME] < 500`) |
| Kuma only | `pages`, `tags`, `hide_status`, `status_page_binding`, `basic_auth_user`, `basic_auth_pass`, `upside_down`, `retry_interval`, `max_retries` | |
| Unprefixed fallback (`mesh.<property>`) | yes | no |

### DNS labels

These follow the hierarchy (`mesh.routers.<router>.<key>` beats `mesh.<key>`) for both DNS pipelines:

* `managed=false`: ignore this router for DNS: its records are never created, changed or cleaned up. It also gets no Uptime Kuma monitor or Gatus endpoint, unless `kuma.enable=true` or `gatus.enable=true` says otherwise. `managed=true` changes nothing.
* `dns.internal`: `true`/`false` forces the router into or out of the internal pipeline, whatever the filter says.
* `dns.external`: the same for the external pipeline.

## Upgrading to 2.1

2.1 renames Traefik Mesh Companion to Meshpost and moves it to [studiodrave/meshpost](https://github.com/studiodrave/meshpost) (the old repository URL redirects). Nothing has to change on upgrade:

* **Image:** `ghcr.io/studiodrave/meshpost`. The old `ghcr.io/wolf-infra/traefik-mesh-companion` keeps receiving every release until 3.0, so switch when convenient. Images now include `arm64`, and a `:2` tag follows the latest 2.x.
* **Records stay yours:** `DNS_OWNER` and `GATUS_OWNER` still default to `traefik-mesh-companion`, the value your existing records and endpoints carry. Labels (`mesh.*`) and environment variables are unchanged.
* **Kubernetes:** the manifest keeps its namespace, Secret and RBAC names until 3.0; re-applying it only changes the image.
* **Binary:** the image runs `/meshpost`. `/companion` still works until 3.0 for custom health checks that call it.

## Upgrading to 2.0

Upgrade in dry run first (`DRY_RUN=true`), check the log, then turn it off.

**Settings you may have to add**

* **`INTERNAL_PROVIDER` defaults to `none`:** 1.x managed NetBird by default. Set `INTERNAL_PROVIDER=netbird` to keep it.
* **Internal filter defaults removed:** 1.x defaulted to `INTERNAL_FILTER_LABEL=traefik.http.routers.*.entrypoints` and `INTERNAL_FILTER=traefik`. 2.0 sets neither, so every router is internal. To keep a filter, set both, listing your internal entrypoints by name: `INTERNAL_FILTER_LABEL=traefik.http.routers.*.entrypoints`, `INTERNAL_FILTER=<entrypoints>`.
* **External filter default is `websecure`:** 1.x defaulted `EXTERNAL_FILTER` to `https`, which is not an entrypoint name Traefik setups usually use; 2.0 defaults to `websecure`, Traefik's conventional name. If your public entrypoint is called `https`, set `EXTERNAL_FILTER=https`.
* **Exact filter matching:** `INTERNAL_FILTER` and `EXTERNAL_FILTER` match whole comma-separated values instead of substrings. In 1.x, `EXTERNAL_FILTER=https` also selected an `https-lan` entrypoint, and `traefik` anything containing "traefik"; list every entrypoint you want (e.g. `EXTERNAL_FILTER=https,https-lan`).
* **Coordinator token:** a coordinator server (`KUMA_COORDINATOR_MODE=server`) and every client with `KUMA_COORDINATOR_URL` need the same `KUMA_COORDINATOR_TOKEN`. A single instance needs nothing.
* **Several instances:** give each a distinct `DNS_OWNER` if they share a DNS zone or target, and a distinct `GATUS_OWNER` if they share a Gatus bridge, **before** upgrading. With the same value they would adopt, change and clean up each other's records and endpoints.

**Startup now fails instead of guessing.** Meshpost exits, naming the variable and what it accepts, where 1.x warned, skipped or used a default:

* an unknown `INTERNAL_PROVIDER`, `EXTERNAL_PROVIDER`, `MONITOR_PROVIDER`, `LOG_LEVEL` or `KUMA_COORDINATOR_MODE`;
* a selected provider without its settings: `netbird` without `NETBIRD_API_TOKEN` and `NETBIRD_TARGET_IP`, `cloudflare` without `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_TARGET_DOMAIN`, `kuma` without `KUMA_URL`, `KUMA_USERNAME` and `KUMA_PASSWORD`, `gatus` without `GATUS_BRIDGE_URL`;
* a coordinator server or client without `KUMA_COORDINATOR_TOKEN`;
* a duration (`SYNC_INTERVAL`, `DNS_RESYNC_INTERVAL`), number (`KUMA_DEFAULT_*`, including negative values or a zero interval, `KUMA_COORDINATOR_PORT`) or boolean (`*_CLEANUP`, `KUMA_AUTO_ENABLE`, `KUMA_AUTOSETUP`, `GATUS_AUTO_ENABLE`, `CLEANUP_FORCE`) it cannot read. Booleans all accept `true`/`false`/`1`/`0`/`t`/`f` in any case; 1.x took only `true` for some, so `1` used to mean false. `DRY_RUN` is the exception: a value it cannot read means dry run;
* a `NETBIRD_TARGET_IP` that is not an IPv4 address;
* `INTERNAL_FILTER_LABEL` without `INTERNAL_FILTER`, or the reverse;
* no provider selected at all (`Nothing to do`).

**Behaviour changes**

* **DNS ownership:** Meshpost only updates and deletes DNS records it owns: on Cloudflare, records whose comment is `managed-by: <DNS_OWNER>`; on NetBird, which has no field for it, records it created or adopted since it started (kept in memory, see [NetBird](#netbird-internal)). On the first sync, existing records that exactly match what Meshpost wants (same name, type and target) are adopted; on Cloudflare that adds the comment. A record for a published host that points elsewhere is reported, not overwritten, so change a target after upgrading, not during.
* **Cleanup is delayed:** with `*_CLEANUP=true`, a record is deleted only once its router has been missing for 2 syncs, and a deletion of half or more of a provider's records is held for 10 minutes; `CLEANUP_FORCE=true` skips the hold. In Kubernetes, a resource type that starts returning 404 fails the sync for 3 cycles before its records count as gone. See [Cleanup safety](#cleanup-safety).
* **Hourly DNS repair:** every `DNS_RESYNC_INTERVAL` (default `1h`) Meshpost re-syncs DNS even when nothing changed, recreating owned records deleted by hand and resetting the target and type of owned records edited by hand. To keep a hand edit, take the record away from Meshpost first (on Cloudflare, change its comment), or set `DNS_RESYNC_INTERVAL=0`.
* **Gatus:** endpoints Meshpost creates carry an `X-Managed-By: <GATUS_OWNER>` header, and Meshpost only replaces or deletes those. 1.x deleted every endpoint on the bridge that it did not discover, including ones added by hand, and never applied label changes; 2.0 replaces changed endpoints and deletes stale ones only with `GATUS_CLEANUP=true` (the default). A 1.x endpoint is adopted if it has the exact name and group 2.0 would use; others are left alone and must be deleted by hand.
* **Dry run writes nothing to Uptime Kuma:** 1.x dry run skipped only monitor creation and still wrote status pages, their custom domains, and the tags and status-page placement of existing monitors. 2.0 logs these as `[DRY RUN] Would ...` instead, a coordinator client in dry run does not send its requests to the server, and `KUMA_AUTOSETUP` does not set up a fresh Kuma until dry run is off (dry run previews what that empty Kuma would get).
* **`traefik.enable`** is read like Traefik reads it (`true`, `True`, `1`, ...); 1.x accepted only `true`.
* **`managed` labels:** `managed=false` now also removes the router from Gatus: no endpoint is created, and with `GATUS_CLEANUP=true` an existing one Meshpost owns is deleted (add `gatus.enable=true` to keep it). `managed=true` no longer turns on an Uptime Kuma monitor when `KUMA_AUTO_ENABLE=false`; use `kuma.enable=true`.
* **Boolean labels** (`enable`, `ignore_tls`, `upside_down`, `hide_status`, `insecure`, `managed`, `dns.internal`, `dns.external`) accept `1`/`0` and `t`/`f` like settings; 1.x treated `1` as false or ignored it. A value Meshpost cannot read (e.g. `yes`) is now logged and ignored, so the default applies: 1.x turned `kuma.enable=yes` into "off" even with `KUMA_AUTO_ENABLE=true`. Kuma `interval`, `retry_interval` and `max_retries` labels that are not whole numbers in range are logged and keep the default; 1.x passed negative numbers to Kuma.
* **Kuma `pages`, `group`, `tags` and `hide_status`** follow the label hierarchy like the other labels; 1.x only read them at service level (`mesh.kuma.<property>`).

**Rolling back to 1.2.1** works without cleanup: 1.x ignores Cloudflare comments and Gatus owner headers. Remember that with `INTERNAL_PROVIDER` unset, 1.x manages NetBird again (with its `traefik` substring filter), and that 1.x cleanup deletes any record pointing at its target and any Gatus endpoint it does not discover, not only those 2.0 owned.

## Releases & Versioning

This project follows [Semantic Versioning](https://semver.org/). Images are automatically built and pushed to **GitHub Container Registry (GHCR)** via GitHub Actions.

| Tag | Usage | Stability |
| :--- | :--- | :--- |
| `latest` | Tracks the `main` branch. Use for testing new features. | Experimental |
| `stable` | Points to the most recent release. | Recommended |
| `X.Y.Z` | A specific release (e.g., `1.4.2`, no `v`). | Production |
| `X.Y` | The latest patch of a minor release (e.g., `1.4`). | Production |
| `sha-<short>` | A specific commit. | Pinning / debugging |

### How to Release
Releases are cut by [release-please](https://github.com/googleapis/release-please): it opens (and keeps updating) a release PR from the Conventional Commits merged into `main`. Merging that PR tags `vX.Y.Z`, publishes the GitHub release and builds the `X.Y.Z`, `X.Y` and `stable` images. Don't push tags by hand.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). New DNS or monitoring providers follow [docs/adding-a-provider.md](docs/adding-a-provider.md).

## License
This project is licensed under the GNU General Public License v3.0. See the [LICENSE](LICENSE) file for details.