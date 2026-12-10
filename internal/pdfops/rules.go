package pdfops

// Prepare form's field rules (internal/fieldrules): the field_rules Edit
// op's steps, and the type the API names.

import (
	"fmt"

	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/pdfengine"
)

// PDFFieldRules is a text field's rules (fieldrules.FieldRules).
type PDFFieldRules = fieldrules.FieldRules

// fieldRulesSteps are a field_rules op's engine steps (fieldrules.Steps).
func fieldRulesSteps(i int, op PDFOp) ([]pdfengine.Step, error) {
	if op.Field == "" || op.Rules == nil {
		return nil, fault.Invalid("bad_op", fmt.Sprintf("Change %d: which field, and what rules?", i+1))
	}
	return fieldrules.Steps(op.Field, *op.Rules, 1)
}
