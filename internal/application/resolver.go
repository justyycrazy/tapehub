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
	digitsRE       = regexp.MustCompile(`^[0-9]+$`)
	usRE           = regexp.MustCompile(`^[A-Z]{1,5}(?:\.[A-Z])?$`)
	cnContractRE   = regexp.MustCompile(`^[A-Z]{1,2}[0-9]{4}$`)
	cnContinuousRE = regexp.MustCompile(`^[A-Z]{1,2}$`)
	cnOptionRE     = regexp.MustCompile(`^([A-Z]{1,2})[0-9]{4}[CP][0-9]+(?:\.[0-9]+)?$`)
	suffixRE       = regexp.MustCompile(`^([A-Z0-9]+)\.(SH|SZ|BJ|HK|US)$`)
	prefixRE       = regexp.MustCompile(`^(SH|SZ|BJ)([0-9]{6})$`)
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
	asset := func(value domain.AssetType) *domain.AssetType { return &value }
	if instrument, err := domain.ParseInstrument(value); err == nil {
		var pairAsset *domain.AssetType
		if instrument.Market == "GLOBAL" && instrument.Exchange == "OTC" {
			pairAsset = asset(domain.AssetForex)
		} else if instrument.Market == "GLOBAL" && instrument.Exchange == "CRYPTO" {
			pairAsset = asset(domain.AssetCrypto)
		}
		if pairAsset != nil {
			if err := domain.ValidateRequestSymbol(*pairAsset, instrument); err != nil {
				return result
			}
			add(value, pairAsset)
			return result
		}
		if instrument.Market == "US" || instrument.Market == "HK" {
			add(value, asset(domain.AssetStock))
			return result
		}
		if instrument.Market == "CN" {
			if instrument.Exchange == "CSI" {
				add(value, asset(domain.AssetIndex))
				return result
			}
			if len(instrument.Symbol) == 6 && digitsRE.MatchString(instrument.Symbol) {
				addCN(instrument.Symbol, instrument.Market+"-"+instrument.Exchange, add)
				return result
			}
			if inferred, ok := inferCNDerivativeAsset(instrument); ok {
				if inferred == domain.AssetContinuous && assetHint == string(domain.AssetWeightedIndex) {
					inferred = domain.AssetWeightedIndex
				}
				if err := domain.ValidateRequestSymbol(inferred, instrument); err != nil {
					return result
				}
				add(value, asset(inferred))
				return result
			}
		}
		if assetHint != "" {
			parsed, err := domain.ParseAssetType(assetHint)
			if err != nil {
				return result
			}
			if err := domain.ValidateRequestSymbol(parsed, instrument); err != nil {
				return result
			}
			add(value, &parsed)
			return result
		}
		add(value, nil)
		return result
	}
	if match := suffixRE.FindStringSubmatch(value); match != nil {
		markets := map[string]string{"SH": "CN-SSE", "SZ": "CN-SZSE", "BJ": "CN-BSE", "HK": "HK-HKEX"}
		if match[2] == "US" {
			for _, exchange := range []string{"NYSE", "NASDAQ", "CBOE"} {
				add("US-"+exchange+"-"+match[1], asset(domain.AssetStock))
			}
		} else if match[2] == "HK" {
			add(markets[match[2]]+"-"+leftPad(match[1], 5), asset(domain.AssetStock))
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
			add("HK-HKEX-"+leftPad(value, 5), asset(domain.AssetStock))
		}
		return result
	}
	if usRE.MatchString(value) {
		for _, exchange := range []string{"NYSE", "NASDAQ", "CBOE"} {
			add("US-"+exchange+"-"+value, asset(domain.AssetStock))
		}
	}
	if _, _, err := domain.SplitPair(domain.AssetForex, value); err == nil {
		add("GLOBAL-OTC-"+value, asset(domain.AssetForex))
	}
	if _, _, err := domain.SplitPair(domain.AssetCrypto, value); err == nil {
		add("GLOBAL-CRYPTO-"+value, asset(domain.AssetCrypto))
	}
	return result
}

func inferCNDerivativeAsset(instrument domain.Instrument) (domain.AssetType, bool) {
	symbol := instrument.Symbol
	if len(symbol) == 8 && digitsRE.MatchString(symbol) {
		if instrument.Exchange == "SSE" && strings.HasPrefix(symbol, "1") {
			return domain.AssetETFOption, true
		}
		if instrument.Exchange == "SZSE" && strings.HasPrefix(symbol, "9") {
			return domain.AssetETFOption, true
		}
	}
	if cnContinuousRE.MatchString(symbol) {
		return domain.AssetContinuous, true
	}
	if cnContractRE.MatchString(symbol) {
		return domain.AssetContract, true
	}
	if match := cnOptionRE.FindStringSubmatch(symbol); match != nil {
		product := match[1]
		if strings.HasPrefix(product, "I") {
			if len(product) == 1 {
				return domain.AssetCommodityOption, true
			}
			return domain.AssetIndexOption, true
		}
		if instrument.Exchange == "CFFEX" {
			return domain.AssetIndexOption, true
		}
		return domain.AssetCommodityOption, true
	}
	return "", false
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
	case strings.HasPrefix(value, "159"):
		addAt("CN-SZSE", &etf)
	case strings.HasPrefix(value, "3"), strings.HasPrefix(value, "001"), strings.HasPrefix(value, "002"), strings.HasPrefix(value, "003"):
		addAt("CN-SZSE", &stock)
	case strings.HasPrefix(value, "899"):
		addAt("CN-BSE", &index)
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
