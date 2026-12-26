# Usage

How to run the agent and its
[Docker proxy](https://github.com/patrolon/patrolon-dockerproxy). The repository holds no compose file;
copy the example below to `compose.yaml` on the host to be monitored.

## Pair and start

1. Get a code from Core, valid for five minutes. Use the admin page, or run this
   where Core is deployed:

   ```sh
   docker compose exec core /patrolon-core pair --agent
   ```

2. Next to the `compose.yaml` you created:

   ```sh
   PATROLON_CORE_URL=https://core.example.com \
   PATROLON_PAIRING_CODE=XXXXXXXX \
   DOCKER_GID=$(stat -c %g /var/run/docker.sock) \
   docker compose up -d
   ```

The code works once. The agent stores its key in the `agent-data` volume, so a
restart with the same code does not pair again, and a new code does. Without a
stored key or a code the agent exits with an error.

## Example compose.yaml

The images default to the `latest` tag. No image exists before the first release,
`v0.0.1`; until then [build them yourself](#building-the-images-yourself).

```yaml
name: patrolon-agent

services:
  dockerproxy:
    image: ghcr.io/patrolon/patrolon-dockerproxy:${PATROLON_DOCKERPROXY_VERSION:-latest}
    restart: unless-stopped
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 128m
    pids_limit: 128
    group_add:
      - "${DOCKER_GID:-999}"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - docker-proxy:/run/patrolon

  agent:
    image: ghcr.io/patrolon/patrolon-agent-linux:${PATROLON_VERSION:-latest}
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 256m
    pids_limit: 128
    # The group of the proxy's socket.
    group_add:
      - "65532"
    environment:
      PATROLON_CORE_URL: ${PATROLON_CORE_URL:?set PATROLON_CORE_URL}
      PATROLON_PAIRING_CODE: ${PATROLON_PAIRING_CODE:-}
      PATROLON_HOST_NAME: ${PATROLON_HOST_NAME:-}
      HOST_PROC: /host/proc
      HOST_SYS: /host/sys
      # "true" accepts an unencrypted http:// Core on another machine.
      PATROLON_ALLOW_HTTP: ${PATROLON_ALLOW_HTTP:-}
    volumes:
      - docker-proxy:/run/patrolon
      - agent-data:/var/lib/patrolon
      # Only the files the agent reads, not the whole of /proc.
      - /proc/stat:/host/proc/stat:ro
      - /proc/meminfo:/host/proc/meminfo:ro
      - /proc/loadavg:/host/proc/loadavg:ro
      - /proc/uptime:/host/proc/uptime:ro
      - /proc/1/net/dev:/host/proc/1/net/dev:ro
      - /sys:/host/sys:ro
    depends_on:
      dockerproxy:
        condition: service_healthy

volumes:
  docker-proxy:
  agent-data:
```

| Variable | |
|---|---|
| `DOCKER_GID` | group of the Docker socket (default `999`, `0` with Docker Desktop) |
| `PATROLON_VERSION` | agent image tag |
| `PATROLON_DOCKERPROXY_VERSION` | proxy image tag |

The agent's other settings are listed in the [environment variables page](https://patrolon.dev/docs/en/install/env.html#agent),
the proxy's restrictions, limits and logging in the
[Docker integration page](https://patrolon.dev/docs/en/integrations/docker.html). Set
those under the `environment` of the `dockerproxy` service.

## Building the images yourself

With `patrolon-protocol` checked out next to this repository, from their parent
folder:

```sh
docker build -f patrolon-agent-linux/Dockerfile --target agent \
  -t ghcr.io/patrolon/patrolon-agent-linux:latest .
```

The proxy image is built in its
[own repository](https://github.com/patrolon/patrolon-dockerproxy).

## Upgrading a data volume

A volume written by a build that ran the agent as user 65532 has to change owner
once:

```sh
docker run --rm -v patrolon-agent_agent-data:/d alpine chown -R 64750:64750 /d
```

A volume created by another compose project carries that project's name, for
example `patrolon_agent-data`.
