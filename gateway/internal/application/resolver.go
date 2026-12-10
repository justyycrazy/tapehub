package application

import (
	"regexp"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

type Candidate struct {
	Instrument domain.Instrument `json:"instrument"`
	AssetType  *domain.AssetType `json:"asset_type"`
}
type ResolveResult struct {
	Query      string
	Candidates []Candidate
}

var digitsRE = regexp.MustCompile(`^[0-9]+$`)

func (r *InstrumentResolver) Resolve(input, assetHint, exchangeHint string) ResolveResult {
	result := ResolveResult{Query: input, Candidates: []Candidate{}}
	value := strings.ToUpper(strings.TrimSpace(input))
	if value == "" {
		return result
	}
	exchangeHint = strings.ToUpper(exchangeHint)
	add := func(code string, asset *domain.AssetType) {
		instrument, err := domain.ParseInstrument(code)
		if err != nil || asset == nil {
			return
		}
		pair, err := r.validateInstrument(instrument, *asset)
		if err != nil {
			return
		}
		instrument.Pair = pair
		if exchangeHint != "" && instrument.Exchange != exchangeHint {
			return
		}
		if assetHint != "" && string(*asset) != assetHint {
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
		if pair := r.currencyPairForInstrument(instrument); pair != nil {
			pairAsset := pair.asset
			add(value, &pairAsset)
			return result
		}
		if instrument.Market == r.rules.usStock.market && containsExchange(r.rules.usStock.exchanges, instrument.Exchange) {
			add(value, asset(r.rules.usStock.asset))
			return result
		}
		if instrument.Market == r.rules.hkStock.market && instrument.Exchange == r.rules.hkStock.exchange {
			add(value, asset(r.rules.hkStock.asset))
			return result
		}
		if instrument.Market == r.rules.cnSecurity.market && r.rules.cnSecurity.pattern.MatchString(instrument.Symbol) {
			r.addCN(instrument.Symbol, instrument.Exchange, add)
			return result
		}
		if instrument.Market == r.rules.derivatives.futuresMarket || instrument.Market == r.rules.derivatives.optionsMarket {
			if inferred, _, ok := r.inferCNDerivativeAsset(instrument); ok {
				if inferred == r.rules.derivatives.continuousAsset {
					inferred = r.continuousAssetForHint(assetHint)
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
			add(value, &parsed)
			return result
		}
		return result
	}
	if dot := strings.LastIndex(value, "."); dot > 0 && dot < len(value)-1 {
		symbol, suffix := value[:dot], value[dot+1:]
		if alias, ok := r.rules.suffixes[suffix]; ok && r.rules.aliasSymbolPattern.MatchString(symbol) {
			switch alias.Generator {
			case "us-stock":
				for _, exchange := range r.rules.usStock.exchanges {
					add(domain.FormatInstrumentCode(alias.Market, exchange, symbol), asset(r.rules.usStock.asset))
				}
			case "hk-stock":
				add(domain.FormatInstrumentCode(alias.Market, alias.Exchange, leftPad(symbol, r.rules.hkStock.symbolWidth)), asset(r.rules.hkStock.asset))
			case "cn-security":
				r.addCN(symbol, alias.Exchange, add)
			}
			return result
		}
	}
	for _, prefix := range r.rules.prefixOrder {
		if !strings.HasPrefix(value, prefix) {
			continue
		}
		symbol := strings.TrimPrefix(value, prefix)
		if r.rules.cnSecurity.pattern.MatchString(symbol) {
			r.addCN(symbol, r.rules.prefixes[prefix], add)
			return result
		}
	}
	if digitsRE.MatchString(value) {
		if r.rules.cnSecurity.pattern.MatchString(value) {
			r.addCN(value, "", add)
		} else if len(value) <= r.rules.hkStock.maxDigits {
			add(domain.FormatInstrumentCode(r.rules.hkStock.market, r.rules.hkStock.exchange, leftPad(value, r.rules.hkStock.symbolWidth)), asset(r.rules.hkStock.asset))
		}
		return result
	}
	if match := r.rules.derivatives.continuous.FindStringSubmatch(value); match != nil {
		product := namedCapture(r.rules.derivatives.continuous, match, "product")
		if exchange, ok := r.rules.futuresProducts[product]; ok {
			inferred := r.continuousAssetForHint(assetHint)
			add(domain.FormatInstrumentCode(r.rules.derivatives.futuresMarket, exchange, value), asset(inferred))
		}
	}
	if match := r.rules.derivatives.contract.FindStringSubmatch(value); match != nil {
		product := namedCapture(r.rules.derivatives.contract, match, "product")
		if exchange, ok := r.rules.futuresProducts[product]; ok {
			add(domain.FormatInstrumentCode(r.rules.derivatives.futuresMarket, exchange, value), asset(r.rules.derivatives.contractAsset))
		}
	}
	if r.rules.usStock.bareWithExchange && containsExchange(r.rules.usStock.exchanges, exchangeHint) && r.rules.usStock.pattern.MatchString(value) {
		add(domain.FormatInstrumentCode(r.rules.usStock.market, exchangeHint, value), asset(r.rules.usStock.asset))
	}
	if currencyPairMatches(r.rules.forex, value) {
		add(domain.FormatInstrumentCode(r.rules.forex.market, r.rules.forex.exchange, value), asset(r.rules.forex.asset))
	}
	if currencyPairMatches(r.rules.crypto, value) {
		add(domain.FormatInstrumentCode(r.rules.crypto.market, r.rules.crypto.exchange, value), asset(r.rules.crypto.asset))
	}
	return result
}

func (r *InstrumentResolver) continuousAssetForHint(assetHint string) domain.AssetType {
	if hinted := domain.AssetType(assetHint); r.rules.derivatives.continuousHintAssets[hinted] {
		return hinted
	}
	return r.rules.derivatives.continuousAsset
}

func (r *InstrumentResolver) currencyPairForInstrument(instrument domain.Instrument) *compiledCurrencyPairRule {
	if instrument.Market == r.rules.forex.market && instrument.Exchange == r.rules.forex.exchange {
		return &r.rules.forex
	}
	if instrument.Market == r.rules.crypto.market && instrument.Exchange == r.rules.crypto.exchange {
		return &r.rules.crypto
	}
	return nil
}

func currencyPairMatches(rule compiledCurrencyPairRule, symbol string) bool {
	_, ok := currencyPairParts(rule, symbol)
	return ok
}

func currencyPairParts(rule compiledCurrencyPairRule, symbol string) (*domain.CurrencyPair, bool) {
	match := rule.pattern.FindStringSubmatch(symbol)
	if match == nil {
		return nil, false
	}
	base := namedCapture(rule.pattern, match, "base")
	quote := namedCapture(rule.pattern, match, "quote")
	if base == "" || quote == "" {
		return nil, false
	}
	if rule.requireDistinct && base == quote {
		return nil, false
	}
	if len(rule.currencies) != 0 && (!rule.currencies[base] || !rule.currencies[quote]) {
		return nil, false
	}
	return &domain.CurrencyPair{Base: base, Quote: quote}, true
}

func (r *InstrumentResolver) inferCNDerivativeAsset(instrument domain.Instrument) (domain.AssetType, []string, bool) {
	if instrument.Market == r.rules.derivatives.optionsMarket {
		for _, rule := range r.rules.derivatives.etfOptions {
			if instrument.Exchange == rule.exchange && rule.pattern.MatchString(instrument.Symbol) {
				return r.rules.derivatives.etfOptionAsset, nil, true
			}
		}
	}
	if instrument.Market == r.rules.derivatives.futuresMarket {
		if match := r.rules.derivatives.continuous.FindStringSubmatch(instrument.Symbol); match != nil {
			return r.rules.derivatives.continuousAsset, match, true
		}
		if match := r.rules.derivatives.contract.FindStringSubmatch(instrument.Symbol); match != nil {
			return r.rules.derivatives.contractAsset, match, true
		}
	}
	if instrument.Market == r.rules.derivatives.optionsMarket {
		if match := r.rules.derivatives.option.FindStringSubmatch(instrument.Symbol); match != nil {
			product := namedCapture(r.rules.derivatives.option, match, "product")
			exchange, listed := r.rules.derivatives.optionProducts[product]
			if !listed {
				exchange, listed = r.rules.futuresProducts[product]
			}
			if !listed || exchange != instrument.Exchange {
				return "", nil, false
			}
			asset, ok := r.optionAssetForExchange(instrument.Market, exchange)
			if !ok {
				return "", nil, false
			}
			return asset, match, true
		}
	}
	return "", nil, false
}

func (r *InstrumentResolver) optionAssetForExchange(market, exchange string) (domain.AssetType, bool) {
	assets := r.rules.standardInstruments[market+"-"+exchange]
	var matched domain.AssetType
	count := 0
	for _, asset := range r.rules.derivatives.optionAssets {
		if assets[asset] {
			matched = asset
			count++
		}
	}
	return matched, count == 1
}

func (r *InstrumentResolver) addCN(value, fixedExchange string, add func(string, *domain.AssetType)) {
	for _, rule := range r.rules.cnSecurity.prefixes {
		if !strings.HasPrefix(value, rule.prefix) {
			continue
		}
		for _, candidate := range rule.candidates {
			if fixedExchange != "" && fixedExchange != candidate.Exchange {
				continue
			}
			asset := domain.AssetType(candidate.AssetType)
			add(domain.FormatInstrumentCode(r.rules.cnSecurity.market, candidate.Exchange, value), &asset)
		}
		return
	}
}

func containsExchange(exchanges []string, target string) bool {
	for _, exchange := range exchanges {
		if exchange == target {
			return true
		}
	}
	return false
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
