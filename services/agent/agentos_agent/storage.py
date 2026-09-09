"""Object storage for the agent runtime.

Two directions, deliberately asymmetric.

Reading an uploaded document does *not* use this module: the control plane
mints a short-lived presigned URL for exactly one object and the runtime
fetches it over plain HTTP (`fetch_source`). The runtime therefore needs no
read credentials, and a grant expires on its own.

Writing generated artifacts does need credentials, because the runtime is the
process that produces reports and files. Those writes are confined to the
artifact key space, which the control plane then serves through its own
authorization check.

boto3 is synchronous, so every call is run on a worker thread. The alternative
— an async S3 client — would add a dependency for calls that happen a handful
of times per mission.
"""

from __future__ import annotations

import asyncio
import logging
import os
from dataclasses import dataclass
from functools import cached_property

import httpx

log = logging.getLogger(__name__)

#: Refuse anything larger than this when fetching a source document. The
#: control plane enforces the upload limit, but the runtime must not trust a
#: URL to describe its own size.
MAX_SOURCE_BYTES = 200 * 1024 * 1024


class StorageError(RuntimeError):
    """Raised when object storage cannot be reached or a key is missing."""


@dataclass(frozen=True, slots=True)
class StorageConfig:
    endpoint: str
    region: str
    bucket: str
    access_key: str
    secret_key: str

    @classmethod
    def from_env(cls) -> StorageConfig | None:
        access = os.getenv("AGENTOS_S3_ACCESS_KEY", "")
        secret = os.getenv("AGENTOS_S3_SECRET_KEY", "")
        if not access or not secret:
            return None
        return cls(
            endpoint=os.getenv("AGENTOS_S3_ENDPOINT", "http://localhost:9000"),
            region=os.getenv("AGENTOS_S3_REGION", "us-east-1"),
            bucket=os.getenv("AGENTOS_S3_BUCKET", "agentos"),
            access_key=access,
            secret_key=secret,
        )


class ObjectStorage:
    """Writes generated artifacts to S3-compatible storage."""

    def __init__(self, config: StorageConfig) -> None:
        self._config = config

    @cached_property
    def _client(self):
        import boto3
        from botocore.config import Config

        return boto3.client(
            "s3",
            endpoint_url=self._config.endpoint,
            aws_access_key_id=self._config.access_key,
            aws_secret_access_key=self._config.secret_key,
            region_name=self._config.region,
            config=Config(
                signature_version="s3v4",
                retries={"max_attempts": 3, "mode": "standard"},
                connect_timeout=10,
                read_timeout=60,
            ),
        )

    @property
    def bucket(self) -> str:
        return self._config.bucket

    async def put(self, key: str, data: bytes, content_type: str) -> None:
        def _put() -> None:
            self._client.put_object(
                Bucket=self._config.bucket, Key=key, Body=data, ContentType=content_type
            )

        try:
            await asyncio.to_thread(_put)
        except Exception as exc:  # noqa: BLE001 - provider exceptions are many and opaque
            raise StorageError(f"could not write {key}") from exc

    async def get(self, key: str) -> bytes:
        def _get() -> bytes:
            response = self._client.get_object(Bucket=self._config.bucket, Key=key)
            return response["Body"].read()

        try:
            return await asyncio.to_thread(_get)
        except Exception as exc:  # noqa: BLE001
            raise StorageError(f"could not read {key}") from exc

    async def healthy(self) -> bool:
        def _head() -> bool:
            self._client.head_bucket(Bucket=self._config.bucket)
            return True

        try:
            return await asyncio.to_thread(_head)
        except Exception:  # noqa: BLE001
            return False


async def fetch_source(url: str, *, timeout: float = 120.0) -> bytes:
    """Download an uploaded document from a presigned URL.

    The response is read in chunks against a hard ceiling rather than with
    `response.read()`, so a URL that serves far more than it advertised is cut
    off instead of exhausting this process's memory.
    """
    try:
        async with httpx.AsyncClient(timeout=timeout, follow_redirects=False) as client:
            async with client.stream("GET", url) as response:
                response.raise_for_status()
                chunks: list[bytes] = []
                total = 0
                async for chunk in response.aiter_bytes(64 * 1024):
                    total += len(chunk)
                    if total > MAX_SOURCE_BYTES:
                        raise StorageError("source document exceeds the maximum size")
                    chunks.append(chunk)
        return b"".join(chunks)
    except StorageError:
        raise
    except httpx.HTTPStatusError as exc:
        raise StorageError(
            f"source document could not be fetched (HTTP {exc.response.status_code})"
        ) from exc
    except Exception as exc:  # noqa: BLE001
        raise StorageError("source document could not be fetched") from exc
