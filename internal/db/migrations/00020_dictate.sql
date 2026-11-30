-- +goose Up
-- Dictate, voice typing (internal/dictate). The admins' one setting: the
-- speech model everyone uses unless they chose another. The default is
-- written here, so the admin screen shows the model in use rather than an
-- empty field.
CREATE TABLE dictate_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- A LiteLLM model name with mode audio_transcription.
    model      text NOT NULL DEFAULT 'groq-whisper-large-v3-turbo',
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO dictate_settings DEFAULT VALUES;

-- A person's own choices. 'instance' in model means the admins' model.
-- No row: the admins' model and English.
CREATE TABLE user_dictate (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    model      text NOT NULL DEFAULT 'instance',
    -- The spoken language, as an ISO 639-1 code (internal/dictate Languages).
    language   text NOT NULL DEFAULT 'en',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_dictate;
DROP TABLE dictate_settings;
