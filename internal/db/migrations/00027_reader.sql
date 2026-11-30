-- +goose Up
-- The readers (internal/reader): EPUB and PDF reading views with progress,
-- highlights and notes, and read aloud through LiteLLM.

-- The admins' read-aloud voice: one LiteLLM model (mode audio_speech) and
-- one of its voices, used by everyone who has not chosen another. The
-- defaults are written here, so the admin screen shows what is in use.
CREATE TABLE reader_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    model      text NOT NULL DEFAULT 'openrouter-kokoro-82m-tts',
    voice      text NOT NULL DEFAULT 'af_heart',
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO reader_settings DEFAULT VALUES;

-- A person's reading choices, the same on every device. model 'instance'
-- means the admins' model and voice; with a model of their own, voice is
-- theirs too. No row: the defaults below.
CREATE TABLE user_reader (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    model      text NOT NULL DEFAULT 'instance',
    voice      text NOT NULL DEFAULT '',
    -- Playback speed, applied in the browser (the audio is the model's).
    speed      real NOT NULL DEFAULT 1 CHECK (speed BETWEEN 0.5 AND 3),
    -- The reading column: light, sepia or dark; text size in px; width.
    theme      text NOT NULL DEFAULT 'light' CHECK (theme IN ('light', 'sepia', 'dark')),
    font_size  int NOT NULL DEFAULT 18 CHECK (font_size BETWEEN 12 AND 32),
    width      text NOT NULL DEFAULT 'normal' CHECK (width IN ('narrow', 'normal', 'wide')),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Where a person is in a book or PDF they opened in the reader: the
-- Library lists these rows. position is the reader's own (an EPUB's
-- chapter and how far into it; a PDF's page and how far down it); percent
-- is through the whole file, for the Library. Removing the file removes
-- the row.
CREATE TABLE reader_progress (
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('epub', 'pdf')),
    title      text NOT NULL DEFAULT '',
    position   jsonb NOT NULL DEFAULT '{}',
    percent    real NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    opened_at  timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, file_id)
);
CREATE INDEX reader_progress_recent ON reader_progress (user_id, opened_at DESC);

-- Highlights and notes: a person's own, never written into the file and
-- never shown to anyone else. anchor says where (an EPUB's chapter and
-- text offsets; a PDF's page and the highlighted boxes); quote is the
-- text highlighted, kept so a mark can be listed and found again.
CREATE TABLE reader_marks (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    anchor     jsonb NOT NULL,
    quote      text NOT NULL DEFAULT '',
    note       text NOT NULL DEFAULT '',
    color      text NOT NULL DEFAULT 'yellow' CHECK (color IN ('yellow', 'green', 'blue', 'pink', 'purple')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reader_marks_file ON reader_marks (user_id, file_id);

-- +goose Down
DROP TABLE reader_marks;
DROP TABLE reader_progress;
DROP TABLE user_reader;
DROP TABLE reader_settings;
