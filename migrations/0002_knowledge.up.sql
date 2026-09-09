-- Knowledge base: documents, versions, structural units, chunks and vectors.

CREATE TYPE document_status AS ENUM (
    'pending', 'parsing', 'chunking', 'embedding', 'indexed', 'failed'
);

CREATE TABLE documents (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    filename        TEXT        NOT NULL,
    mime_type       TEXT        NOT NULL,
    source_type     TEXT        NOT NULL DEFAULT 'upload',
    created_by      UUID        REFERENCES users(id) ON DELETE SET NULL,
    deleted_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_documents_workspace ON documents (workspace_id, created_at DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX idx_documents_org ON documents (organization_id);

-- Re-uploading a file creates a new version rather than mutating provenance:
-- existing evidence keeps pointing at the version it was actually drawn from.
CREATE TABLE document_versions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    document_id     UUID        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    version         INTEGER     NOT NULL,
    content_hash    BYTEA       NOT NULL,
    size_bytes      BIGINT      NOT NULL,
    storage_key     TEXT        NOT NULL,
    status          document_status NOT NULL DEFAULT 'pending',
    status_detail   TEXT,
    page_count      INTEGER,
    parser          TEXT,
    ocr_applied     BOOLEAN     NOT NULL DEFAULT FALSE,
    metadata        JSONB       NOT NULL DEFAULT '{}'::jsonb,
    indexed_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (document_id, version)
);
-- Duplicate-upload detection is scoped to the workspace, never global:
-- one tenant must not learn what another tenant has stored.
CREATE UNIQUE INDEX uq_docver_hash_workspace
    ON document_versions (workspace_id, content_hash);
CREATE INDEX idx_docver_status ON document_versions (status)
    WHERE status <> 'indexed';

CREATE TABLE document_pages (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    document_version_id UUID        NOT NULL REFERENCES document_versions(id) ON DELETE CASCADE,
    page_number         INTEGER     NOT NULL,
    text                TEXT        NOT NULL,
    ocr_applied         BOOLEAN     NOT NULL DEFAULT FALSE,
    UNIQUE (document_version_id, page_number)
);

CREATE TABLE document_chunks (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id     UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id        UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    document_id         UUID        NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    document_version_id UUID        NOT NULL REFERENCES document_versions(id) ON DELETE CASCADE,
    chunk_index         INTEGER     NOT NULL,
    content             TEXT        NOT NULL,
    token_count         INTEGER     NOT NULL,
    page_start          INTEGER,
    page_end            INTEGER,
    heading_path        TEXT[]      NOT NULL DEFAULT '{}',
    section             TEXT,
    kind                TEXT        NOT NULL DEFAULT 'prose',
    metadata            JSONB       NOT NULL DEFAULT '{}'::jsonb,
    -- Lexical half of hybrid retrieval. Generated so it can never drift
    -- out of sync with the content it indexes.
    tsv                 TSVECTOR GENERATED ALWAYS AS (to_tsvector('english', content)) STORED,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (document_version_id, chunk_index)
);
CREATE INDEX idx_chunks_tsv ON document_chunks USING GIN (tsv);
CREATE INDEX idx_chunks_workspace ON document_chunks (workspace_id);
CREATE INDEX idx_chunks_docver ON document_chunks (document_version_id);

-- Embeddings live in their own table keyed by model, so re-indexing under a
-- new embedding model is additive and reversible instead of destructive.
CREATE TABLE chunk_embeddings (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    chunk_id        UUID        NOT NULL REFERENCES document_chunks(id) ON DELETE CASCADE,
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    model           TEXT        NOT NULL,
    dimensions      INTEGER     NOT NULL,
    embedding       VECTOR(1536) NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (chunk_id, model)
);
CREATE INDEX idx_chunk_emb_hnsw ON chunk_embeddings
    USING hnsw (embedding vector_cosine_ops) WITH (m = 16, ef_construction = 64);
CREATE INDEX idx_chunk_emb_workspace ON chunk_embeddings (workspace_id, model);
