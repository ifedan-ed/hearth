-- Once a Hearth that knows app-password scopes (migration 00171 and
-- later) runs on this database again: puts back the Mail app passwords
-- mail-app-passwords-hold.sql held, each with its own hash, and empties
-- the hold. ops-ansible's deploy runs it after a deploy of the server
-- passes its check.
--
-- Only rows that still hold their placeholder get their hash back; a
-- password deleted meanwhile took its hold with it. Nothing held (or no
-- app_password_holds at all): it changes nothing. One statement, all or
-- nothing. Run with psql; it says how many it put back.
DO $release$
DECLARE
    back bigint;
BEGIN
    IF to_regclass('public.app_password_holds') IS NULL THEN
        RAISE NOTICE 'released 0 mail app passwords (none held)';
        RETURN;
    END IF;
    UPDATE public.app_passwords a SET token_hash = h.token_hash
    FROM public.app_password_holds h
    WHERE a.id = h.id AND a.token_hash = h.held_hash;
    GET DIAGNOSTICS back = ROW_COUNT;
    DELETE FROM public.app_password_holds;
    RAISE NOTICE 'released % mail app passwords', back;
END
$release$;
