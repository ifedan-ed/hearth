-- Administration, System (internal/sysinfo): read while an admin has the
-- page open, at most every 10 s, and cached a few seconds there; none is
-- on a request's path. The database's own figures (pg_stat_activity,
-- pg_stat_statements) are read in internal/sysinfo db.go: sqlc does not
-- know Postgres' catalogue views.

-- What Hearth holds: enabled accounts, files (not folders) and the bytes
-- in people's files, team spaces and libraries (as the weekly summary
-- counts storage), shares with people, groups, teams, by mail and to
-- other servers, and public links (files' and Spaces', Tables' and
-- Forms'). Cached for a minute (sysinfo totalsEvery): the files count
-- reads every entry.
-- name: SysTotals :one
SELECT (SELECT count(*) FROM users WHERE disabled_at IS NULL)::bigint AS accounts,
       (SELECT count(*) FROM fs_entries WHERE NOT is_dir
            AND (storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%'))::bigint AS files,
       (SELECT coalesce(sum(size), 0) FROM fs_entries WHERE path = ''
            AND (storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%'))::bigint AS storage_bytes,
       (SELECT count(*) FROM shares WHERE share_type <> 'link')::bigint AS shares,
       ((SELECT count(*) FROM shares WHERE share_type = 'link') + (SELECT count(*) FROM public_links))::bigint AS links;
