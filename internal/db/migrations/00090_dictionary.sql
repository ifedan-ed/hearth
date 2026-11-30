-- +goose Up
-- Look up in the reader (internal/dict): definitions from Open English
-- WordNet and words in other languages from Wiktionary (kaikki.org's
-- extracts), imported once by `hearth dict import` and read by one
-- indexed statement per lookup. The tables hold published dictionaries,
-- nobody's data; an import replaces its own source's rows whole.

-- What was imported: one row per source, with the file's SHA-256, so
-- Administration and `hearth dict show` say which edition is in use.
CREATE TABLE dict_sources (
    source      text PRIMARY KEY CHECK (source IN ('wordnet', 'wiktionary-en', 'wiktionary-es', 'wiktionary-fr')),
    version     text NOT NULL,
    sha256      text NOT NULL,
    entries     bigint NOT NULL,
    imported_at timestamptz NOT NULL DEFAULT now()
);

-- English definitions: one row per sense of a word, in WordNet's order
-- (rank: the word's entries in file order, each entry's senses by how
-- often they are met). word is the key (dict.Key: lower case, NFC, one
-- space between words); lemma is the headword as written ("Paris").
CREATE TABLE dict_senses (
    word       text COLLATE "C" NOT NULL,
    rank       int NOT NULL,
    lemma      text NOT NULL,
    pos        text NOT NULL,
    definition text NOT NULL,
    examples   text[] NOT NULL,
    synonyms   text[] NOT NULL,
    PRIMARY KEY (word, rank)
);

-- Words in another language: from English (the English entries'
-- translation tables, grouped by the sense they translate) and into
-- English (the Spanish and French entries' English glosses).
CREATE TABLE dict_translations (
    src   text NOT NULL CHECK (src IN ('en', 'es', 'fr')),
    dst   text NOT NULL CHECK (dst IN ('en', 'es', 'fr')),
    word  text COLLATE "C" NOT NULL,
    rank  int NOT NULL,
    lemma text NOT NULL,
    pos   text NOT NULL,
    sense text NOT NULL,
    words text[] NOT NULL,
    PRIMARY KEY (src, dst, word, rank)
);

-- Inflected forms to their headwords ("ran" to "run", "casas" to
-- "casa"), from WordNet's irregular forms and Wiktionary's form-of
-- entries and inflection tables. source says whose rows they are, so
-- one import replaces only its own (a scan of the table, once per
-- import). Two million rows on Wiktionary's 2026 extracts, so the one
-- index is the lookup's, (lang, form) with the headword for an
-- index-only scan, and no key: the import writes each pair once.
CREATE TABLE dict_forms (
    lang   text NOT NULL CHECK (lang IN ('en', 'es', 'fr')),
    form   text COLLATE "C" NOT NULL,
    lemma  text COLLATE "C" NOT NULL,
    source text NOT NULL CHECK (source IN ('wordnet', 'wiktionary-en', 'wiktionary-es', 'wiktionary-fr'))
);
CREATE INDEX dict_forms_form ON dict_forms (lang, form, lemma);

-- The language Look up translates into last, the same on every device.
ALTER TABLE user_reader ADD COLUMN translate_to text NOT NULL DEFAULT 'es' CHECK (translate_to IN ('es', 'fr', 'en'));

-- +goose Down
ALTER TABLE user_reader DROP COLUMN translate_to;
DROP TABLE dict_forms;
DROP TABLE dict_translations;
DROP TABLE dict_senses;
DROP TABLE dict_sources;
