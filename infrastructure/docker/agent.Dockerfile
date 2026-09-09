# AgentOS agent runtime (Python): Deep Agents, agentic RAG and ingestion.
#
# The runtime image carries system dependencies the pure-Python stack cannot
# provide: Tesseract for OCR of scanned PDFs, and Poppler for the PDF-to-image
# rasterisation that OCR needs. Installing them here is what makes "upload a
# scanned contract" work on a fresh server with only Docker installed.

# ------------------------------------------------------------------ build
FROM python:3.12-slim-bookworm AS build

ENV PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PIP_NO_CACHE_DIR=1 \
    PYTHONDONTWRITEBYTECODE=1

# build-essential is needed by a handful of wheels that still compile on
# uncommon platforms; it stays in the build stage and never ships.
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /build
RUN python -m venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

# Pinned requirements first: a source change must not re-resolve the whole
# dependency graph.
COPY services/agent/requirements.lock.txt ./
RUN pip install --require-virtualenv -r requirements.lock.txt

COPY services/agent/pyproject.toml ./
COPY services/agent/agentos_agent ./agentos_agent
RUN pip install --require-virtualenv --no-deps .

# ---------------------------------------------------------------- runtime
FROM python:3.12-slim-bookworm AS runtime

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PATH="/opt/venv/bin:$PATH"

# tesseract-ocr + language data: the OCR fallback for scanned PDFs.
# poppler-utils: pdf2image rasterises pages through pdftoppm.
# libgomp1: required by some numeric wheels at import time.
# curl: the container healthcheck.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      tesseract-ocr \
      tesseract-ocr-eng \
      tesseract-ocr-fra \
      poppler-utils \
      libgomp1 \
      curl \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --uid 10001 --shell /usr/sbin/nologin agentos

COPY --from=build /opt/venv /opt/venv
COPY services/agent/agentos_agent /app/agentos_agent
COPY services/agent/evaluation /app/evaluation
COPY migrations /app/migrations

WORKDIR /app
USER agentos

ENV AGENTOS_AGENT_PORT=8090
EXPOSE 8090

HEALTHCHECK --interval=15s --timeout=5s --start-period=45s --retries=5 \
    CMD curl -fsS http://127.0.0.1:8090/healthz || exit 1

# One worker: mission execution is asynchronous and holds in-process state
# (running tasks, the checkpointer connection). Scaling happens by adding
# replicas, which the durable checkpointer supports, not by forking workers
# that would each hold a different half of the picture.
CMD ["uvicorn", "agentos_agent.service.app:create_app", \
     "--factory", "--host", "0.0.0.0", "--port", "8090", \
     "--timeout-keep-alive", "75", "--no-access-log"]
