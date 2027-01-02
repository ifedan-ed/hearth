-- The Copilot's chats as trees (internal/copilot, tree.go; migration 45).
-- A question follows a run (parent_run); a run answers a question
-- (prompt_id); the chat keeps the run shown (leaf_run).

-- A first question: the chat, the question, its run (shown, and the chat
-- held for the turn) and the drafts attached to it, in one statement so
-- the first token waits for one round trip, and a send retried with the
-- same key fails as a whole (copilot_messages_send_key) with nothing
-- left behind.
-- name: StartCopilotChat :one
WITH c AS (
    INSERT INTO copilot_chats (user_id, title, busy_until, leaf_run, folder_id)
    VALUES (@user_id, @title, @busy_until, nextval(pg_get_serial_sequence('copilot_runs', 'id')), sqlc.narg(folder_id))
    RETURNING *
), m AS (
    INSERT INTO copilot_messages (chat_id, role, content, tool_calls, send_key)
    SELECT c.id, 'user', @content, '[]', sqlc.narg(send_key) FROM c RETURNING id
), r AS (
    INSERT INTO copilot_runs (id, chat_id, prompt_id, model) SELECT c.leaf_run, c.id, m.id, @model FROM c, m RETURNING id
), a AS (
    UPDATE copilot_attachments SET message_id = m.id FROM m
    WHERE copilot_attachments.id = ANY(@attachments::bigint[]) AND copilot_attachments.user_id = @user_id
      AND copilot_attachments.message_id IS NULL
    RETURNING copilot_attachments.id
)
SELECT c.*, m.id AS message_id, (SELECT count(*) FROM a)::int AS attached FROM c, m;

-- A question in a chat the person owns, unless a turn holds it: the hold,
-- the actions still waiting passed over (the person wrote again; each
-- gets its answer so the model's calls are all answered, and its run is
-- done), the question after the run it follows (the one named, a version
-- beside the question edited, the newest answer at or below the one the
-- device last showed (seen: another device may have asked meanwhile), or
-- the one shown), its run (shown) and its attachments; follows is the run
-- the question went after. Nothing happens when a named run or question
-- is not this chat's: no row comes back (as when the chat is not theirs
-- or is busy).
-- name: ContinueCopilotChat :one
WITH RECURSIVE d(id) AS (
    -- seen and the runs below it, on every branch (none without seen).
    SELECT sqlc.narg(seen)::bigint
    UNION ALL
    SELECT r.id FROM d
    JOIN copilot_messages q ON q.chat_id = @id AND q.parent_run = d.id AND q.role = 'user'
    JOIN copilot_runs r ON r.prompt_id = q.id
), c AS (
    UPDATE copilot_chats ch SET busy_until = @busy_until, updated_at = now(),
        leaf_run = nextval(pg_get_serial_sequence('copilot_runs', 'id'))
    WHERE ch.id = @id AND ch.user_id = @user_id AND (ch.busy_until IS NULL OR ch.busy_until < now())
      AND (sqlc.narg(after)::bigint IS NULL OR EXISTS (SELECT 1 FROM copilot_runs x WHERE x.id = sqlc.narg(after)::bigint AND x.chat_id = ch.id))
      AND (sqlc.narg(edit)::bigint IS NULL OR EXISTS (SELECT 1 FROM copilot_messages x WHERE x.id = sqlc.narg(edit)::bigint AND x.chat_id = ch.id AND x.role = 'user'))
      AND (sqlc.narg(seen)::bigint IS NULL OR EXISTS (SELECT 1 FROM copilot_runs x WHERE x.id = sqlc.narg(seen)::bigint AND x.chat_id = ch.id))
    RETURNING ch.*
), p AS (
    UPDATE copilot_actions x SET state = 'declined', result = 'passed over', decided_at = now()
    FROM c WHERE x.chat_id = c.id AND x.state = 'pending'
    RETURNING x.run_id, x.tool_call_id, x.tool
), pm AS (
    INSERT INTO copilot_messages (chat_id, run_id, role, content, tool_calls, tool_call_id, tool_name, note)
    SELECT c.id, p.run_id, 'tool', 'The person did not confirm this and wrote again instead; nothing was done.', '[]', p.tool_call_id, p.tool, 'passed over'
    FROM c, p
), pr AS (
    UPDATE copilot_runs x SET state = 'done', finished_at = now()
    WHERE x.id IN (SELECT run_id FROM p) AND x.state = 'waiting'
), m AS (
    INSERT INTO copilot_messages (chat_id, role, content, tool_calls, send_key, parent_run)
    SELECT c.id, 'user', @content, '[]', sqlc.narg(send_key),
           CASE WHEN sqlc.narg(edit)::bigint IS NOT NULL THEN (SELECT e.parent_run FROM copilot_messages e WHERE e.id = sqlc.narg(edit)::bigint)
                WHEN sqlc.narg(after)::bigint IS NOT NULL THEN sqlc.narg(after)::bigint
                -- The chat's shown answer when it is at or below seen (the
                -- usual case: seen is it), else the newest run below seen
                -- (a run's answers come after it, so the newest has none:
                -- the end of a branch).
                WHEN sqlc.narg(seen)::bigint IS NOT NULL THEN (
                    SELECT CASE WHEN o.leaf_run IN (SELECT id FROM d) THEN o.leaf_run ELSE (SELECT max(id) FROM d) END
                    FROM copilot_chats o WHERE o.id = c.id)
                ELSE (SELECT o.leaf_run FROM copilot_chats o WHERE o.id = c.id) END
    FROM c RETURNING id, parent_run
), r AS (
    INSERT INTO copilot_runs (id, chat_id, prompt_id, model) SELECT c.leaf_run, c.id, m.id, @model FROM c, m RETURNING id
), a AS (
    UPDATE copilot_attachments SET message_id = m.id FROM m
    WHERE copilot_attachments.id = ANY(@attachments::bigint[]) AND copilot_attachments.user_id = @user_id
      AND copilot_attachments.message_id IS NULL
    RETURNING copilot_attachments.id
)
SELECT c.*, m.id AS message_id, m.parent_run AS follows, (SELECT count(*) FROM a)::int AS attached FROM c, m;

-- Another answer to a question of the chat (regenerate, perhaps with
-- another model): the hold, the actions still waiting passed over as for
-- a new question, and a new run on the question, shown.
-- name: RegenerateCopilotRun :one
WITH c AS (
    UPDATE copilot_chats ch SET busy_until = @busy_until, updated_at = now(),
        leaf_run = nextval(pg_get_serial_sequence('copilot_runs', 'id'))
    WHERE ch.id = @id AND ch.user_id = @user_id AND (ch.busy_until IS NULL OR ch.busy_until < now())
      AND EXISTS (SELECT 1 FROM copilot_messages x WHERE x.id = @prompt AND x.chat_id = ch.id AND x.role = 'user')
    RETURNING ch.*
), p AS (
    UPDATE copilot_actions x SET state = 'declined', result = 'passed over', decided_at = now()
    FROM c WHERE x.chat_id = c.id AND x.state = 'pending'
    RETURNING x.run_id, x.tool_call_id, x.tool
), pm AS (
    INSERT INTO copilot_messages (chat_id, run_id, role, content, tool_calls, tool_call_id, tool_name, note)
    SELECT c.id, p.run_id, 'tool', 'The person did not confirm this and asked for another answer instead; nothing was done.', '[]', p.tool_call_id, p.tool, 'passed over'
    FROM c, p
), pr AS (
    UPDATE copilot_runs x SET state = 'done', finished_at = now()
    WHERE x.id IN (SELECT run_id FROM p) AND x.state = 'waiting'
), r AS (
    INSERT INTO copilot_runs (id, chat_id, prompt_id, model) SELECT c.leaf_run, c.id, @prompt, @model FROM c RETURNING id
)
SELECT c.* FROM c, r;

-- The turn of a run goes on after the person decided an action: the hold,
-- the run shown and running again. Only while the action still waits: read
-- with the hold taken, so a decision made twice runs it once.
-- name: ResumeCopilotRun :one
WITH c AS (
    UPDATE copilot_chats ch SET busy_until = @busy_until, updated_at = now(), leaf_run = @run::bigint
    WHERE ch.id = @id AND ch.user_id = @user_id AND (ch.busy_until IS NULL OR ch.busy_until < now())
      AND EXISTS (SELECT 1 FROM copilot_runs x WHERE x.id = @run::bigint AND x.chat_id = ch.id)
      AND EXISTS (SELECT 1 FROM copilot_actions x WHERE x.id = @action AND x.run_id = @run::bigint AND x.state = 'pending')
    RETURNING ch.*
), r AS (
    UPDATE copilot_runs x SET state = 'running', finished_at = NULL FROM c WHERE x.id = @run::bigint RETURNING x.id
)
SELECT c.* FROM c, r;

-- A run that ended early goes on from its stored messages (Continue,
-- docs/plans/copilot-always-answers.md): the hold, the run shown and
-- running again. Only a run no question follows yet, that stopped, failed,
-- answered at a limit (unfinished) or broke off running (its hold ran
-- out); never one waiting for the person's decision. What it had proposed
-- and nobody decided is passed over as for a new question, so the model
-- does not propose it beside a card that can still be confirmed.
-- name: ContinueCopilotRun :one
WITH c AS (
    UPDATE copilot_chats ch SET busy_until = @busy_until, updated_at = now(), leaf_run = @run::bigint
    WHERE ch.id = @id AND ch.user_id = @user_id AND (ch.busy_until IS NULL OR ch.busy_until < now())
      AND EXISTS (SELECT 1 FROM copilot_runs x WHERE x.id = @run::bigint AND x.chat_id = ch.id
          AND (x.state IN ('stopped', 'failed', 'running') OR (x.state = 'done' AND x.unfinished <> '')))
      AND NOT EXISTS (SELECT 1 FROM copilot_messages q WHERE q.chat_id = ch.id AND q.parent_run = @run::bigint)
    RETURNING ch.*
), p AS (
    UPDATE copilot_actions x SET state = 'declined', result = 'passed over', decided_at = now()
    FROM c WHERE x.run_id = @run::bigint AND x.state = 'pending'
    RETURNING x.tool_call_id, x.tool
), pm AS (
    INSERT INTO copilot_messages (chat_id, run_id, role, content, tool_calls, tool_call_id, tool_name, note)
    SELECT c.id, @run::bigint, 'tool', 'The person did not confirm this and had the answer go on instead; nothing was done.', '[]', p.tool_call_id, p.tool, 'passed over'
    FROM c, p
), r AS (
    UPDATE copilot_runs x SET state = 'running', unfinished = '', error = '', finished_at = NULL FROM c WHERE x.id = @run::bigint RETURNING x.id
)
SELECT c.* FROM c, r;

-- A run's figures once it ends (or stops to wait for the person).
-- name: FinishCopilotRun :exec
UPDATE copilot_runs SET state = @state, error = @error, unfinished = @unfinished, first_ms = coalesce(first_ms, sqlc.narg(first_ms)), took_ms = coalesce(took_ms, 0) + @took_ms::int,
    steps = steps + @steps, tokens_in = tokens_in + @tokens_in, tokens_out = tokens_out + @tokens_out,
    cost = CASE WHEN sqlc.narg(cost)::double precision IS NULL THEN cost ELSE coalesce(cost, 0) + sqlc.narg(cost)::double precision END,
    finished_at = now()
WHERE id = @id;

-- name: AddCopilotMessage :one
INSERT INTO copilot_messages (chat_id, run_id, role, content, reasoning, tool_calls, tool_call_id, tool_name, note, model, first_ms, view, pictures, page_pictures)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, coalesce(sqlc.narg(pictures)::bigint[], '{}'), coalesce(sqlc.narg(page_pictures)::text[], '{}')) RETURNING *;

-- The branch ending at a run, as the model reads it: from the first
-- question down, each question followed by its run's messages in order,
-- with how many files each question has attached (so the attachments are
-- read only when there are some) and the files a tool showed the model as
-- pictures (view_picture), and the pictures on PDF pages (page_pictures).
-- name: CopilotPath :many
WITH RECURSIVE path AS (
    SELECT r.id AS run, r.prompt_id AS prompt, 0 AS depth FROM copilot_runs r WHERE r.id = @run::bigint
    UNION ALL
    SELECT pr.id, pr.prompt_id, path.depth + 1
    FROM path JOIN copilot_messages q ON q.id = path.prompt JOIN copilot_runs pr ON pr.id = q.parent_run
)
SELECT m.id, m.run_id, m.role, m.content, m.reasoning, m.tool_calls, m.tool_call_id, m.tool_name, m.note, m.pictures, m.page_pictures,
       path.depth::int AS depth,
       (SELECT count(*) FROM copilot_attachments a WHERE a.message_id = m.id)::int AS attached
FROM path JOIN copilot_messages m ON m.id = path.prompt OR m.run_id = path.run
ORDER BY path.depth DESC, m.run_id IS NOT NULL, m.id;

-- A chat's shape, without any text: every run with the question it
-- answers and the run that question follows. Small rows; the tree, the
-- branch shown and the versions of each question are worked out from it.
-- name: CopilotTree :many
SELECT r.id, r.prompt_id, q.parent_run, r.model, r.state, r.error, r.unfinished, r.first_ms, r.took_ms, r.steps,
       r.tokens_in, r.tokens_out, r.cost, r.created_at
FROM copilot_runs r JOIN copilot_messages q ON q.id = r.prompt_id
WHERE r.chat_id = $1
ORDER BY r.id;

-- The messages of some turns of a branch: the questions named and the
-- runs named.
-- name: CopilotTurnMessages :many
SELECT * FROM copilot_messages
WHERE chat_id = @chat_id AND (id = ANY(@prompts::bigint[]) OR run_id = ANY(@runs::bigint[]))
ORDER BY id;

-- name: SetCopilotLeaf :execrows
UPDATE copilot_chats c SET leaf_run = @run::bigint WHERE c.id = @chat::bigint AND c.user_id = @owner::bigint
  AND EXISTS (SELECT 1 FROM copilot_runs x WHERE x.id = @run::bigint AND x.chat_id = c.id);

-- A run still answering in a chat (the one a stop ends).
-- name: RunningCopilotRuns :many
SELECT id FROM copilot_runs WHERE chat_id = $1 AND state = 'running';

-- name: GetCopilotChat :one
SELECT * FROM copilot_chats WHERE id = $1 AND user_id = $2;

-- name: GetSharedCopilotChat :one
SELECT * FROM copilot_chats WHERE share_token = $1;

-- A person's chats, newest first, a page at a time (before: the last
-- one of the page before, by its time and id), narrowed by folder (0:
-- in none), pinned and archived.
-- name: ListCopilotChats :many
SELECT * FROM copilot_chats
WHERE user_id = @user_id AND archived = @archived
  AND (NOT @in_folder::boolean OR folder_id IS NOT DISTINCT FROM sqlc.narg(folder_id)::bigint)
  AND (sqlc.narg(pinned)::boolean IS NULL OR pinned = sqlc.narg(pinned)::boolean)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (updated_at, id) < (sqlc.narg(before_at)::timestamptz, @before_id::bigint))
ORDER BY updated_at DESC, id DESC
LIMIT @lim;

-- A person's chats found by words: in their titles, or in what they asked
-- and what was answered (on any branch), newest first and paged as the
-- list is. hit is the newest message that matched (0: the title did).
-- name: SearchCopilotChats :many
WITH hits AS (
    SELECT m.chat_id, max(m.id) AS hit
    FROM copilot_messages m JOIN copilot_chats c ON c.id = m.chat_id
    WHERE c.user_id = @user_id AND m.role IN ('user', 'assistant')
      AND to_tsvector('simple', m.content) @@ to_tsquery('simple', @query::text)
    GROUP BY m.chat_id
)
SELECT c.*, coalesce(h.hit, 0)::bigint AS hit
FROM copilot_chats c LEFT JOIN hits h ON h.chat_id = c.id
WHERE c.user_id = @user_id AND c.archived = @archived
  AND (h.hit IS NOT NULL OR c.title ILIKE '%' || @title_like::text || '%' ESCAPE '\')
  AND (NOT @in_folder::boolean OR c.folder_id IS NOT DISTINCT FROM sqlc.narg(folder_id)::bigint)
  AND (sqlc.narg(pinned)::boolean IS NULL OR c.pinned = sqlc.narg(pinned)::boolean)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (c.updated_at, c.id) < (sqlc.narg(before_at)::timestamptz, @before_id::bigint))
ORDER BY c.updated_at DESC, c.id DESC
LIMIT @lim;

-- The words around a search's match in the messages found, for the list.
-- name: CopilotSnippets :many
SELECT id, ts_headline('simple', content, to_tsquery('simple', @query::text),
       'StartSel=<<, StopSel=>>, MaxWords=18, MinWords=6, MaxFragments=1, FragmentDelimiter=" ... "')::text AS snippet
FROM copilot_messages WHERE id = ANY(@ids::bigint[]);

-- A chat's title, folder, pin and archive, each changed only when given.
-- name: PatchCopilotChat :execrows
UPDATE copilot_chats SET
    title = coalesce(sqlc.narg(title), title),
    title_auto = title_auto AND sqlc.narg(title)::text IS NULL,
    folder_id = CASE WHEN @set_folder::boolean THEN sqlc.narg(folder_id)::bigint ELSE folder_id END,
    pinned = coalesce(sqlc.narg(pinned), pinned),
    archived = coalesce(sqlc.narg(archived), archived)
WHERE id = @id AND user_id = @user_id;

-- A new chat's first title from its model, unless the person named the chat
-- meanwhile. The chat stays named by Hearth (title_auto), so it can be
-- named again as the conversation moves on; this counts as its first
-- check (one question, now).
-- name: SetCopilotAutoTitle :execrows
UPDATE copilot_chats SET title = @title, title_checked_at = @checked_at::timestamptz, title_checked_turns = 1
WHERE id = @id AND title_auto;

-- Claims a check of a chat's title (retitle.go): only a chat still named
-- by Hearth, with at least min_turns questions since the last check and
-- that check made at or before checked_before. Claimed in one statement,
-- so two finishing turns never both ask; the title it had is returned.
-- No row: nothing to check yet.
-- name: ClaimCopilotRetitle :one
UPDATE copilot_chats c SET title_checked_at = @now::timestamptz, title_checked_turns = q.n
FROM (SELECT count(*)::int AS n FROM copilot_messages WHERE chat_id = @id AND role = 'user') q
WHERE c.id = @id AND c.title_auto
  AND q.n >= c.title_checked_turns + @min_turns::int
  AND (c.title_checked_at IS NULL OR c.title_checked_at <= @checked_before::timestamptz)
RETURNING c.title;

-- What a title check reads: the chat's latest questions (newest first,
-- each clipped) and the opening of the answer just written.
-- name: CopilotRetitleDigest :many
(SELECT m.role, left(m.content, 400)::text AS content, m.id FROM copilot_messages m
 WHERE m.chat_id = @chat_id AND m.role = 'user' ORDER BY m.id DESC LIMIT 6)
UNION ALL
(SELECT a.role, left(a.content, 600)::text, a.id FROM copilot_messages a
 WHERE a.run_id = @run_id::bigint AND a.role = 'assistant' AND a.content <> '' ORDER BY a.id DESC LIMIT 1);

-- A checked chat's new title, unless the person renamed it, or it was
-- named again, since the check began.
-- name: SetCopilotRetitle :execrows
UPDATE copilot_chats SET title = @title WHERE id = @id AND title_auto AND title = @was;

-- name: ShareCopilotChat :execrows
UPDATE copilot_chats SET share_token = $3 WHERE id = $1 AND user_id = $2;

-- name: DeleteCopilotChat :execrows
DELETE FROM copilot_chats WHERE id = $1 AND user_id = $2;

-- name: ReleaseCopilotChat :exec
UPDATE copilot_chats SET busy_until = NULL, updated_at = now() WHERE id = $1;

-- Whether a person owns a chat, a folder or an attachment: the one check
-- the API's access step makes for every Copilot path that names one
-- (internal/httpapi, access.go).
-- name: CopilotOwns :one
SELECT CASE @kind::text
    WHEN 'chat' THEN EXISTS (SELECT 1 FROM copilot_chats WHERE id = @target::bigint AND user_id = @owner::bigint)
    WHEN 'folder' THEN EXISTS (SELECT 1 FROM copilot_folders WHERE id = @target::bigint AND user_id = @owner::bigint)
    WHEN 'attachment' THEN EXISTS (SELECT 1 FROM copilot_attachments WHERE id = @target::bigint AND user_id = @owner::bigint)
    ELSE false END::boolean;

-- Pictures the Copilot made in a chat (copilot_pictures).

-- name: AddCopilotPicture :one
INSERT INTO copilot_pictures (chat_id, user_id, key, kind, mime, width, height, data, data_dark, title, file_id, file_etag)
SELECT c.id, c.user_id, @key, @kind, @mime, @width, @height, @data, sqlc.narg(data_dark), @title, sqlc.narg(file_id), @file_etag
FROM copilot_chats c WHERE c.id = @chat_id AND c.user_id = @user_id
RETURNING id, key, kind, mime, width, height, title, file_id, file_etag;

-- One of a chat's pictures, for a tool of that chat's owner.
-- name: GetCopilotPicture :one
SELECT * FROM copilot_pictures WHERE id = @id AND chat_id = @chat_id AND user_id = @user_id;

-- A picture by its key, for its owner, or for anyone while its chat is
-- shared by link (the chat shows it; a shared chat's readers have the
-- key from it).
-- name: CopilotPictureByKey :one
SELECT p.mime, p.data, p.data_dark, p.title FROM copilot_pictures p JOIN copilot_chats c ON c.id = p.chat_id
WHERE p.key = @key AND (p.user_id = @viewer::bigint OR c.share_token IS NOT NULL);

-- Folders.

-- name: ListCopilotFolders :many
SELECT * FROM copilot_folders WHERE user_id = $1 ORDER BY parent_id NULLS FIRST, position, name, id;

-- name: CreateCopilotFolder :one
INSERT INTO copilot_folders (user_id, parent_id, name, position)
VALUES (@user_id, sqlc.narg(parent_id), @name,
        coalesce((SELECT max(position) + 1 FROM copilot_folders WHERE user_id = @user_id AND parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)), 0))
RETURNING *;

-- name: GetCopilotFolder :one
SELECT * FROM copilot_folders WHERE id = $1 AND user_id = $2;

-- name: UpdateCopilotFolder :one
UPDATE copilot_folders SET name = @name, parent_id = sqlc.narg(parent_id), position = @position, updated_at = now()
WHERE id = @id AND user_id = @user_id RETURNING *;

-- A folder's project: its instructions and files (Project in a chat
-- folder's menu).
-- name: SetCopilotFolderProject :one
UPDATE copilot_folders SET instructions = @instructions, files = @files, updated_at = now()
WHERE id = @id AND user_id = @user_id RETURNING *;

-- name: DeleteCopilotFolder :execrows
DELETE FROM copilot_folders WHERE id = $1 AND user_id = $2;

-- A person's folders, held while one of them changes: two moves at once
-- would each find no loop, and make one together.
-- name: LockCopilotFolders :exec
SELECT id FROM copilot_folders WHERE user_id = $1 ORDER BY id FOR UPDATE;

-- Whether a folder lies inside another (or is it), so a move never makes
-- a loop. UNION, not UNION ALL: where there is one, the walk ends.
-- name: CopilotFolderWithin :one
WITH RECURSIVE up AS (
    SELECT f.id, f.parent_id FROM copilot_folders f WHERE f.id = @folder::bigint
    UNION
    SELECT f.id, f.parent_id FROM copilot_folders f JOIN up ON f.id = up.parent_id
)
SELECT EXISTS (SELECT 1 FROM up WHERE up.id = @within::bigint)::boolean;

-- Attachments.

-- name: AddCopilotAttachment :one
INSERT INTO copilot_attachments (user_id, file_id, name, mime, size, etag, kind, body)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: GetCopilotAttachment :one
SELECT * FROM copilot_attachments WHERE id = $1 AND user_id = $2;

-- name: DeleteCopilotDraft :execrows
DELETE FROM copilot_attachments WHERE id = $1 AND user_id = $2 AND message_id IS NULL;

-- Drafts attached and never sent, after a day (the files stay).
-- name: ExpireCopilotDrafts :exec
DELETE FROM copilot_attachments WHERE message_id IS NULL AND created_at < now() - interval '1 day';

-- name: ListCopilotDrafts :many
SELECT * FROM copilot_attachments WHERE user_id = $1 AND id = ANY(@ids::bigint[]) AND message_id IS NULL ORDER BY id;

-- name: ListCopilotAttachments :many
SELECT * FROM copilot_attachments WHERE message_id = ANY(@messages::bigint[]) ORDER BY message_id, id;

-- The files attached to any question of one chat of a person's: what the
-- Copilot may still read in that chat while they keep it out of their
-- files (internal/copilot, keepOut).
-- name: CopilotChatFiles :many
SELECT DISTINCT a.file_id FROM copilot_attachments a JOIN copilot_messages m ON m.id = a.message_id
WHERE m.chat_id = @chat_id AND a.user_id = @user_id;

-- name: GetCopilotRun :one
SELECT * FROM copilot_runs WHERE id = $1;

-- Presentations the Copilot makes in a chat (copilot_presentations).

-- name: AddCopilotPresentation :one
INSERT INTO copilot_presentations (chat_id, user_id, key, kind, title, theme, request)
SELECT c.id, c.user_id, @key, @kind, @title, @theme, @request
FROM copilot_chats c WHERE c.id = @chat_id AND c.user_id = @user_id
RETURNING id, key;

-- One presentation, for the job that makes it.
-- name: GetCopilotPresentation :one
SELECT * FROM copilot_presentations WHERE id = @id;

-- A presentation by its key, for its owner, or for anyone while its chat
-- is shared by link (as pictures are).
-- name: CopilotPresentationByKey :one
SELECT p.*, (p.user_id = @viewer::bigint)::boolean AS mine FROM copilot_presentations p JOIN copilot_chats c ON c.id = p.chat_id
WHERE p.key = @key AND (p.user_id = @viewer::bigint OR c.share_token IS NOT NULL);

-- A presentation (report, infographic) made or failed; one that failed
-- before it had a title of its own keeps the subject it was asked for.
-- name: FinishCopilotPresentation :exec
UPDATE copilot_presentations SET status = @status, title = coalesce(nullif(@title::text, ''), title), state = @state, file = sqlc.narg(file), updated_at = now()
WHERE id = @id;

-- name: SetCopilotPresentationSaved :exec
UPDATE copilot_presentations SET saved_file = @saved_file, updated_at = now() WHERE id = @id AND user_id = @user_id;

-- The pictures on a presentation's slides (copilot_presentation_art).

-- name: AddCopilotPresentationArt :exec
INSERT INTO copilot_presentation_art (presentation_id, key, kind, mime, width, height, data, preview, svg)
VALUES (@presentation_id, @key, @kind, @mime, @width, @height, @data, @preview, sqlc.narg(svg));

-- What a slide's picture in the chat embeds: the previews of keys.
-- name: CopilotPresentationArtPreviews :many
SELECT key, mime, preview FROM copilot_presentation_art WHERE presentation_id = @presentation_id AND key = ANY(@keys::text[]);

-- What the .pptx carries: every picture whole, with a figure's SVG.
-- name: CopilotPresentationArtFull :many
SELECT key, mime, data, svg FROM copilot_presentation_art WHERE presentation_id = @presentation_id AND key = ANY(@keys::text[]);

-- name: SetCopilotPresentationRequest :exec
UPDATE copilot_presentations SET request = @request, updated_at = now() WHERE id = @id;

-- The chat's latest presentation of its person, for a change asked for
-- without naming one.
-- name: LatestCopilotPresentation :one
SELECT key FROM copilot_presentations WHERE chat_id = @chat_id AND user_id = @user_id AND kind = 'presentation' ORDER BY id DESC LIMIT 1;

-- A made presentation changed (a slide, a picture, its theme), only if
-- nobody changed it since it was read; the file saved before is no longer
-- this presentation, so Save is offered again.
-- name: ReviseCopilotPresentation :execrows
UPDATE copilot_presentations SET state = @state, file = @file, title = @title, theme = @theme, saved_file = NULL, updated_at = now()
WHERE id = @id AND status = 'done' AND updated_at = @read_at;

-- The pictures a change left on no slide: made pictures and figures (the
-- person's own and the logo stay, for a later change to use).
-- name: DeleteUnusedCopilotPresentationArt :exec
DELETE FROM copilot_presentation_art WHERE presentation_id = @presentation_id AND kind IN ('generated', 'figure') AND NOT (key = ANY(@keep::text[]));

-- name: CopilotOwnPicture :one
-- A picture of the person's own chats (Save to Files in the viewer: a
-- chat shared by link shows its pictures to others, never saves them
-- into their files from it).
SELECT mime, data, title FROM copilot_pictures WHERE key = @key AND user_id = @user_id::bigint;

-- Pages the Copilot made in a chat (copilot_pages).

-- name: AddCopilotPage :one
INSERT INTO copilot_pages (chat_id, user_id, key, title, html, from_id)
SELECT c.id, c.user_id, @key, @title, @html, sqlc.narg(from_id) FROM copilot_chats c WHERE c.id = @chat_id AND c.user_id = @user_id
RETURNING id, key, title;

-- One of a chat's pages, for a tool of that chat's owner.
-- name: GetCopilotPage :one
SELECT id, key, title, html, file_id, file_etag FROM copilot_pages WHERE id = @id AND chat_id = @chat_id AND user_id = @user_id;

-- The file a page was delivered as.
-- name: SetCopilotPageFile :exec
UPDATE copilot_pages SET file_id = @file_id, file_etag = @file_etag WHERE id = @id AND user_id = @user_id;

-- A page by its key, for its owner, or for anyone signed in while its
-- chat is shared by link (as a picture is).
-- name: CopilotPageByKey :one
SELECT p.title, p.html, (p.user_id = @viewer::bigint)::boolean AS mine FROM copilot_pages p JOIN copilot_chats c ON c.id = p.chat_id
WHERE p.key = @key AND (p.user_id = @viewer::bigint OR c.share_token IS NOT NULL);
