"""Service-to-service signature tests."""

from __future__ import annotations

import time

import pytest

from agentos_agent.service.auth import MAX_SKEW_SECONDS, SignatureError, sign, verify

SECRET = "0123456789abcdef0123456789abcdef"


def _verify(**overrides):
    now = time.time()
    args = dict(
        secret=SECRET,
        timestamp=str(now),
        request_id="req-1",
        body=b'{"mission_id":"a"}',
    )
    args.update(overrides)
    signature = overrides.get(
        "signature",
        sign(
            secret=SECRET,
            timestamp=args["timestamp"],
            request_id=args["request_id"],
            body=args["body"],
        ),
    )
    verify(**args, signature=signature) if "signature" not in overrides else verify(**args)


def test_valid_signature_is_accepted():
    _verify()


def test_tampered_body_is_rejected():
    """Changing the payload after signing must invalidate the signature —
    otherwise an attacker could rewrite workspace_id in flight."""
    timestamp = str(time.time())
    signature = sign(
        secret=SECRET, timestamp=timestamp, request_id="req-1", body=b'{"workspace":"mine"}'
    )
    with pytest.raises(SignatureError):
        verify(
            secret=SECRET,
            signature=signature,
            timestamp=timestamp,
            request_id="req-1",
            body=b'{"workspace":"yours"}',
        )


def test_wrong_secret_is_rejected():
    timestamp = str(time.time())
    signature = sign(secret="f" * 32, timestamp=timestamp, request_id="r", body=b"{}")
    with pytest.raises(SignatureError):
        verify(
            secret=SECRET, signature=signature, timestamp=timestamp, request_id="r", body=b"{}"
        )


def test_replayed_old_request_is_rejected():
    """A captured request must stop working once it ages out."""
    stale = str(time.time() - MAX_SKEW_SECONDS - 60)
    signature = sign(secret=SECRET, timestamp=stale, request_id="r", body=b"{}")
    with pytest.raises(SignatureError, match="window"):
        verify(
            secret=SECRET, signature=signature, timestamp=stale, request_id="r", body=b"{}"
        )


def test_future_timestamp_is_rejected():
    ahead = str(time.time() + MAX_SKEW_SECONDS + 60)
    signature = sign(secret=SECRET, timestamp=ahead, request_id="r", body=b"{}")
    with pytest.raises(SignatureError):
        verify(
            secret=SECRET, signature=signature, timestamp=ahead, request_id="r", body=b"{}"
        )


def test_missing_headers_are_rejected():
    for missing in ({"signature": ""}, {"timestamp": ""}, {"request_id": ""}):
        args = dict(secret=SECRET, signature="x", timestamp="1", request_id="r", body=b"{}")
        args.update(missing)
        with pytest.raises(SignatureError):
            verify(**args)


def test_malformed_timestamp_is_rejected():
    with pytest.raises(SignatureError, match="malformed"):
        verify(
            secret=SECRET, signature="x", timestamp="not-a-number", request_id="r", body=b"{}"
        )


def test_field_boundaries_cannot_be_shifted():
    """Concatenation must not allow one field to absorb another's content."""
    a = sign(secret=SECRET, timestamp="1", request_id="ab", body=b"c")
    b = sign(secret=SECRET, timestamp="1", request_id="a", body=b"bc")
    assert a != b
