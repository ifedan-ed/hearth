-- The PDF analyses (internal/pdfneeds), kept by content hash.

-- name: GetPDFDetection :one
SELECT * FROM pdf_detections WHERE content_hash = $1 AND version = $2;

-- name: SavePDFDetection :exec
INSERT INTO pdf_detections (content_hash, version, result, fill_count, sign_count, pages, took_ms)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (content_hash) DO UPDATE SET version = excluded.version, result = excluded.result,
    fill_count = excluded.fill_count, sign_count = excluded.sign_count, pages = excluded.pages,
    took_ms = excluded.took_ms, analysed_at = now();

-- name: PDFCountsByIDs :many
-- The badge counts of the given files that have an analysis (one query
-- for a whole folder's listing).
SELECT e.id, d.fill_count, d.sign_count
FROM fs_entries e
JOIN pdf_detections d ON d.content_hash = e.content_hash AND d.version = sqlc.arg(version)
WHERE e.id = ANY(sqlc.arg(ids)::bigint[]) AND (d.fill_count > 0 OR d.sign_count > 0);

-- name: PDFsToSignIn :many
-- One storage's files with a place to sign, newest first.
SELECT e.id
FROM pdf_detections d
JOIN fs_entries e ON e.storage_key = sqlc.arg(storage_key) AND e.content_hash = d.content_hash AND NOT e.is_dir
WHERE d.sign_count > 0 AND d.version = sqlc.arg(version)
ORDER BY e.mtime DESC
LIMIT sqlc.arg(lim);

-- name: SweepPDFDetections :execrows
-- Analyses of content no file has any more (a day old at least, so a
-- file still waiting for its hash keeps its row).
DELETE FROM pdf_detections d
WHERE d.analysed_at < now() - interval '1 day'
  AND NOT EXISTS (SELECT 1 FROM fs_entries e WHERE e.content_hash = d.content_hash);
