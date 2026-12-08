package docgen

import "testing"

func TestGeneratedDocumentsCurrent(t *testing.T) {
	if err := Generate(true); err != nil {
		t.Fatal(err)
	}
}
