package acl

import (
	"reflect"
	"testing"
)

// merge makes one manager's changes to the list as it is now: what others
// gave, took away or raised since that manager's list was shown stays.
func TestMerge(t *testing.T) {
	u := func(id int64, level string) Grant { return Grant{Kind: "user", ID: id, Level: level} }
	before := []Grant{u(1, "full"), u(2, "edit"), u(3, "read")}
	for _, c := range []struct {
		name            string
		now, want, then []Grant
	}{
		{"nobody else changed it", before, []Grant{u(1, "full"), u(3, "edit"), u(4, "read")}, []Grant{u(1, "full"), u(3, "edit"), u(4, "read")}},
		{"another took one away", []Grant{u(1, "full"), u(3, "read")}, append(before[:3:3], u(4, "read")), []Grant{u(1, "full"), u(3, "read"), u(4, "read")}},
		{"another gave one", append(before[:3:3], u(5, "read")), before[:2], []Grant{u(1, "full"), u(2, "edit"), u(5, "read")}},
		{"another raised one", []Grant{u(1, "full"), u(2, "full"), u(3, "read")}, before[:2], []Grant{u(1, "full"), u(2, "full")}},
		{"taken away there, raised here", before[:2], []Grant{u(1, "full"), u(2, "edit"), u(3, "edit")}, []Grant{u(1, "full"), u(2, "edit"), u(3, "edit")}},
		{"both gave the same one", append(before[:3:3], u(4, "read")), append(before[:3:3], u(4, "edit")), append(before[:3:3], u(4, "edit"))},
		{"a group with a person's number", append(before[:3:3], Grant{Kind: "group", ID: 2, Level: "read"}), []Grant{u(1, "full"), u(3, "read")},
			[]Grant{u(1, "full"), u(3, "read"), {Kind: "group", ID: 2, Level: "read"}}},
	} {
		if got := merge(c.now, before, c.want); !reflect.DeepEqual(got, c.then) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.then)
		}
	}
}
