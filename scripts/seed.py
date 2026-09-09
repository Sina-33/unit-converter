#!/usr/bin/env python3
"""Seed the Northstar Technologies demo organization.

This script speaks only to the public API — the same one a browser uses. It
registers a demo account, uploads the Northstar knowledge base through the
real upload endpoint (so every document goes through the real parse/chunk/
embed/index pipeline), and launches a handful of missions through the real
mission API. Nothing here inserts rows directly into the database or fakes a
result: the demo data set is produced by exactly the same path a live user's
data is.

Idempotent: re-running against an already-seeded deployment logs in instead
of re-registering, and re-uploads are deduplicated by content hash by the
API itself, so running this twice does not create duplicate documents.
"""

from __future__ import annotations

import argparse
import json
import logging
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

log = logging.getLogger("seed")

DEMO_EMAIL = "demo@northstar-technologies.example"
DEMO_PASSWORD = "NorthstarDemo!2024"
DEMO_NAME = "Northstar Demo Admin"
DEMO_ORG = "Northstar Technologies"

DOCS_DIR = Path(__file__).resolve().parent.parent / "data" / "northstar"

MISSIONS = [
    {
        "title": "Acme proposal review against Northstar capabilities",
        "objective": (
            "Review the Acme Regional Logistics proposal. Compare every requirement and "
            "every response in it against Northstar's actual documented capabilities in "
            "our product documentation, technical architecture overview, security policy, "
            "support policy, pricing guidelines, service level agreement and compliance "
            "overview. Identify every claim in the proposal that is not fully supported by "
            "our internal documents, rank the gaps by business risk, cite the exact "
            "internal document and section for each finding, and produce an executive "
            "recommendation on whether this proposal is ready to send to the customer."
        ),
        "allow_external_research": False,
    },
    {
        "title": "Security and compliance posture summary",
        "objective": (
            "Read our security policy, data privacy policy and compliance overview. "
            "Produce a structured compliance summary suitable for answering a prospective "
            "enterprise customer's security questionnaire: current certifications, open "
            "compliance gaps, data residency commitments, and incident response "
            "commitments. Verify every claim against the source documents and flag "
            "anything that cannot be confirmed."
        ),
        "allow_external_research": False,
    },
    {
        "title": "SLA and support policy contradiction check",
        "objective": (
            "Compare the Service Level Agreement document against the Support Policy "
            "document. Identify any statements that could be read as contradictory or "
            "that require careful qualification when explained to a customer (for example, "
            "which plan tiers each commitment applies to), and produce a short brief a "
            "sales engineer could use to correctly explain our SLA to a prospect."
        ),
        "allow_external_research": False,
    },
    {
        "title": "Competitive fleet-management market research",
        "objective": (
            "Research publicly available information about fleet management and "
            "logistics SaaS competitors, and compare their commonly advertised "
            "capabilities (route optimization, ELD/telemetry integration, TMS "
            "integrations, SSO support) against Northstar's own documented product "
            "capabilities. Clearly separate external research findings from internal "
            "documentation, and identify any capability gaps worth flagging to Product "
            "Management. This mission requires external web research approval."
        ),
        "allow_external_research": True,
    },
]


def http_json(method: str, url: str, body: dict | None = None, token: str | None = None,
              workspace: str | None = None, timeout: float = 30.0) -> tuple[int, dict]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    request = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        request.add_header("Content-Type", "application/json")
    if token:
        request.add_header("Authorization", f"Bearer {token}")
    if workspace:
        request.add_header("X-Workspace-ID", workspace)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            payload = response.read()
            return response.status, (json.loads(payload) if payload else {})
    except urllib.error.HTTPError as exc:
        payload = exc.read()
        try:
            return exc.code, json.loads(payload)
        except json.JSONDecodeError:
            return exc.code, {"error": {"message": payload.decode("utf-8", "replace")}}


def wait_for_api(base_url: str, attempts: int = 60, delay: float = 2.0) -> None:
    for attempt in range(1, attempts + 1):
        try:
            status, _ = http_json("GET", f"{base_url}/healthz")
            if status == 200:
                log.info("API is reachable at %s", base_url)
                return
        except OSError as exc:
            log.debug("API not yet reachable (%s), retrying...", exc)
        time.sleep(delay)
    raise SystemExit(f"API at {base_url} did not become ready after {attempts * delay:.0f}s")


def register_or_login(base_url: str) -> tuple[str, str]:
    """Return (access_token, workspace_id), registering the demo account if needed."""
    status, body = http_json(
        "POST",
        f"{base_url}/api/v1/auth/register",
        {
            "email": DEMO_EMAIL,
            "password": DEMO_PASSWORD,
            "display_name": DEMO_NAME,
            "organization_name": DEMO_ORG,
        },
    )
    if status == 201:
        log.info("Registered demo account %s", DEMO_EMAIL)
        token = body["access_token"]
    elif status == 409:
        log.info("Demo account already exists, logging in instead")
        status, body = http_json(
            "POST", f"{base_url}/api/v1/auth/login",
            {"email": DEMO_EMAIL, "password": DEMO_PASSWORD},
        )
        if status != 200:
            raise SystemExit(f"login failed: {status} {body}")
        token = body["access_token"]
    else:
        raise SystemExit(f"registration failed unexpectedly: {status} {body}")

    status, body = http_json("GET", f"{base_url}/api/v1/organizations", token=token)
    if status != 200:
        raise SystemExit(f"could not list organizations: {status} {body}")
    orgs = body["organizations"]
    if not orgs or not orgs[0]["workspaces"]:
        raise SystemExit("demo account has no workspace to seed")
    workspace_id = orgs[0]["workspaces"][0]["id"]
    return token, workspace_id


def upload_documents(base_url: str, token: str, workspace_id: str) -> None:
    if not DOCS_DIR.is_dir():
        raise SystemExit(f"demo documents directory not found: {DOCS_DIR}")

    files = sorted(DOCS_DIR.glob("*.md"))
    if not files:
        raise SystemExit(f"no demo documents found in {DOCS_DIR}")

    boundary = "----agentos-seed-boundary"
    for path in files:
        data = path.read_bytes()
        body = (
            f"--{boundary}\r\n"
            f'Content-Disposition: form-data; name="file"; filename="{path.name}"\r\n'
            "Content-Type: text/markdown\r\n\r\n"
        ).encode("utf-8") + data + f"\r\n--{boundary}--\r\n".encode("utf-8")

        request = urllib.request.Request(
            f"{base_url}/api/v1/uploads/documents", data=body, method="POST"
        )
        request.add_header("Content-Type", f"multipart/form-data; boundary={boundary}")
        request.add_header("Authorization", f"Bearer {token}")
        request.add_header("X-Workspace-ID", workspace_id)
        try:
            with urllib.request.urlopen(request, timeout=60) as response:
                payload = json.loads(response.read())
                status = response.status
        except urllib.error.HTTPError as exc:
            status = exc.code
            payload = json.loads(exc.read())

        if status not in (200, 201):
            log.warning("upload of %s failed: %s %s", path.name, status, payload)
            continue
        if payload.get("duplicate"):
            log.info("%-45s already indexed (unchanged content)", path.name)
        else:
            log.info("%-45s uploaded, indexing started", path.name)


def wait_for_indexing(base_url: str, token: str, workspace_id: str, timeout: float = 120.0) -> None:
    """Poll until every document version is indexed or failed, so the demo
    missions that follow search a knowledge base that is actually ready."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        status, body = http_json(
            "GET", f"{base_url}/api/v1/documents/stats", token=token, workspace=workspace_id
        )
        if status == 200:
            stats = body.get("stats", {})
            processing = stats.get("processing", 0)
            if processing == 0:
                log.info(
                    "indexing settled: %s indexed, %s failed",
                    stats.get("indexed", 0), stats.get("failed", 0),
                )
                return
            log.info("waiting for indexing: %s documents still processing", processing)
        time.sleep(3)
    log.warning("indexing did not settle within %.0fs; continuing anyway", timeout)


def enable_external_research(base_url: str, token: str, workspace_id: str) -> None:
    """Raise the workspace's server-side ceiling so the external-research demo
    mission can actually reach the research tool and, with no search provider
    configured in a default local deployment, trigger the human-in-the-loop
    approval path instead of silently running with fewer tools."""
    status, body = http_json(
        "PATCH", f"{base_url}/api/v1/workspace",
        {"allow_external_research": True, "require_approval_for_external": True},
        token=token, workspace=workspace_id,
    )
    if status != 200:
        log.warning("could not enable external research policy: %s %s", status, body)
    else:
        log.info("workspace policy updated: external research enabled, approval required")


def launch_missions(base_url: str, token: str, workspace_id: str) -> None:
    for mission in MISSIONS:
        status, body = http_json(
            "POST",
            f"{base_url}/api/v1/missions",
            {
                "objective": mission["objective"],
                "title": mission["title"],
                "allow_external_research": mission["allow_external_research"],
            },
            token=token,
            workspace=workspace_id,
        )
        if status == 201:
            log.info("launched mission: %s (id %s, status %s)",
                      mission["title"], body.get("id"), body.get("status"))
        else:
            log.warning("could not launch mission %r: %s %s", mission["title"], status, body)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--api-url",
        default=os.environ.get("AGENTOS_SEED_API_URL", "http://localhost:8080"),
        help="Base URL of the AgentOS API (default: %(default)s)",
    )
    parser.add_argument(
        "--skip-missions", action="store_true",
        help="Seed the knowledge base only, without launching demo missions.",
    )
    args = parser.parse_args()

    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")

    wait_for_api(args.api_url)
    token, workspace_id = register_or_login(args.api_url)
    log.info("seeding workspace %s", workspace_id)

    upload_documents(args.api_url, token, workspace_id)
    wait_for_indexing(args.api_url, token, workspace_id)

    if not args.skip_missions:
        enable_external_research(args.api_url, token, workspace_id)
        launch_missions(args.api_url, token, workspace_id)
    else:
        log.info("skipping demo missions (--skip-missions)")

    log.info("")
    log.info("Demo account ready:")
    log.info("  email:    %s", DEMO_EMAIL)
    log.info("  password: %s", DEMO_PASSWORD)
    log.info("Seeding complete.")


if __name__ == "__main__":
    try:
        main()
    except SystemExit as exc:
        log.error(str(exc))
        sys.exit(1)
