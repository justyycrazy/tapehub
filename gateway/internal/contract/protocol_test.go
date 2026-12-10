package contract

import (
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestProtocolVocabularyCoversDeclaration(t *testing.T) {
	vocabulary, samples, err := protocolVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	errors := vocabulary["errors"].([]any)
	if len(errors) != len(protocolErrors) || len(samples) != len(protocolErrors) {
		t.Fatalf("vocabulary lists %d errors and %d samples, want %d", len(errors), len(samples), len(protocolErrors))
	}
	for index, declared := range protocolErrors {
		status, _ := domain.ErrorHTTPStatus(declared.Code)
		item := errors[index].(map[string]any)
		sample := samples[index].(map[string]any)
		if item["code"] != declared.Code || item["status"] != status || item["description"] != declared.Description {
			t.Errorf("vocabulary error = %v, want %+v with status %d", item, declared, status)
		}
		if sample["code"] != declared.Code || sample["status"] != status {
			t.Errorf("golden sample = %v, want %s %d", sample, declared.Code, status)
		}
	}
	// 只有受控错误在词表里：公共层与注册协议的码不属于 adapter 可返回的范围。
	for _, code := range []string{domain.CodeUnauthorized, domain.CodeNotFound, domain.CodeAdapterNotRegistered} {
		if ProtocolErrorAccepted(code) {
			t.Errorf("%s must not be a controlled adapter error", code)
		}
	}
	if !ProtocolErrorAccepted(domain.CodeUpstreamError) {
		t.Error("controlled adapter errors must be accepted")
	}
}

func TestProtocolFramesCarryStatuses(t *testing.T) {
	events, err := frameEvents(protocolFrames)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != len(protocolFrames) {
		t.Fatalf("frame events = %d, want %d", len(events), len(protocolFrames))
	}
	statuses := 0
	for _, frame := range ProtocolFrames() {
		statuses += len(frame.Statuses)
	}
	if statuses == 0 || statuses != len(protocolStatuses) {
		t.Fatalf("declared statuses = %d, want %d", statuses, len(protocolStatuses))
	}
	// 返回的是副本：改写不得影响声明。
	frames := ProtocolFrames()
	frames[0].Event = "changed"
	frames[0].Fields[0] = "changed"
	frames[0].Statuses[0].Status = "changed"
	first := protocolFrames[0]
	if first.Event != ProtocolEventStatus || first.Fields[0] != "status" || first.Statuses[0].Status != string(domain.StatusSubscribed) {
		t.Fatal("ProtocolFrames must return a copy of the declaration")
	}
}

func TestBrokenProtocolDeclarationsAreRejected(t *testing.T) {
	errorCases := []struct {
		name     string
		declared []ProtocolError
	}{
		{"unregistered", []ProtocolError{{Code: "NOT_A_CODE", Description: "说明"}}},
		{"duplicate", []ProtocolError{
			{Code: domain.CodeInvalidRequest, Description: "说明"},
			{Code: domain.CodeInvalidRequest, Description: "说明"},
		}},
		{"undocumented", []ProtocolError{{Code: domain.CodeInvalidRequest}}},
	}
	for _, test := range errorCases {
		t.Run("error_"+test.name, func(t *testing.T) {
			if _, err := controlledErrors(test.declared); err == nil {
				t.Fatal("expected the broken error declaration to be rejected")
			}
		})
	}
	frameCases := []struct {
		name     string
		declared []ProtocolFrame
	}{
		{"undocumented", []ProtocolFrame{{Event: "status", Fields: []string{"status"}}}},
		{"no_fields", []ProtocolFrame{{Event: "status", Description: "说明"}}},
		{"duplicate", []ProtocolFrame{
			{Event: "status", Fields: []string{"status"}, Description: "说明"},
			{Event: "status", Fields: []string{"status"}, Description: "说明"},
		}},
		{"status_without_description", []ProtocolFrame{{
			Event: "status", Fields: []string{"status"}, Description: "说明",
			Statuses: []ProtocolStatus{{Status: "subscribed"}},
		}}},
	}
	for _, test := range frameCases {
		t.Run("frame_"+test.name, func(t *testing.T) {
			if _, err := frameEvents(test.declared); err == nil {
				t.Fatal("expected the broken frame declaration to be rejected")
			}
		})
	}
}
