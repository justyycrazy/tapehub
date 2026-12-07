package domain

import "testing"

func TestNewErrorDerivesHTTPStatusFromCode(t *testing.T) {
	err := NewError(CodeProviderDisabled, "disabled.", nil)
	if err.HTTPStatus != 409 || err.Details == nil {
		t.Fatalf("unexpected error %+v", err)
	}
	if status, ok := ErrorHTTPStatus("NOT_A_CODE"); ok || status != 0 {
		t.Fatalf("unregistered code resolved to %d", status)
	}
}

func TestNewErrorPanicsForUnregisteredCode(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("unregistered error code must panic")
		}
	}()
	_ = NewError("NOT_A_CODE", "unknown.", nil)
}
