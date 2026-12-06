-- Before a Hearth from before migration 00171 starts on this database
-- (a rollback or a deploy of an older commit, by ops-ansible or by hand).
--
-- That Hearth knows no app-password scopes: it finds an app password by
-- its token_hash alone and lets it open everything, files included. A
-- Mail app password (scope 'mail', for a mail program; it never opens
-- files) would open the person's files there. So each one is held: its
-- real token_hash is kept in app_password_holds (migration 00196, a table
-- of Hearth's own, so Hearth's backup carries it) and the row gets 32
-- random bytes instead, which no password hashes to, so the older Hearth
-- refuses it. Nothing is deleted: mail-app-passwords-release.sql, run once
-- a Hearth with scopes runs again, puts back exactly the hashes held here.
--
-- Safe to run again: rows already held stay held as they are, Mail
-- passwords made since are held too. On a database without the scope
-- column (from before 00171) there is nothing to hold. On one with Mail
-- passwords but without app_password_holds (before 00196) it stops with
-- an error and changes nothing: run a Hearth with 00196 once first. One
-- statement, so it holds all or nothing. Run with psql; it says how many
-- it held.
DO $hold$
DECLARE
    held bigint;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                   WHERE table_schema = 'public' AND table_name = 'app_passwords' AND column_name = 'scope') THEN
        RAISE NOTICE 'held 0 mail app passwords (no scope column: this database is from before 00171)';
        RETURN;
    END IF;
    IF to_regclass('public.app_password_holds') IS NULL THEN
        IF EXISTS (SELECT 1 FROM public.app_passwords WHERE scope = 'mail') THEN
            RAISE EXCEPTION 'Mail app passwords cannot be held: this database has no app_password_holds (migration 00196); start a Hearth with 00196 once, then hold';
        END IF;
        RAISE NOTICE 'held 0 mail app passwords (none)';
        RETURN;
    END IF;
    WITH fresh AS (
        -- Two random UUIDs are 32 bytes, as the column requires. Random,
        -- not derived from anything: no password is known to hash to it.
        SELECT a.id, a.token_hash,
               decode(replace(gen_random_uuid()::text || gen_random_uuid()::text, '-', ''), 'hex') AS held_hash
        FROM public.app_passwords a
        -- An imported Mail password (migration 00199) has no token_hash:
        -- no release finds it by one, so there is nothing to hold.
        WHERE a.scope = 'mail' AND a.token_hash IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.app_password_holds h WHERE h.id = a.id)
        FOR UPDATE
    ), kept AS (
        INSERT INTO public.app_password_holds (id, token_hash, held_hash)
        SELECT id, token_hash, held_hash FROM fresh
        RETURNING id, held_hash
    )
    UPDATE public.app_passwords a SET token_hash = k.held_hash FROM kept k WHERE a.id = k.id;
    GET DIAGNOSTICS held = ROW_COUNT;
    RAISE NOTICE 'held % mail app passwords (% held in all)', held, (SELECT count(*) FROM public.app_password_holds);
END
$hold$;
