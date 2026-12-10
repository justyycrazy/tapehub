package providers

import (
	"fmt"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

var deliveries = map[string]struct{}{
	"rest": {}, "sse": {},
}

func ParseDelivery(value string) (string, error) {
	if _, ok := deliveries[value]; !ok {
		return "", fmt.Errorf("unknown delivery %q", value)
	}
	return value, nil
}

func MustDelivery(value string) string {
	delivery, err := ParseDelivery(value)
	if err != nil {
		panic(err)
	}
	return delivery
}

// bars 的 timestamp 是隐式身份字段；quotes 必须显式声明 timestamp。extensions 均由 Provider 白名单维护。
var capabilityFields = map[domain.DataType]map[string]struct{}{
	domain.MustDataType("bars"): {
		"open": {}, "high": {}, "low": {}, "close": {}, "volume": {}, "amount": {},
	},
	domain.MustDataType("quotes"): {
		"timestamp": {}, "last_price": {},
		"bid_price1": {}, "bid_volume1": {}, "bid_price2": {}, "bid_volume2": {},
		"bid_price3": {}, "bid_volume3": {}, "bid_price4": {}, "bid_volume4": {},
		"bid_price5": {}, "bid_volume5": {}, "ask_price1": {}, "ask_volume1": {},
		"ask_price2": {}, "ask_volume2": {}, "ask_price3": {}, "ask_volume3": {},
		"ask_price4": {}, "ask_volume4": {}, "ask_price5": {}, "ask_volume5": {},
		"volume": {}, "amount": {},
	},
}

var requiredCapabilityFields = map[domain.DataType][]string{
	domain.MustDataType("bars"):   {"open", "high", "low", "close"},
	domain.MustDataType("quotes"): {"timestamp", "last_price"},
}

func validateCapabilityFields(dataType domain.DataType, fields []string) error {
	allowed := capabilityFields[dataType]
	if len(fields) == 0 {
		return fmt.Errorf("fields must not be empty")
	}
	seen := map[string]struct{}{}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return fmt.Errorf("unknown standard field %q for %s", field, dataType)
		}
		if _, duplicate := seen[field]; duplicate {
			return fmt.Errorf("duplicate field %q", field)
		}
		seen[field] = struct{}{}
	}
	for _, required := range requiredCapabilityFields[dataType] {
		if _, ok := seen[required]; !ok {
			return fmt.Errorf("required field %q is missing", required)
		}
	}
	return nil
}
