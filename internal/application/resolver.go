package application

import (
	"regexp"
	"strings"

	"github.com/YYCrazy/tapehub/internal/domain"
)

type Candidate struct {
	Instrument domain.Instrument `json:"instrument"`
	AssetType  *domain.AssetType `json:"asset_type"`
}
type ResolveResult struct {
	Query      string
	Candidates []Candidate
}

var (
	digitsRE = regexp.MustCompile(`^[0-9]+$`)
	usRE     = regexp.MustCompile(`^[A-Z]{1,5}(?:\.[A-Z])?$`)
	fxRE     = regexp.MustCompile(`^[A-Z]{6}$`)
	cryptoRE = regexp.MustCompile(`^[A-Z]{6,9}$`)
	suffixRE = regexp.MustCompile(`^([A-Z0-9]+)\.(SH|SZ|BJ|HK|US)$`)
	prefixRE = regexp.MustCompile(`^(SH|SZ|BJ)([0-9]{6})$`)
)

func ResolveInstruments(input, assetHint, exchangeHint string) ResolveResult {
	result := ResolveResult{Query: input, Candidates: []Candidate{}}
	value := strings.ToUpper(strings.TrimSpace(input))
	if value == "" {
		return result
	}
	add := func(code string, asset *domain.AssetType) {
		instrument, err := domain.ParseInstrument(code)
		if err != nil {
			return
		}
		if exchangeHint != "" && instrument.Exchange != strings.ToUpper(exchangeHint) {
			return
		}
		if assetHint != "" && (asset == nil || string(*asset) != assetHint) {
			return
		}
		for _, existing := range result.Candidates {
			if existing.Instrument.Code() == instrument.Code() && sameAsset(existing.AssetType, asset) {
				return
			}
		}
		result.Candidates = append(result.Candidates, Candidate{Instrument: instrument, AssetType: asset})
	}
	if instrument, err := domain.ParseInstrument(value); err == nil {
		if exchangeHint == "" || instrument.Exchange == strings.ToUpper(exchangeHint) {
			result.Candidates = append(result.Candidates, Candidate{Instrument: instrument})
		}
		return result
	}
	asset := func(value domain.AssetType) *domain.AssetType { return &value }
	if match := suffixRE.FindStringSubmatch(value); match != nil {
		markets := map[string]string{"SH": "CN-SSE", "SZ": "CN-SZSE", "BJ": "CN-BSE", "HK": "HK-HKEX"}
		if match[2] == "US" {
			for _, exchange := range []string{"NYSE", "NASDAQ", "CBOE"} {
				add("US-"+exchange+"-"+match[1], nil)
			}
		} else if match[2] == "HK" {
			add(markets[match[2]]+"-"+leftPad(match[1], 5), nil)
		} else {
			addCN(match[1], markets[match[2]], add)
		}
		return result
	}
	if match := prefixRE.FindStringSubmatch(value); match != nil {
		markets := map[string]string{"SH": "CN-SSE", "SZ": "CN-SZSE", "BJ": "CN-BSE"}
		addCN(match[2], markets[match[1]], add)
		return result
	}
	if digitsRE.MatchString(value) {
		if len(value) == 6 {
			addCN(value, "", add)
		} else if len(value) <= 5 {
			add("HK-HKEX-"+leftPad(value, 5), nil)
		}
		return result
	}
	if usRE.MatchString(value) {
		for _, exchange := range []string{"NYSE", "NASDAQ", "CBOE"} {
			add("US-"+exchange+"-"+value, nil)
		}
		return result
	}
	if fxRE.MatchString(value) {
		add("GLOBAL-OTC-"+value[:3]+"/"+value[3:], asset(domain.AssetForex))
		return result
	}
	if cryptoRE.MatchString(value) {
		for _, quote := range []string{"USDT", "USDC", "USD"} {
			if strings.HasSuffix(value, quote) && len(value) > len(quote) {
				add("GLOBAL-CRYPTO-"+strings.TrimSuffix(value, quote)+"/"+quote, asset(domain.AssetCrypto))
				break
			}
		}
	}
	return result
}

func addCN(value, fixed string, add func(string, *domain.AssetType)) {
	stock, index, etf := domain.AssetStock, domain.AssetIndex, domain.AssetETF
	addAt := func(exchange string, asset *domain.AssetType) {
		if fixed == "" || fixed == exchange {
			add(exchange+"-"+value, asset)
		}
	}
	switch {
	case strings.HasPrefix(value, "000"):
		addAt("CN-SSE", &index)
		addAt("CN-SZSE", &stock)
	case strings.HasPrefix(value, "399"):
		addAt("CN-SZSE", &index)
	case strings.HasPrefix(value, "6"):
		addAt("CN-SSE", &stock)
	case strings.HasPrefix(value, "5"):
		addAt("CN-SSE", &etf)
	case strings.HasPrefix(value, "3"), strings.HasPrefix(value, "001"), strings.HasPrefix(value, "002"), strings.HasPrefix(value, "003"):
		addAt("CN-SZSE", &stock)
	case strings.HasPrefix(value, "4"), strings.HasPrefix(value, "8"), strings.HasPrefix(value, "92"):
		addAt("CN-BSE", &stock)
	}
}
func leftPad(value string, length int) string {
	if len(value) >= length {
		return value
	}
	return strings.Repeat("0", length-len(value)) + value
}
func sameAsset(left, right *domain.AssetType) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
