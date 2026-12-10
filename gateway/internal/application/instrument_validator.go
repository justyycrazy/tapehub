package application

import (
	"fmt"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func (r *InstrumentResolver) ParseInstrument(value string, asset domain.AssetType) (domain.Instrument, error) {
	instrument, err := domain.ParseInstrument(value)
	if err != nil {
		return domain.Instrument{}, err
	}
	pair, err := r.validateInstrument(instrument, asset)
	if err != nil {
		return domain.Instrument{}, err
	}
	instrument.Pair = pair
	return instrument, nil
}

func (r *InstrumentResolver) ValidateInstrument(instrument domain.Instrument, asset domain.AssetType) error {
	_, err := r.validateInstrument(instrument, asset)
	return err
}

func (r *InstrumentResolver) SupportsStandardAsset(market string, asset domain.AssetType) bool {
	prefix := market + "-"
	for key, assets := range r.rules.standardInstruments {
		if strings.HasPrefix(key, prefix) && assets[asset] {
			return true
		}
	}
	return false
}

func (r *InstrumentResolver) SupportsStandardCombination(market, exchange string, asset domain.AssetType) bool {
	return r.rules.standardInstruments[market+"-"+exchange][asset]
}

func (r *InstrumentResolver) validateInstrument(instrument domain.Instrument, asset domain.AssetType) (*domain.CurrencyPair, error) {
	key := instrument.Market + "-" + instrument.Exchange
	if !r.rules.standardInstruments[key][asset] {
		return nil, fmt.Errorf("asset type %s does not apply to %s", asset, key)
	}
	for _, rule := range []compiledCurrencyPairRule{r.rules.forex, r.rules.crypto} {
		if asset == rule.asset && instrument.Market == rule.market && instrument.Exchange == rule.exchange {
			pair, ok := currencyPairParts(rule, instrument.Symbol)
			if !ok {
				return nil, fmt.Errorf("invalid %s symbol %q", asset, instrument.Symbol)
			}
			return pair, nil
		}
	}
	switch {
	case asset == r.rules.derivatives.contractAsset || r.rules.derivatives.continuousHintAssets[asset]:
		return nil, r.validateCNFuture(instrument, asset)
	case asset == r.rules.derivatives.etfOptionAsset:
		if instrument.Market == r.rules.derivatives.optionsMarket {
			for _, rule := range r.rules.derivatives.etfOptions {
				if instrument.Exchange == rule.exchange && rule.pattern.MatchString(instrument.Symbol) {
					return nil, nil
				}
			}
		}
		return nil, fmt.Errorf("invalid %s symbol %q for exchange %s", asset, instrument.Symbol, instrument.Exchange)
	case containsAsset(r.rules.derivatives.optionAssets, asset):
		inferred, _, ok := r.inferCNDerivativeAsset(instrument)
		if !ok || inferred != asset {
			return nil, fmt.Errorf("symbol %q does not match asset type %s", instrument.Symbol, asset)
		}
	default:
		if instrument.Market == r.rules.usStock.market && containsExchange(r.rules.usStock.exchanges, instrument.Exchange) && !r.rules.usStock.pattern.MatchString(instrument.Symbol) {
			return nil, fmt.Errorf("symbol %q does not match us_stock.pattern", instrument.Symbol)
		}
		if instrument.Market == r.rules.hkStock.market && instrument.Exchange == r.rules.hkStock.exchange {
			if !digitsRE.MatchString(instrument.Symbol) || len(instrument.Symbol) > r.rules.hkStock.maxDigits {
				return nil, fmt.Errorf("symbol %q does not match hk_stock digit rules", instrument.Symbol)
			}
		}
		if instrument.Market == r.rules.cnSecurity.market && r.rules.cnSecurity.assets[asset] {
			if !r.rules.cnSecurity.pattern.MatchString(instrument.Symbol) {
				return nil, fmt.Errorf("%s symbol does not match cn_security.pattern", asset)
			}
			if !r.cnSecurityMatches(instrument, asset) {
				return nil, fmt.Errorf("symbol %q does not match %s-%s", instrument.Symbol, instrument.Exchange, asset)
			}
		}
	}
	return nil, nil
}

func (r *InstrumentResolver) validateCNFuture(instrument domain.Instrument, asset domain.AssetType) error {
	if instrument.Market != r.rules.derivatives.futuresMarket {
		return fmt.Errorf("market %s does not match cn_futures.market %s", instrument.Market, r.rules.derivatives.futuresMarket)
	}
	pattern := r.rules.derivatives.continuous
	if asset == r.rules.derivatives.contractAsset {
		pattern = r.rules.derivatives.contract
	}
	match := pattern.FindStringSubmatch(instrument.Symbol)
	if match == nil {
		return fmt.Errorf("symbol %q does not match asset type %s", instrument.Symbol, asset)
	}
	product := namedCapture(pattern, match, "product")
	exchange, listed := r.rules.futuresProducts[product]
	if !listed {
		return fmt.Errorf("unknown CN futures product %q", product)
	}
	if exchange != instrument.Exchange {
		return fmt.Errorf("futures product %s belongs to %s, not %s", product, exchange, instrument.Exchange)
	}
	return nil
}

func (r *InstrumentResolver) cnSecurityMatches(instrument domain.Instrument, asset domain.AssetType) bool {
	for _, rule := range r.rules.cnSecurity.prefixes {
		if !strings.HasPrefix(instrument.Symbol, rule.prefix) {
			continue
		}
		for _, candidate := range rule.candidates {
			if candidate.Exchange == instrument.Exchange && candidate.AssetType == string(asset) {
				return true
			}
		}
		return false
	}
	return false
}

func containsAsset(assets []domain.AssetType, target domain.AssetType) bool {
	for _, asset := range assets {
		if asset == target {
			return true
		}
	}
	return false
}
