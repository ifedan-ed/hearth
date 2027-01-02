-- The columns are named: ai_settings.title_model is no longer read
-- (titles use the chat's own model) and goes in a later release.
-- name: GetAISettings :one
SELECT id, copilot_enabled, office_enabled, model, updated_at, tool_limits, web_search, image_model, people_models, people_image_models FROM ai_settings WHERE id;

-- The one row, with the table's defaults, when it is missing (a database
-- emptied by tests).
-- name: EnsureAISettings :exec
INSERT INTO ai_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetAISettings :exec
UPDATE ai_settings SET copilot_enabled = $1, office_enabled = $2, model = $3, updated_at = now()
WHERE id;

-- The Copilot's switch alone (Administration, Apps).
-- name: SetCopilotEnabled :exec
UPDATE ai_settings SET copilot_enabled = $1, updated_at = now() WHERE id;

-- name: SetCopilotToolLimits :exec
UPDATE ai_settings SET tool_limits = $1, updated_at = now() WHERE id;

-- Counts one call of a limited tool for a person on their day, unless the
-- day's limit is reached: no row comes back then. A new day starts the
-- count again.
-- name: UseCopilotTool :one
INSERT INTO copilot_tool_usage AS u (user_id, tool, day, calls) VALUES (@user_id, @tool, @day, 1)
ON CONFLICT (user_id, tool) DO UPDATE
SET calls = CASE WHEN u.day = excluded.day THEN u.calls + 1 ELSE 1 END, day = excluded.day
WHERE u.day <> excluded.day OR u.calls < @lim::integer
RETURNING calls;

-- What a turn starts with, in one statement (the first token waits for
-- every statement before the model call): the settings row, the person's
-- own model ('' for none), and the chat a send with this key already went
-- to (0: none), so a retried send is recognised.
-- name: CopilotTurnSettings :one
WITH RECURSIVE chain AS (
    SELECT f.id, f.parent_id, f.name, f.instructions, f.files, 0 AS depth FROM copilot_folders f
    WHERE f.user_id = @user_id::bigint AND f.id = coalesce(
        (SELECT c.folder_id FROM copilot_chats c WHERE c.id = @chat_id::bigint AND c.user_id = @user_id::bigint),
        nullif(@folder_id::bigint, 0))
    UNION ALL
    SELECT f.id, f.parent_id, f.name, f.instructions, f.files, chain.depth + 1 FROM copilot_folders f JOIN chain ON f.id = chain.parent_id
    WHERE f.user_id = @user_id::bigint AND chain.depth < 16
)
SELECT s.id, s.copilot_enabled, s.office_enabled, s.model, s.updated_at, s.tool_limits, s.web_search, s.image_model, s.people_models, s.people_image_models,
       coalesce(u.model, '')::text AS personal_model,
       coalesce(u.make_pictures, false)::boolean AS personal_make_pictures, coalesce(u.image_model, 'instance')::text AS personal_image_model, coalesce(u.web_search, true)::boolean AS personal_web_search,
       coalesce(u.use_mail, true)::boolean AS use_mail, coalesce(u.use_files, true)::boolean AS use_files,
       coalesce(u.use_calendar, true)::boolean AS use_calendar, coalesce(u.use_notes, true)::boolean AS use_notes,
       coalesce((SELECT m.chat_id FROM copilot_messages m JOIN copilot_chats c ON c.id = m.chat_id
                 WHERE m.send_key = @send_key::text AND c.user_id = @user_id::bigint), 0)::bigint AS sent_in,
       -- The organisation's AI policy covering the person (O8), in this
       -- same statement: off, the model lists to intersect, web search
       -- off, the areas kept out.
       pol.copilot_off AS policy_off, pol.models AS policy_models, pol.no_web AS policy_no_web, pol.areas AS policy_areas,
       -- Their own instructions and the Copilot's memory of them.
       coalesce(u.instructions, '')::text AS personal_instructions, coalesce(u.memory, '')::text AS memory,
       coalesce(u.memory_on, true)::boolean AS memory_on,
       -- The project the chat is in (its folder and the folders above
       -- it, outermost first): their names, instructions and files.
       proj.names AS project_names, proj.instructions AS project_instructions, proj.files AS project_files,
       coalesce(u.draft_replies, false)::boolean AS draft_replies
FROM ai_settings s LEFT JOIN user_copilot u ON u.user_id = @user_id::bigint
CROSS JOIN LATERAL (
    SELECT coalesce(array_agg(chain.name ORDER BY chain.depth DESC), '{}')::text[] AS names,
           coalesce(string_agg(nullif(chain.instructions, ''), E'\n\n' ORDER BY chain.depth DESC), '')::text AS instructions,
           coalesce(jsonb_agg(chain.files ORDER BY chain.depth DESC) FILTER (WHERE chain.files <> '[]'), '[]')::jsonb AS files
    FROM chain
) proj
CROSS JOIN LATERAL (
    SELECT coalesce(bool_or(p.copilot_off), false)::boolean AS copilot_off,
           coalesce(jsonb_agg(p.ai_models) FILTER (WHERE cardinality(p.ai_models) > 0), '[]')::jsonb AS models,
           coalesce(bool_or(p.no_web_search), false)::boolean AS no_web,
           coalesce((SELECT array_agg(DISTINCT a) FROM security_policies q, unnest(q.ai_off_areas) a
                     WHERE q.group_id IS NULL OR q.group_id IN (SELECT m.group_id FROM group_members m WHERE m.user_id = @user_id::bigint)), '{}')::text[] AS areas
    FROM security_policies p
    WHERE p.group_id IS NULL OR p.group_id IN (SELECT m.group_id FROM group_members m WHERE m.user_id = @user_id::bigint)
) pol
WHERE s.id;

-- name: SetCopilotWebSearch :exec
UPDATE ai_settings SET web_search = $1, updated_at = now() WHERE id;

-- name: SetCopilotImageModel :exec
UPDATE ai_settings SET image_model = $1, updated_at = now() WHERE id;

-- name: GetUserCopilot :one
SELECT * FROM user_copilot WHERE user_id = $1;

-- A person's row to change, made with the defaults when they have none
-- and locked until the change is written: another change waits, rather
-- than be written over.
-- name: LockUserCopilot :one
INSERT INTO user_copilot (user_id) VALUES ($1)
ON CONFLICT (user_id) DO UPDATE SET user_id = excluded.user_id
RETURNING *;

-- name: PutUserCopilot :exec
-- A person's whole settings (the service reads them, applies a change
-- and writes them back).
INSERT INTO user_copilot (user_id, model, make_pictures, image_model, web_search, voice_model, voice, use_mail, use_files, use_calendar, use_notes, steps,
        instructions, memory, memory_on, draft_replies)
VALUES (sqlc.arg(user_id), sqlc.arg(model), sqlc.arg(make_pictures), sqlc.arg(image_model), sqlc.arg(web_search), sqlc.arg(voice_model), sqlc.arg(voice),
        sqlc.arg(use_mail), sqlc.arg(use_files), sqlc.arg(use_calendar), sqlc.arg(use_notes), sqlc.arg(steps),
        sqlc.arg(instructions), sqlc.arg(memory), sqlc.arg(memory_on), sqlc.arg(draft_replies))
ON CONFLICT (user_id) DO UPDATE SET model = excluded.model, make_pictures = excluded.make_pictures, image_model = excluded.image_model, web_search = excluded.web_search,
    voice_model = excluded.voice_model, voice = excluded.voice, use_mail = excluded.use_mail, use_files = excluded.use_files,
    use_calendar = excluded.use_calendar, use_notes = excluded.use_notes, steps = excluded.steps,
    instructions = excluded.instructions, memory = excluded.memory, memory_on = excluded.memory_on, draft_replies = excluded.draft_replies, updated_at = now();

-- The Copilot's memory of a person (update_memory): the whole text, only
-- while they keep memory on (a turn read memory_on, but they may switch it
-- off meanwhile). No row (never changed a setting): one with the defaults.
-- name: SetCopilotMemory :execrows
INSERT INTO user_copilot (user_id, memory) VALUES (@user_id, @memory)
ON CONFLICT (user_id) DO UPDATE SET memory = excluded.memory, updated_at = now() WHERE user_copilot.memory_on;

-- Whether a person has the Copilot draft replies to new mail (asked as
-- mail arrives, before any work is queued).
-- name: CopilotDraftsOn :one
SELECT coalesce((SELECT draft_replies AND use_mail FROM user_copilot WHERE user_id = $1), false)::boolean;

-- name: SetCopilotPeopleModels :exec
-- What people may choose besides the defaults.
UPDATE ai_settings SET people_models = sqlc.arg(models)::text[], people_image_models = sqlc.arg(image_models)::text[], updated_at = now() WHERE id;

-- name: ListCopilotSources :many
SELECT * FROM copilot_sources WHERE chat_id = $1 ORDER BY n;

-- name: AddCopilotSource :exec
INSERT INTO copilot_sources (chat_id, n, kind, ref, title, link, detail) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (chat_id, kind, ref) DO UPDATE SET title = excluded.title, link = excluded.link, detail = excluded.detail;

-- name: AddCopilotAction :one
INSERT INTO copilot_actions (chat_id, run_id, tool_call_id, tool, args, summary, fields)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- The actions of the runs on a branch.
-- name: ListCopilotRunActions :many
SELECT * FROM copilot_actions WHERE run_id = ANY(@runs::bigint[]) ORDER BY id;

-- name: GetCopilotAction :one
SELECT * FROM copilot_actions WHERE id = $1 AND chat_id = $2;

-- name: DecideCopilotAction :execrows
UPDATE copilot_actions SET state = $3, result = $4, link = $5, decided_at = now()
WHERE id = $1 AND chat_id = $2 AND state = 'pending';

-- name: PendingCopilotActions :one
SELECT count(*) FROM copilot_actions WHERE run_id = $1 AND state = 'pending';
