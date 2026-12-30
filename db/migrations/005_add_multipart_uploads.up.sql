CREATE TABLE multipart_uploads (
    id           TEXT        PRIMARY KEY,
    title        TEXT        NOT NULL,
    institution  TEXT        NOT NULL DEFAULT '',
    source_url   TEXT        NOT NULL DEFAULT '',
    rights_note  TEXT        NOT NULL DEFAULT '',
    public       BOOLEAN     NOT NULL DEFAULT TRUE,
    total_parts  INTEGER     NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE multipart_upload_parts (
    upload_id   TEXT        NOT NULL REFERENCES multipart_uploads(id) ON DELETE CASCADE,
    part_number INTEGER     NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (upload_id, part_number)
);
