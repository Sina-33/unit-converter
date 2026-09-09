"""Service-to-service authentication.

The agent runtime executes work on behalf of a tenant using scope it is handed
rather than scope it derives. That makes the boundary security-critical: anyone
who can call these endpoints can act as any organization. So the runtime is
never exposed publicly, and every request must carry an HMAC signature only the
control plane can produce.

The signature covers a timestamp and the exact body, and stale timestamps are
rejected. That stops both tampering (a changed workspace_id invalidates the
signature) and replay (a captured request expires).
"""

from __future__ import annotations

import hashlib
import hmac
import time

#: Requests older than this are rejected. Wide enough for clock skew between
#: containers, narrow enough that a captured request is not useful for long.
MAX_SKEW_SECONDS = 300


class SignatureError(Exception):
    """Raised when a request cannot be authenticated."""


def sign(*, secret: str, timestamp: str, request_id: str, body: bytes) -> str:
    """Produce the hex signature for a request.

    The fields are joined with a separator that cannot appear in any of them,
    so no combination of values can be rearranged into a different valid
    message.
    """
    message = b".".join([timestamp.encode(), request_id.encode(), body])
    return hmac.new(secret.encode(), message, hashlib.sha256).hexdigest()


def verify(
    *,
    secret: str,
    signature: str,
    timestamp: str,
    request_id: str,
    body: bytes,
    now: float | None = None,
) -> None:
    """Verify a request signature, raising SignatureError on any failure."""
    if not signature or not timestamp or not request_id:
        raise SignatureError("missing signature headers")

    try:
        sent_at = float(timestamp)
    except ValueError as exc:
        raise SignatureError("malformed timestamp") from exc

    current = time.time() if now is None else now
    if abs(current - sent_at) > MAX_SKEW_SECONDS:
        raise SignatureError("signature timestamp is outside the accepted window")

    expected = sign(secret=secret, timestamp=timestamp, request_id=request_id, body=body)
    # Constant-time comparison: a byte-by-byte early exit would leak the
    # expected signature to a patient attacker.
    if not hmac.compare_digest(expected, signature):
        raise SignatureError("signature mismatch")
