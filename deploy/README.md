# Production deploy (deploy-agent)

The VPS runs Ideas from `deploy/compose.yaml` via the deploy-agent. The chain is
strictly serial (issue #142):

1. **CI** (`.github/workflows/ci.yml`) runs all gates on a push to `main`.
2. **Release image** (`.github/workflows/release.yml`) triggers on `workflow_run`
   of a *successful* CI push run, checks out exactly `head_sha`, aborts if `main`
   has advanced, and publishes `ghcr.io/reisinger-pictures/ideas:sha-<full-sha>`
   plus `latest` only on this CI-gated run. Its `run-name` is
   `images:sha-<full-sha>` so the exact published tag survives the next
   `workflow_run` hop. Tag pushes `v*` publish semver images;
   `workflow_dispatch` builds a chosen `sha` manually. Neither starts a deploy.
3. **Auto deploy** (`.github/workflows/auto-deploy.yml`) triggers on
   `workflow_run` of a successful CI-gated "Release image" run, reads the exact
   tag from that run's `display_title` (`images:sha-<full-sha>`), verifies that
   `main` still equals the embedded full sha and starts
   `.github/workflows/deploy.yml` with that `image_tag`.
4. **Deploy** (`.github/workflows/deploy.yml`, `workflow_dispatch` only) mints a
   short-lived OIDC token and calls the agent's `POST /v1/deploy` with
   `{"stack":"reisinger-pictures_ideas","image_tag":"sha-<full-sha>"}`, requiring
   HTTP 204. The agent validates the token, repo allowlist and commit, writes
   this compose file to `/opt/stacks/ideas/compose.yaml` and runs
   `docker compose pull` + `up -d --wait`. No SSH key on the runner.

- Image: `ghcr.io/reisinger-pictures/ideas:${DEPLOY_IMAGE_TAG:-latest}`; the
  agent always sets `DEPLOY_IMAGE_TAG` from the request, so production deploys
  pin the published immutable tag. Use `workflow_dispatch` on `deploy.yml`
  with an explicit `image_tag` for deliberate rollouts or rollbacks.
- The host `.env` in `/opt/stacks/ideas` (optional) is never written by the
  agent; manage it by hand (0600).
- Prerequisites: repository variable `DEPLOY_URL`, a deploy-agent
  allowlist entry `reisinger-pictures/ideas ideas deploy/compose.yaml`
  and a host-side mirror of this repository.
