-- multipart_uploads.sql — sqlc query definitions for multipart upload tables.
-- Run `make generate` to regenerate internal/db/ after editing this file.

-- name: CreateMultipartUpload :one
INSERT INTO multipart_uploads (id, title, institution, source_url, rights_note, public, total_parts)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetMultipartUpload :one
SELECT * FROM multipart_uploads WHERE id = $1 LIMIT 1;

-- name: DeleteMultipartUpload :exec
DELETE FROM multipart_uploads WHERE id = $1;

-- name: RecordUploadPart :exec
INSERT INTO multipart_upload_parts (upload_id, part_number)
VALUES ($1, $2)
ON CONFLICT (upload_id, part_number) DO NOTHING;

-- name: CountReceivedParts :one
SELECT COUNT(*) FROM multipart_upload_parts WHERE upload_id = $1;
