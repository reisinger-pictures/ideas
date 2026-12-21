# Production deploy (deploy-agent)

The VPS runs Ideas from `deploy/compose.yaml` via the deploy-agent:
GitHub Actions (`.github/workflows/deploy.yml`) requests a short-lived OIDC
token and calls the agent's `POST /v1/deploy`; the agent validates the
token, repo allowlist and commit, writes this compose file to
`/opt/stacks/ideas/compose.yaml` and runs `docker compose pull` +
`up -d --wait`. No SSH key on the runner.

- Image: `ghcr.io/reisinger-pictures/ideas:${DEPLOY_IMAGE_TAG:-latest}`
  (`workflow_dispatch` input `image_tag` pins a build, e.g. `sha-1234567`).
- The host `.env` in `/opt/stacks/ideas` (optional) is never written by the
  agent; manage it by hand (0600).
- Prerequisites: repository variable `DEPLOY_URL`, a deploy-agent
  allowlist entry `reisinger-pictures/ideas ideas deploy/compose.yaml`
  and a host-side mirror of this repository.

The release workflow still builds the image; this workflow only rolls out
the compose file.
