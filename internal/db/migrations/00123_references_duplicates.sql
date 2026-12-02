-- +goose Up
-- References: duplicates done well (docs/plans/references-folders.md, 2).
--
-- isbn: a record's ISBNs, normalised to ISBN-13 (a book has print and
-- electronic ones), derived from the record on every write as the other
-- identifiers are. A book matches another by any shared ISBN.
ALTER TABLE ref_items ADD COLUMN isbn text[] NOT NULL DEFAULT '{}';

-- The ISBNs already stored, worked out as internal/references' isbns()
-- does: every ISBN-10 or ISBN-13 in the text with a valid check digit,
-- ISBN-10 turned into its ISBN-13. A function of this session only.
-- +goose StatementBegin
CREATE FUNCTION pg_temp.ref_isbns(raw text) RETURNS text[] LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    m text[];
    d text;
    s int;
    i int;
    out text[] := '{}';
BEGIN
    IF raw IS NULL THEN
        RETURN out;
    END IF;
    FOR m IN SELECT regexp_matches(upper(raw), '[0-9][0-9 -]{8,16}[0-9X]', 'g') LOOP
        d := regexp_replace(m[1], '[^0-9X]', '', 'g');
        IF length(d) = 10 AND d ~ '^[0-9]{9}[0-9X]$' THEN
            s := 0;
            FOR i IN 1..10 LOOP
                s := s + (11 - i) * CASE WHEN substr(d, i, 1) = 'X' THEN 10 ELSE substr(d, i, 1)::int END;
            END LOOP;
            IF s % 11 <> 0 THEN
                CONTINUE;
            END IF;
            d := '978' || left(d, 9);
            s := 0;
            FOR i IN 1..12 LOOP
                s := s + CASE WHEN i % 2 = 1 THEN 1 ELSE 3 END * substr(d, i, 1)::int;
            END LOOP;
            d := d || ((10 - s % 10) % 10)::text;
        ELSIF length(d) = 13 AND d ~ '^97[89][0-9]{10}$' THEN
            s := 0;
            FOR i IN 1..13 LOOP
                s := s + CASE WHEN i % 2 = 1 THEN 1 ELSE 3 END * substr(d, i, 1)::int;
            END LOOP;
            IF s % 10 <> 0 THEN
                CONTINUE;
            END IF;
        ELSE
            CONTINUE;
        END IF;
        IF NOT d = ANY(out) THEN
            out := out || d;
        END IF;
    END LOOP;
    RETURN out;
END
$$;
-- +goose StatementEnd
UPDATE ref_items SET isbn = pg_temp.ref_isbns(csl->>'ISBN') WHERE csl ? 'ISBN';
DROP FUNCTION pg_temp.ref_isbns(text);

-- Titles with inline markup (Crossref writes <i>, <sup> into titles,
-- PubMed does not) are folded again without it, so the same paper from
-- both matches by title (derive.go, foldKey and stripMarkup).
UPDATE ref_items
SET title_key = lower(regexp_replace(normalize(regexp_replace(title, '</?(i|b|u|em|strong|sup|sub|sc|span)( [^>]*)?>', '', 'gi'), NFKD),
    '[^[:alnum:]]', '', 'g'))
WHERE title ~* '</?(i|b|u|em|strong|sup|sub|sc|span)( [^>]*)?>';

-- A merged record's key, pointing at the record it was merged into: a
-- citation in a document names records by key (the item URI), and must
-- still find its record after the merged copy leaves the trash (as
-- Zotero's dc:replaces relation does). A later merge of that record
-- moves its aliases on.
CREATE TABLE ref_item_aliases (
    library_id bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    key        text NOT NULL CHECK (key ~ '^[23456789ABCDEFGHIJKLMNPQRSTUVWXYZ]{8}$'),
    item_id    bigint NOT NULL REFERENCES ref_items (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (library_id, key)
);
CREATE INDEX ref_item_aliases_item ON ref_item_aliases (item_id);

-- Pairs of records a person said are not the same paper (Duplicates,
-- Not duplicates): such a pair is never grouped again. item_a < item_b.
CREATE TABLE ref_distinct (
    item_a     bigint NOT NULL REFERENCES ref_items (id) ON DELETE CASCADE,
    item_b     bigint NOT NULL REFERENCES ref_items (id) ON DELETE CASCADE,
    library_id bigint NOT NULL REFERENCES ref_libraries (id) ON DELETE CASCADE,
    CHECK (item_a < item_b),
    PRIMARY KEY (item_a, item_b)
);
CREATE INDEX ref_distinct_item_b ON ref_distinct (item_b);
CREATE INDEX ref_distinct_library ON ref_distinct (library_id);

-- +goose Down
DROP TABLE ref_distinct;
DROP TABLE ref_item_aliases;
ALTER TABLE ref_items DROP COLUMN isbn;
