-- +goose Up
-- Every change to an account tells every Hearth instance, at commit: the
-- instances keep the accounts that requests are made as in memory
-- (internal/users, cache.go) and drop one the moment its row changes or
-- goes. A trigger, not the code that writes, so that no way of writing
-- the row is missed (about twenty statements in eight packages, the
-- command line, an admin's own SQL), and pg_notify, which Postgres sends
-- only when the transaction commits: an instance never hears of a change
-- before it can read it. The payload is the account's id.
-- +goose StatementBegin
CREATE FUNCTION users_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('hearth_users', OLD.id::text);
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER users_changed AFTER UPDATE OR DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION users_changed();

-- +goose Down
DROP TRIGGER users_changed ON users;
DROP FUNCTION users_changed();
