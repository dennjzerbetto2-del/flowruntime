package celx

import "testing"

func TestCompileAcceptsBooleanCondition(t *testing.T) {
	compiled, err := Compile(`steps.product.body.available == true && request.body.quantity > 0`)
	if err != nil {
		t.Fatal(err)
	}
	if compiled == nil {
		t.Fatal("expected compiled expression")
	}
}

func TestCompileRejectsNonBooleanAndInvalidConditions(t *testing.T) {
	for _, expression := range []string{`request.body.quantity`, `steps.product.body.available ==`, ""} {
		if _, err := Compile(expression); err == nil {
			t.Errorf("Compile(%q) expected an error", expression)
		}
	}
}
