package acl_test

import (
	"context"
	"testing"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/testenv"
)

// A scope of no space (a person's table): grants by name, group and
// everyone; guests are never everyone; the strongest grant wins; someone
// must keep full control; a scope of no space is not removed by naming a
// space, nor a space's by naming none.
func TestScopesOfNoSpace(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	q := store.New(pool)
	user := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1::text, 'x', sha256(convert_to($1::text, 'UTF8'))) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ada, ben, gus := user("ada"), user("ben"), user("gus")
	var group int64
	if err := pool.QueryRow(ctx, "INSERT INTO groups (name) VALUES ('Clinic') RETURNING id").Scan(&group); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)", group, ben); err != nil {
		t.Fatal(err)
	}
	scope, err := acl.NewScope(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := acl.SetGrants(ctx, q, scope, []acl.Grant{{Kind: "user", ID: ada, Level: "edit"}}); err == nil {
		t.Fatalf("no full control accepted: %v", err)
	}
	if err := acl.SetGrants(ctx, q, scope, []acl.Grant{{Kind: "user", ID: 999999, Level: "full"}}); err == nil {
		t.Fatal("a grant to nobody accepted")
	}
	if err := acl.SetGrants(ctx, q, scope, []acl.Grant{{Kind: "user", ID: ada, Level: "full"}, {Kind: "group", ID: group, Level: "edit"},
		{Kind: "everyone", ID: 0, Level: "read"}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who  acl.Subject
		want acl.Level
	}{{acl.Subject{ID: ada}, acl.Full}, {acl.Subject{ID: ben}, acl.Edit}, {acl.Subject{ID: gus}, acl.Read}, {acl.Subject{ID: gus, Guest: true}, acl.None}} {
		got, err := acl.Levels(ctx, q, c.who, []int64{scope})
		if err != nil {
			t.Fatal(err)
		}
		if got[scope] != c.want {
			t.Errorf("subject %+v: level %s, want %s", c.who, got[scope], c.want)
		}
	}
	gs, err := acl.Grants(ctx, q, scope)
	if err != nil || len(gs) != 3 || gs[0].Level != "full" || gs[0].Name != "ada" {
		t.Fatalf("grants %+v %v", gs, err)
	}
	if users, err := acl.UsersAt(ctx, q, scope, acl.Edit); err != nil || len(users) != 2 {
		t.Fatalf("users at edit: %v %v", users, err)
	}
	// A disabled account in the list stops no change to it, and keeps its
	// grant; it alone is nobody in control.
	if _, err := pool.Exec(ctx, "UPDATE users SET disabled_at = now() WHERE id = $1", ben); err != nil {
		t.Fatal(err)
	}
	if err := acl.SetGrants(ctx, q, scope, []acl.Grant{{Kind: "user", ID: ada, Level: "full"}, {Kind: "user", ID: ben, Level: "full"},
		{Kind: "user", ID: gus, Level: "read"}}); err != nil {
		t.Fatalf("with a disabled account in the list: %v", err)
	}
	if gs, err := acl.Grants(ctx, q, scope); err != nil || len(gs) != 3 {
		t.Fatalf("grants with a disabled account %+v %v", gs, err)
	}
	if err := acl.SetGrants(ctx, q, scope, []acl.Grant{{Kind: "user", ID: ben, Level: "full"}, {Kind: "user", ID: gus, Level: "read"}}); err == nil {
		t.Fatal("full control left with a disabled account only")
	}
	space := int64(1)
	_ = acl.DeleteScope(ctx, q, scope, &space)
	if got, _ := acl.Levels(ctx, q, acl.Subject{ID: ada}, []int64{scope}); got[scope] != acl.Full {
		t.Fatal("a scope of no space removed by naming a space")
	}
	if err := acl.DeleteScope(ctx, q, scope, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := acl.Levels(ctx, q, acl.Subject{ID: ada}, []int64{scope}); len(got) != 0 {
		t.Fatal("grants outlived their scope")
	}
}

func TestNeedAndNames(t *testing.T) {
	if acl.Need(acl.None, acl.Read) != fault.NotFound || acl.Need(acl.Read, acl.Edit) != fault.Forbidden || acl.Need(acl.Full, acl.Edit) != nil {
		t.Fatal("Need")
	}
	if acl.ParseLevel("edit") != acl.Edit || acl.ParseLevel("owner") != acl.None {
		t.Fatal("names")
	}
}
