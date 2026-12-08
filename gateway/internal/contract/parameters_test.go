package contract

import "testing"

func TestProtocolParametersCoverDeclaration(t *testing.T) {
	vocabulary, _, err := protocolVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	items := vocabulary["parameters"].([]any)
	if len(items) != len(protocolParameters) {
		t.Fatalf("vocabulary lists %d parameters, want %d", len(items), len(protocolParameters))
	}
	sides := map[string]int{}
	for index, declared := range protocolParameters {
		item := items[index].(map[string]any)
		if item["name"] != declared.Name || item["side"] != declared.Side || item["unit"] != declared.Unit ||
			item["description"] != declared.Description || item["value"] != declared.Value {
			t.Errorf("vocabulary parameter = %v, want %+v", item, declared)
		}
		sides[declared.Side]++
	}
	// 两侧都有自己实现的参数，词表对两侧才都有约束力。
	if sides[ProtocolSideGateway] == 0 || sides[ProtocolSideAdapter] == 0 {
		t.Errorf("parameters by side = %v, want both sides declared", sides)
	}
	// 返回的是副本：改写不得影响声明。
	parameters := ProtocolParameters()
	parameters[0].Name = "changed"
	if protocolParameters[0].Name == "changed" {
		t.Error("ProtocolParameters must return a copy of the declaration")
	}
}

// 两侧各自的退避区间自洽，上限与次数为正数。
func TestProtocolParameterBoundsAreCoherent(t *testing.T) {
	if ProtocolStreamReconnectBackoff > ProtocolStreamReconnectBackoffMax ||
		ProtocolRegistrationBackoff > ProtocolRegistrationBackoffMax {
		t.Error("backoff bounds are reversed")
	}
	for _, value := range []int64{
		int64(ProtocolStreamReadWatchdog), int64(ProtocolStreamFrameMaxBytes), int64(ProtocolStreamColdAttempts),
		ProtocolResponseMaxBytes, ProtocolRequestBodyMaxBytes, ProtocolRegistrationResponseMaxBytes,
		int64(ProtocolShutdownPrepare), int64(ProtocolShutdownDrain),
	} {
		if value <= 0 {
			t.Errorf("protocol parameter %d is not positive", value)
		}
	}
}

func TestBrokenParameterDeclarationsAreRejected(t *testing.T) {
	valid := ProtocolParameter{Name: "demo", Side: ProtocolSideGateway, Value: 1.0, Unit: "second", Description: "说明"}
	cases := map[string][]ProtocolParameter{
		"unnamed":       {{Side: ProtocolSideGateway, Value: 1.0, Unit: "second", Description: "说明"}},
		"duplicate":     {valid, valid},
		"unknown_side":  {{Name: "demo", Side: "broker", Value: 1.0, Unit: "second", Description: "说明"}},
		"unknown_unit":  {{Name: "demo", Side: ProtocolSideGateway, Value: 1.0, Unit: "minute", Description: "说明"}},
		"undocumented":  {{Name: "demo", Side: ProtocolSideGateway, Value: 1.0, Unit: "second"}},
		"missing_value": {{Name: "demo", Side: ProtocolSideGateway, Unit: "second", Description: "说明"}},
		"text_value":    {{Name: "demo", Side: ProtocolSideGateway, Value: "45", Unit: "second", Description: "说明"}},
	}
	for name, declared := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parameterItems(declared); err == nil {
				t.Fatal("expected the broken parameter declaration to be rejected")
			}
		})
	}
}
