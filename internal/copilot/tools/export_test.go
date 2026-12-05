package tools

import "reflect"

// ReachOf is reach for the tests: the areas a Deps type's services
// reach, or a panic naming a field that is not placed.
func ReachOf(t reflect.Type) []string { return reach(t, nil) }
