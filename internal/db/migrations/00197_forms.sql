-- +goose Up
-- Forms (internal/forms; docs/plans/phase-8a.md, section 4): a form is a
-- set of questions over one of its owner's tables (internal/tables), and
-- every answer is a row of that table, so filters, sorts, export and the
-- Copilot over answers are Tables'. Who manages a form is who manages its
-- table (the table's acl scope); who may answer is the form's audience.
CREATE TABLE forms (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- The answers' table, a person's table (its owner is the form's).
    -- Deleting the table deletes the form: a form without its table has
    -- nowhere to put an answer.
    table_id        bigint NOT NULL UNIQUE REFERENCES tbl_tables (id) ON DELETE CASCADE,
    -- The form's address, /p/f/<token>: the same for every audience, so
    -- a link already sent keeps working when the owner narrows who may
    -- answer. While anyone may answer, a public link (public_links, kind
    -- form) carries the same token and the sharing policy.
    token           text NOT NULL UNIQUE CHECK (length(token) BETWEEN 16 AND 64),
    title           text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description     text NOT NULL DEFAULT '' CHECK (length(description) <= 5000),
    -- The questions in sections, checked whole on save (forms body.go):
    -- each question names its column of the table by id.
    body            jsonb NOT NULL DEFAULT '{"sections":[]}',
    state           text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'open', 'closed')),
    -- anyone: whoever has the link; signed_in: every member (not
    -- guests); people: those given a grant in answer_scope.
    audience        text NOT NULL DEFAULT 'signed_in' CHECK (audience IN ('anyone', 'signed_in', 'people')),
    answer_scope_id bigint REFERENCES acl_scopes (id) ON DELETE SET NULL,
    opens_at        timestamptz,
    closes_at       timestamptz,
    max_answers     integer CHECK (max_answers > 0),
    -- Signed-in forms only: one answer each, and changing one's own.
    one_each        boolean NOT NULL DEFAULT false,
    allow_edit      boolean NOT NULL DEFAULT false,
    -- Each answer is mailed to the owner as well as notified.
    notify_mail     boolean NOT NULL DEFAULT false,
    thanks          text NOT NULL DEFAULT '' CHECK (length(thanks) <= 2000),
    -- The folder of uploaded files in the owner's Files (an fs_entries
    -- id; no foreign key: Files' lock order). Made at the first upload.
    folder_id       bigint,
    version         integer NOT NULL DEFAULT 1,
    created_at      timestamptz NOT NULL DEFAULT now(),
    modified_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX forms_answer_scope ON forms (answer_scope_id) WHERE answer_scope_id IS NOT NULL;

-- What an answer carries beyond its row: the form and, on a signed-in
-- form, who answered (NULL on a form anyone answers: nothing names the
-- person). Deleting the row in Tables deletes the answer.
CREATE TABLE form_answers (
    row_id        bigint PRIMARY KEY REFERENCES tbl_rows (id) ON DELETE CASCADE,
    form_id       bigint NOT NULL REFERENCES forms (id) ON DELETE CASCADE,
    respondent_id bigint REFERENCES users (id) ON DELETE SET NULL,
    submitted_at  timestamptz NOT NULL DEFAULT now(),
    edited_at     timestamptz
);
CREATE INDEX form_answers_form ON form_answers (form_id, submitted_at);
CREATE INDEX form_answers_respondent ON form_answers (respondent_id, form_id) WHERE respondent_id IS NOT NULL;

-- A form's public link and its "who may answer" scope name the form
-- without a key, so they go with it here, whichever way the form goes:
-- deleted in Forms, or with its table in Tables, or with its owner.
-- +goose StatementBegin
CREATE FUNCTION forms_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM public_links WHERE kind = 'form' AND target_id = OLD.id;
    IF OLD.answer_scope_id IS NOT NULL THEN
        DELETE FROM acl_scopes WHERE id = OLD.answer_scope_id;
    END IF;
    RETURN OLD;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER forms_gone AFTER DELETE ON forms FOR EACH ROW EXECUTE FUNCTION forms_gone();

-- +goose Down
-- The forms' public links name forms without a key: they go too.
DELETE FROM public_links WHERE kind = 'form';
DROP TABLE form_answers;
DROP TABLE forms;
DROP FUNCTION forms_gone();
