package secretbox

import "strconv"

// Column names one database column whose values a Box seals, so that a
// change of the master key can move every one of them (internal/reseal,
// `hearth crypt reseal`). Each package that stores a sealed value declares
// its column next to the context function it seals with, so the context
// the reseal rebuilds is the one the package itself opens with; the
// registry in internal/reseal gathers them, and its test fails when the
// schema has a binary column the registry neither lists nor names as not
// sealed.
type Column struct {
	// Table and Column say where the sealed values are (a bytea column).
	Table, Column string
	// Fields are the SQL expressions, each read as text, that Context makes
	// a row's context from: "id", "user_id", "encode(id, 'hex')".
	Fields []string
	// Context gives a row's context from its Fields, in their order. It is
	// the sealing package's own context function, so the two cannot drift.
	Context func(fields []string) (string, error)
	// Key turns the master key into the key this column is sealed with.
	// Nil means the master key itself; a package that derives its own key
	// (office, the at-rest keyring) gives its derivation.
	Key func(masterKey []byte) (*Box, error)
}

// Box gives the Box that seals this column under masterKey.
func (c Column) Box(masterKey []byte) (*Box, error) {
	if c.Key != nil {
		return c.Key(masterKey)
	}
	return New(masterKey)
}

// Fixed is a Context for a column sealed with one context on every row.
func Fixed(context string) func([]string) (string, error) {
	return func([]string) (string, error) { return context, nil }
}

// ByID is a Context for a column whose context is made from one number,
// its row's id or its owner's: fields[0] is that number.
func ByID(context func(int64) string) func([]string) (string, error) {
	return func(f []string) (string, error) {
		id, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			return "", err
		}
		return context(id), nil
	}
}
