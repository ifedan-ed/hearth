-- Look up's dictionaries (internal/dict; migration 00090).

-- One lookup is this one statement: the keys given (the word and the
-- forms the code guesses), the headwords Wiktionary names for the word,
-- then every sense and every translation of those, the word itself
-- first (a name, "Casas" the surname, after the words: "casas" is
-- houses). Each part is a range of a primary key or dict_forms' own.
-- name: DictLookup :one
WITH keys AS (
    SELECT k FROM unnest(sqlc.arg(keys)::text[]) AS k
    UNION
    SELECT f.lemma FROM dict_forms f WHERE f.lang = ANY(sqlc.arg(langs)::text[]) AND f.form = sqlc.arg(word)::text
)
SELECT
    COALESCE((SELECT json_agg(s) FROM (
        SELECT d.lemma, d.pos, d.definition, d.examples, d.synonyms FROM dict_senses d
        WHERE sqlc.arg(senses)::boolean AND d.word IN (SELECT k FROM keys)
        ORDER BY d.word <> sqlc.arg(word)::text, d.word, d.rank LIMIT sqlc.arg(max_senses)::int) s), '[]')::jsonb AS senses,
    COALESCE((SELECT json_agg(t) FROM (
        SELECT t.lemma, t.pos, t.sense, t.words FROM dict_translations t
        WHERE t.src = ANY(sqlc.arg(srcs)::text[]) AND t.dst = sqlc.arg(dst)::text AND t.word IN (SELECT k FROM keys)
        ORDER BY t.pos = 'proper noun', t.word <> sqlc.arg(word)::text, t.word, t.src, t.rank LIMIT sqlc.arg(max_translations)::int) t), '[]')::jsonb AS translations;

-- name: DictSources :many
SELECT * FROM dict_sources ORDER BY source;

-- name: DictSetSource :exec
INSERT INTO dict_sources (source, version, sha256, entries) VALUES ($1, $2, $3, $4)
ON CONFLICT (source) DO UPDATE SET version = excluded.version, sha256 = excluded.sha256, entries = excluded.entries, imported_at = now();

-- An import replaces its own source's rows (in the import's transaction;
-- its rows then go in by COPY, internal/dict import.go).
-- name: DictClearSenses :exec
DELETE FROM dict_senses;

-- name: DictClearTranslations :exec
DELETE FROM dict_translations WHERE src = $1;

-- name: DictClearForms :exec
DELETE FROM dict_forms WHERE source = $1;

