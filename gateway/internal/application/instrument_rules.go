package application

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

type InstrumentResolver struct {
	rules compiledInstrumentRules
}

type instrumentAlias struct {
	Market    string `yaml:"market"`
	Exchange  string `yaml:"exchange"`
	Generator string `yaml:"generator"`
}

type usStockRule struct {
	Market           string   `yaml:"market"`
	AssetType        string   `yaml:"asset_type"`
	Pattern          string   `yaml:"pattern"`
	Exchanges        []string `yaml:"exchanges"`
	BareWithExchange bool     `yaml:"bare_with_exchange"`
}

type hkStockRule struct {
	Market      string `yaml:"market"`
	Exchange    string `yaml:"exchange"`
	AssetType   string `yaml:"asset_type"`
	MaxDigits   int    `yaml:"max_digits"`
	SymbolWidth int    `yaml:"symbol_width"`
}

type currencyPairRule struct {
	Market          string   `yaml:"market"`
	Exchange        string   `yaml:"exchange"`
	AssetType       string   `yaml:"asset_type"`
	Pattern         string   `yaml:"pattern"`
	CurrencyPattern string   `yaml:"currency_pattern"`
	RequireDistinct bool     `yaml:"require_distinct"`
	Currencies      []string `yaml:"currencies"`
}

type compiledCurrencyPairRule struct {
	market          string
	exchange        string
	asset           domain.AssetType
	pattern         *regexp.Regexp
	requireDistinct bool
	currencies      map[string]bool
}

type standardInstrumentRule struct {
	Market     string   `yaml:"market"`
	Exchange   string   `yaml:"exchange"`
	AssetTypes []string `yaml:"asset_types"`
}

type cnSecurityCandidate struct {
	Exchange  string `yaml:"exchange"`
	AssetType string `yaml:"asset_type"`
}

type cnSecurityPrefixRule struct {
	Prefixes   []string              `yaml:"prefixes"`
	Candidates []cnSecurityCandidate `yaml:"candidates"`
}

type cnSecurityRule struct {
	Market  string                 `yaml:"market"`
	Pattern string                 `yaml:"pattern"`
	Rules   []cnSecurityPrefixRule `yaml:"rules"`
}

type cnSecurityPrefix struct {
	prefix     string
	candidates []cnSecurityCandidate
}

type compiledCNSecurityRules struct {
	market   string
	pattern  *regexp.Regexp
	prefixes []cnSecurityPrefix
	assets   map[domain.AssetType]bool
}

type etfOptionRule struct {
	Exchange string `yaml:"exchange"`
	Pattern  string `yaml:"pattern"`
}

type instrumentAliasGroup struct {
	SymbolPattern string                     `yaml:"symbol_pattern"`
	Suffixes      map[string]instrumentAlias `yaml:"suffixes"`
	Prefixes      map[string]string          `yaml:"prefixes"`
}

type cnFuturesRule struct {
	Market                   string            `yaml:"market"`
	ContinuousPattern        string            `yaml:"continuous_pattern"`
	ContinuousAssetType      string            `yaml:"continuous_asset_type"`
	ContinuousHintAssetTypes []string          `yaml:"continuous_hint_asset_types"`
	ContractPattern          string            `yaml:"contract_pattern"`
	ContractAssetType        string            `yaml:"contract_asset_type"`
	Products                 map[string]string `yaml:"products"`
}

type cnOptionRule struct {
	Market       string            `yaml:"market"`
	Pattern      string            `yaml:"pattern"`
	AssetTypes   []string          `yaml:"asset_types"`
	ETFAssetType string            `yaml:"etf_asset_type"`
	Products     map[string]string `yaml:"products"`
	ETFOptions   []etfOptionRule   `yaml:"etf_options"`
}

type compiledETFOptionRule struct {
	exchange string
	pattern  *regexp.Regexp
}

type compiledDerivativeRules struct {
	futuresMarket        string
	optionsMarket        string
	continuous           *regexp.Regexp
	continuousAsset      domain.AssetType
	continuousHintAssets map[domain.AssetType]bool
	contract             *regexp.Regexp
	contractAsset        domain.AssetType
	option               *regexp.Regexp
	optionAssets         []domain.AssetType
	etfOptionAsset       domain.AssetType
	optionProducts       map[string]string
	etfOptions           []compiledETFOptionRule
}

type compiledUSStockRule struct {
	market           string
	asset            domain.AssetType
	pattern          *regexp.Regexp
	exchanges        []string
	bareWithExchange bool
}

type compiledHKStockRule struct {
	market      string
	exchange    string
	asset       domain.AssetType
	maxDigits   int
	symbolWidth int
}

type instrumentRuleDocument struct {
	Version             int                      `yaml:"version"`
	Aliases             instrumentAliasGroup     `yaml:"aliases"`
	StandardInstruments []standardInstrumentRule `yaml:"standard_instruments"`
	USStock             usStockRule              `yaml:"us_stock"`
	HKStock             hkStockRule              `yaml:"hk_stock"`
	Forex               currencyPairRule         `yaml:"forex"`
	Crypto              currencyPairRule         `yaml:"crypto"`
	CNSecurity          cnSecurityRule           `yaml:"cn_security"`
	CNFutures           cnFuturesRule            `yaml:"cn_futures"`
	CNOptions           cnOptionRule             `yaml:"cn_options"`
}

type compiledInstrumentRules struct {
	aliasSymbolPattern  *regexp.Regexp
	suffixes            map[string]instrumentAlias
	prefixes            map[string]string
	prefixOrder         []string
	standardInstruments map[string]map[domain.AssetType]bool
	usStock             compiledUSStockRule
	hkStock             compiledHKStockRule
	forex               compiledCurrencyPairRule
	crypto              compiledCurrencyPairRule
	cnSecurity          compiledCNSecurityRules
	derivatives         compiledDerivativeRules
	futuresProducts     map[string]string
}

func LoadInstrumentResolver(files fs.FS, path string) (*InstrumentResolver, error) {
	content, err := fs.ReadFile(files, path)
	if err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var document instrumentRuleDocument
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("parse %s: multiple YAML documents", path)
		}
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	rules, err := compileInstrumentRules(document)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", path, err)
	}
	return &InstrumentResolver{rules: rules}, nil
}

// StandardCombinations 返回 standard_instruments 声明的 market-exchange → 资产类型，资产类型按字典序。
func (r *InstrumentResolver) StandardCombinations() map[string][]string {
	result := map[string][]string{}
	for key, assets := range r.rules.standardInstruments {
		for asset := range assets {
			result[key] = append(result[key], string(asset))
		}
		sort.Strings(result[key])
	}
	return result
}

// CNSecurityCandidate 是 CN 证券号段规则命中后生成的候选：交易所与资产类型。
type CNSecurityCandidate struct {
	Exchange  string
	AssetType domain.AssetType
}

// CNSecurityPrefixRule 是 CN 证券的一条号段规则。
type CNSecurityPrefixRule struct {
	Prefix     string
	Candidates []CNSecurityCandidate
}

// CNSecurityPrefixRules 返回 cn_security 的号段规则，顺序即解析时的匹配顺序：长号段优先，同长按字典序。
func (r *InstrumentResolver) CNSecurityPrefixRules() []CNSecurityPrefixRule {
	result := make([]CNSecurityPrefixRule, 0, len(r.rules.cnSecurity.prefixes))
	for _, rule := range r.rules.cnSecurity.prefixes {
		candidates := make([]CNSecurityCandidate, 0, len(rule.candidates))
		for _, candidate := range rule.candidates {
			candidates = append(candidates, CNSecurityCandidate{Exchange: candidate.Exchange, AssetType: domain.MustAssetType(candidate.AssetType)})
		}
		result = append(result, CNSecurityPrefixRule{Prefix: rule.prefix, Candidates: candidates})
	}
	return result
}

// ForexCurrencies 返回 forex 允许的币种，按字典序。
func (r *InstrumentResolver) ForexCurrencies() []string {
	result := make([]string, 0, len(r.rules.forex.currencies))
	for currency := range r.rules.forex.currencies {
		result = append(result, currency)
	}
	sort.Strings(result)
	return result
}

func compileInstrumentRules(document instrumentRuleDocument) (compiledInstrumentRules, error) {
	if document.Version != 1 {
		return compiledInstrumentRules{}, fmt.Errorf("unsupported version %d", document.Version)
	}
	aliasSymbolPattern, err := compileRulePattern("aliases.symbol_pattern", document.Aliases.SymbolPattern)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	if len(document.Aliases.Suffixes) == 0 || len(document.Aliases.Prefixes) == 0 {
		return compiledInstrumentRules{}, fmt.Errorf("suffixes and prefixes must not be empty")
	}
	for suffix, alias := range document.Aliases.Suffixes {
		if suffix == "" || strings.Contains(suffix, ".") {
			return compiledInstrumentRules{}, fmt.Errorf("invalid suffix %q", suffix)
		}
		if err := validateAlias(alias); err != nil {
			return compiledInstrumentRules{}, fmt.Errorf("suffix %s: %w", suffix, err)
		}
	}
	prefixOrder := make([]string, 0, len(document.Aliases.Prefixes))
	for prefix := range document.Aliases.Prefixes {
		if prefix == "" || strings.Contains(prefix, ".") {
			return compiledInstrumentRules{}, fmt.Errorf("invalid prefix %q", prefix)
		}
		prefixOrder = append(prefixOrder, prefix)
	}
	sort.Slice(prefixOrder, func(i, j int) bool {
		if len(prefixOrder[i]) != len(prefixOrder[j]) {
			return len(prefixOrder[i]) > len(prefixOrder[j])
		}
		return prefixOrder[i] < prefixOrder[j]
	})
	forex, err := compileCurrencyPair("forex", document.Forex, domain.MustAssetType("forex"))
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	crypto, err := compileCurrencyPair("crypto", document.Crypto, domain.MustAssetType("crypto"))
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	if forex.market == crypto.market && forex.exchange == crypto.exchange {
		return compiledInstrumentRules{}, fmt.Errorf("forex and crypto must use different instrument namespaces")
	}
	standardInstruments, err := compileStandardInstruments(document.StandardInstruments)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	for _, pair := range []compiledCurrencyPairRule{forex, crypto} {
		if err := addStandardCombination(standardInstruments, pair.market, pair.exchange, pair.asset); err != nil {
			return compiledInstrumentRules{}, err
		}
	}
	usStock, err := compileUSStock(document.USStock, standardInstruments)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	hkStock, err := compileHKStock(document.HKStock, standardInstruments)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	cnSecurity, err := compileCNSecurity(document.CNSecurity, standardInstruments)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	derivatives, products, err := compileCNDerivatives(document.CNFutures, document.CNOptions, standardInstruments)
	if err != nil {
		return compiledInstrumentRules{}, err
	}
	for suffix, alias := range document.Aliases.Suffixes {
		if err := validateAliasTarget(alias, usStock, hkStock, cnSecurity, standardInstruments); err != nil {
			return compiledInstrumentRules{}, fmt.Errorf("suffix %s: %w", suffix, err)
		}
	}
	for prefix, exchange := range document.Aliases.Prefixes {
		if len(standardInstruments[cnSecurity.market+"-"+exchange]) == 0 {
			return compiledInstrumentRules{}, fmt.Errorf("prefix %s has no standard instruments for exchange %q", prefix, exchange)
		}
	}
	return compiledInstrumentRules{
		aliasSymbolPattern:  aliasSymbolPattern,
		suffixes:            document.Aliases.Suffixes,
		prefixes:            document.Aliases.Prefixes,
		prefixOrder:         prefixOrder,
		standardInstruments: standardInstruments,
		usStock:             usStock,
		hkStock:             hkStock,
		forex:               forex,
		crypto:              crypto,
		cnSecurity:          cnSecurity,
		derivatives:         derivatives,
		futuresProducts:     products,
	}, nil
}

func compileStandardInstruments(entries []standardInstrumentRule) (map[string]map[domain.AssetType]bool, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("standard_instruments must not be empty")
	}
	combinations := map[string]map[domain.AssetType]bool{}
	for _, entry := range entries {
		if len(entry.AssetTypes) == 0 {
			return nil, fmt.Errorf("standard_instruments.asset_types must not be empty for %s-%s", entry.Market, entry.Exchange)
		}
		if _, err := domain.ParseInstrument(domain.FormatInstrumentCode(entry.Market, entry.Exchange, "A")); err != nil {
			return nil, fmt.Errorf("standard_instruments: %w", err)
		}
		for _, value := range entry.AssetTypes {
			asset, err := domain.ParseAssetType(value)
			if err != nil {
				return nil, fmt.Errorf("standard_instruments: %w", err)
			}
			if err := addStandardCombination(combinations, entry.Market, entry.Exchange, asset); err != nil {
				return nil, err
			}
		}
	}
	return combinations, nil
}

func addStandardCombination(combinations map[string]map[domain.AssetType]bool, market, exchange string, asset domain.AssetType) error {
	key := market + "-" + exchange
	if combinations[key] == nil {
		combinations[key] = map[domain.AssetType]bool{}
	}
	if combinations[key][asset] {
		return fmt.Errorf("duplicate standard instrument combination %s/%s", key, asset)
	}
	combinations[key][asset] = true
	return nil
}

func compileCurrencyPair(name string, rule currencyPairRule, expectedAsset domain.AssetType) (compiledCurrencyPairRule, error) {
	asset, err := domain.ParseAssetType(rule.AssetType)
	if err != nil || asset != expectedAsset {
		return compiledCurrencyPairRule{}, fmt.Errorf("%s.asset_type must be %s", name, expectedAsset)
	}
	pattern, err := compileRulePattern(name+".pattern", rule.Pattern, "base", "quote")
	if err != nil {
		return compiledCurrencyPairRule{}, err
	}
	if _, err := domain.ParseInstrument(domain.FormatInstrumentCode(rule.Market, rule.Exchange, "ABC")); err != nil {
		return compiledCurrencyPairRule{}, fmt.Errorf("%s namespace: %w", name, err)
	}
	compiled := compiledCurrencyPairRule{market: rule.Market, exchange: rule.Exchange, asset: asset, pattern: pattern, requireDistinct: rule.RequireDistinct}
	if expectedAsset == domain.MustAssetType("crypto") {
		if len(rule.Currencies) != 0 || rule.CurrencyPattern != "" {
			return compiledCurrencyPairRule{}, fmt.Errorf("crypto currency rules are not supported")
		}
		return compiled, nil
	}
	if len(rule.Currencies) == 0 {
		return compiledCurrencyPairRule{}, fmt.Errorf("forex.currencies must not be empty")
	}
	currencyPattern, err := compileRulePattern("forex.currency_pattern", rule.CurrencyPattern)
	if err != nil {
		return compiledCurrencyPairRule{}, err
	}
	compiled.currencies = map[string]bool{}
	for _, currency := range rule.Currencies {
		if !currencyPattern.MatchString(currency) {
			return compiledCurrencyPairRule{}, fmt.Errorf("invalid forex currency %q", currency)
		}
		if compiled.currencies[currency] {
			return compiledCurrencyPairRule{}, fmt.Errorf("duplicate forex currency %q", currency)
		}
		compiled.currencies[currency] = true
	}
	return compiled, nil
}

func compileUSStock(rule usStockRule, combinations map[string]map[domain.AssetType]bool) (compiledUSStockRule, error) {
	asset, err := domain.ParseAssetType(rule.AssetType)
	if err != nil {
		return compiledUSStockRule{}, fmt.Errorf("us_stock.asset_type: %w", err)
	}
	pattern, err := compileRulePattern("us_stock.pattern", rule.Pattern)
	if err != nil {
		return compiledUSStockRule{}, err
	}
	if len(rule.Exchanges) == 0 {
		return compiledUSStockRule{}, fmt.Errorf("us_stock.exchanges must not be empty")
	}
	seenExchanges := map[string]bool{}
	for _, exchange := range rule.Exchanges {
		if seenExchanges[exchange] {
			return compiledUSStockRule{}, fmt.Errorf("duplicate US exchange %s", exchange)
		}
		seenExchanges[exchange] = true
		if !combinations[rule.Market+"-"+exchange][asset] {
			return compiledUSStockRule{}, fmt.Errorf("us_stock exchange %s does not declare asset type %s", exchange, asset)
		}
	}
	return compiledUSStockRule{market: rule.Market, asset: asset, pattern: pattern, exchanges: append([]string(nil), rule.Exchanges...), bareWithExchange: rule.BareWithExchange}, nil
}

func compileHKStock(rule hkStockRule, combinations map[string]map[domain.AssetType]bool) (compiledHKStockRule, error) {
	asset, err := domain.ParseAssetType(rule.AssetType)
	if err != nil {
		return compiledHKStockRule{}, fmt.Errorf("hk_stock.asset_type: %w", err)
	}
	if rule.MaxDigits < 1 || rule.SymbolWidth < rule.MaxDigits {
		return compiledHKStockRule{}, fmt.Errorf("invalid hk_stock digit limits")
	}
	if !combinations[rule.Market+"-"+rule.Exchange][asset] {
		return compiledHKStockRule{}, fmt.Errorf("hk_stock namespace does not declare asset type %s", asset)
	}
	if _, err := domain.ParseInstrument(domain.FormatInstrumentCode(rule.Market, rule.Exchange, strings.Repeat("0", rule.SymbolWidth))); err != nil {
		return compiledHKStockRule{}, fmt.Errorf("hk_stock symbol_width: %w", err)
	}
	return compiledHKStockRule{market: rule.Market, exchange: rule.Exchange, asset: asset, maxDigits: rule.MaxDigits, symbolWidth: rule.SymbolWidth}, nil
}

func validateAlias(alias instrumentAlias) error {
	switch alias.Generator {
	case "cn-security", "hk-stock":
		if alias.Market == "" || alias.Exchange == "" {
			return fmt.Errorf("market and exchange are required for %s", alias.Generator)
		}
	case "us-stock":
		if alias.Market == "" || alias.Exchange != "" {
			return fmt.Errorf("us-stock suffix requires a market and no fixed exchange")
		}
	default:
		return fmt.Errorf("unknown generator %q", alias.Generator)
	}
	_, err := domain.ParseInstrument(domain.FormatInstrumentCode(alias.Market, alias.Exchange, "A"))
	if alias.Exchange == "" {
		_, err = domain.ParseInstrument(domain.FormatInstrumentCode(alias.Market, "X", "A"))
	}
	return err
}

func validateAliasTarget(alias instrumentAlias, us compiledUSStockRule, hk compiledHKStockRule, cn compiledCNSecurityRules, combinations map[string]map[domain.AssetType]bool) error {
	switch alias.Generator {
	case "us-stock":
		if alias.Market != us.market {
			return fmt.Errorf("market %s does not match us_stock.market %s", alias.Market, us.market)
		}
	case "hk-stock":
		if alias.Market != hk.market || alias.Exchange != hk.exchange {
			return fmt.Errorf("namespace does not match hk_stock")
		}
	case "cn-security":
		if alias.Market != cn.market || len(combinations[alias.Market+"-"+alias.Exchange]) == 0 {
			return fmt.Errorf("namespace is not declared by cn_security and standard_instruments")
		}
	}
	return nil
}

func compileCNSecurity(entry cnSecurityRule, combinations map[string]map[domain.AssetType]bool) (compiledCNSecurityRules, error) {
	pattern, err := compileRulePattern("cn_security.pattern", entry.Pattern)
	if err != nil {
		return compiledCNSecurityRules{}, err
	}
	if len(entry.Rules) == 0 {
		return compiledCNSecurityRules{}, fmt.Errorf("cn_security.rules must not be empty")
	}
	compiled := compiledCNSecurityRules{market: entry.Market, pattern: pattern, assets: map[domain.AssetType]bool{}}
	seen := map[string]bool{}
	for _, rule := range entry.Rules {
		if len(rule.Candidates) == 0 {
			return compiledCNSecurityRules{}, fmt.Errorf("cn_security candidates must not be empty")
		}
		for _, candidate := range rule.Candidates {
			asset, err := domain.ParseAssetType(candidate.AssetType)
			if err != nil {
				return compiledCNSecurityRules{}, fmt.Errorf("invalid cn_security asset_type %q", candidate.AssetType)
			}
			if !combinations[entry.Market+"-"+candidate.Exchange][asset] {
				return compiledCNSecurityRules{}, fmt.Errorf("cn_security candidate %s-%s/%s is not a standard instrument", entry.Market, candidate.Exchange, asset)
			}
			compiled.assets[asset] = true
		}
		for _, prefix := range rule.Prefixes {
			if prefix == "" || !digitsRE.MatchString(prefix) {
				return compiledCNSecurityRules{}, fmt.Errorf("invalid cn_security prefix %q", prefix)
			}
			if seen[prefix] {
				return compiledCNSecurityRules{}, fmt.Errorf("duplicate cn_security prefix %q", prefix)
			}
			seen[prefix] = true
			compiled.prefixes = append(compiled.prefixes, cnSecurityPrefix{prefix: prefix, candidates: rule.Candidates})
		}
	}
	sort.Slice(compiled.prefixes, func(i, j int) bool {
		if len(compiled.prefixes[i].prefix) != len(compiled.prefixes[j].prefix) {
			return len(compiled.prefixes[i].prefix) > len(compiled.prefixes[j].prefix)
		}
		return compiled.prefixes[i].prefix < compiled.prefixes[j].prefix
	})
	return compiled, nil
}

func compileCNDerivatives(futures cnFuturesRule, options cnOptionRule, combinations map[string]map[domain.AssetType]bool) (compiledDerivativeRules, map[string]string, error) {
	continuous, err := compileRulePattern("continuous_pattern", futures.ContinuousPattern, "product")
	if err != nil {
		return compiledDerivativeRules{}, nil, err
	}
	contract, err := compileRulePattern("contract_pattern", futures.ContractPattern, "product", "year", "month")
	if err != nil {
		return compiledDerivativeRules{}, nil, err
	}
	option, err := compileRulePattern("cn_options.pattern", options.Pattern, "product")
	if err != nil {
		return compiledDerivativeRules{}, nil, err
	}
	continuousAsset, err := domain.ParseAssetType(futures.ContinuousAssetType)
	if err != nil {
		return compiledDerivativeRules{}, nil, fmt.Errorf("cn_futures.continuous_asset_type: %w", err)
	}
	contractAsset, err := domain.ParseAssetType(futures.ContractAssetType)
	if err != nil {
		return compiledDerivativeRules{}, nil, fmt.Errorf("cn_futures.contract_asset_type: %w", err)
	}
	continuousHintAssets := map[domain.AssetType]bool{}
	for _, value := range futures.ContinuousHintAssetTypes {
		asset, err := domain.ParseAssetType(value)
		if err != nil {
			return compiledDerivativeRules{}, nil, fmt.Errorf("cn_futures.continuous_hint_asset_types: %w", err)
		}
		if continuousHintAssets[asset] {
			return compiledDerivativeRules{}, nil, fmt.Errorf("duplicate continuous hint asset type %s", asset)
		}
		continuousHintAssets[asset] = true
	}
	if !continuousHintAssets[continuousAsset] {
		return compiledDerivativeRules{}, nil, fmt.Errorf("continuous_hint_asset_types must include %s", continuousAsset)
	}
	optionAssets, err := parseRuleAssets("cn_options.asset_types", options.AssetTypes)
	if err != nil {
		return compiledDerivativeRules{}, nil, err
	}
	etfOptionAsset, err := domain.ParseAssetType(options.ETFAssetType)
	if err != nil {
		return compiledDerivativeRules{}, nil, fmt.Errorf("cn_options.etf_asset_type: %w", err)
	}
	compiled := compiledDerivativeRules{
		futuresMarket: futures.Market, optionsMarket: options.Market,
		continuous: continuous, continuousAsset: continuousAsset, continuousHintAssets: continuousHintAssets,
		contract: contract, contractAsset: contractAsset,
		option: option, optionAssets: optionAssets, etfOptionAsset: etfOptionAsset,
		optionProducts: options.Products,
	}
	if len(futures.Products) == 0 {
		return compiledDerivativeRules{}, nil, fmt.Errorf("cn_futures.products must not be empty")
	}
	for product, exchange := range futures.Products {
		if !productMatchesPattern(continuous, product) {
			return compiledDerivativeRules{}, nil, fmt.Errorf("invalid futures product %q", product)
		}
		for asset := range continuousHintAssets {
			if !combinations[futures.Market+"-"+exchange][asset] {
				return compiledDerivativeRules{}, nil, fmt.Errorf("futures product %s has no %s combination for exchange %q", product, asset, exchange)
			}
		}
		if !combinations[futures.Market+"-"+exchange][contractAsset] {
			return compiledDerivativeRules{}, nil, fmt.Errorf("futures product %s has no %s combination for exchange %q", product, contractAsset, exchange)
		}
	}
	if len(options.Products) == 0 {
		return compiledDerivativeRules{}, nil, fmt.Errorf("cn_options.products must not be empty")
	}
	for product, exchange := range options.Products {
		if !productMatchesPattern(continuous, product) {
			return compiledDerivativeRules{}, nil, fmt.Errorf("invalid option product %q", product)
		}
		if _, duplicate := futures.Products[product]; duplicate {
			return compiledDerivativeRules{}, nil, fmt.Errorf("option product %s duplicates a futures product", product)
		}
		if !hasStandardOptionAsset(combinations[options.Market+"-"+exchange], optionAssets) {
			return compiledDerivativeRules{}, nil, fmt.Errorf("option product %s has no option combination for exchange %q", product, exchange)
		}
	}
	if len(options.ETFOptions) == 0 {
		return compiledDerivativeRules{}, nil, fmt.Errorf("etf_options must not be empty")
	}
	seen := map[string]bool{}
	for _, entry := range options.ETFOptions {
		if seen[entry.Exchange] {
			return compiledDerivativeRules{}, nil, fmt.Errorf("duplicate etf_options exchange %s", entry.Exchange)
		}
		seen[entry.Exchange] = true
		if !combinations[options.Market+"-"+entry.Exchange][etfOptionAsset] {
			return compiledDerivativeRules{}, nil, fmt.Errorf("etf_options exchange %s does not declare %s", entry.Exchange, etfOptionAsset)
		}
		pattern, err := compileRulePattern("etf_options.pattern", entry.Pattern)
		if err != nil {
			return compiledDerivativeRules{}, nil, err
		}
		compiled.etfOptions = append(compiled.etfOptions, compiledETFOptionRule{exchange: entry.Exchange, pattern: pattern})
	}
	return compiled, futures.Products, nil
}

func parseRuleAssets(name string, values []string) ([]domain.AssetType, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("%s must not be empty", name)
	}
	seen := map[domain.AssetType]bool{}
	assets := make([]domain.AssetType, 0, len(values))
	for _, value := range values {
		asset, err := domain.ParseAssetType(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[asset] {
			return nil, fmt.Errorf("%s contains duplicate %s", name, asset)
		}
		seen[asset] = true
		assets = append(assets, asset)
	}
	return assets, nil
}

func hasStandardOptionAsset(assets map[domain.AssetType]bool, optionAssets []domain.AssetType) bool {
	for _, asset := range optionAssets {
		if assets[asset] {
			return true
		}
	}
	return false
}

func productMatchesPattern(pattern *regexp.Regexp, product string) bool {
	match := pattern.FindStringSubmatch(product)
	return match != nil && namedCapture(pattern, match, "product") == product
}

func compileRulePattern(name, expression string, groups ...string) (*regexp.Regexp, error) {
	if expression == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	if !strings.HasPrefix(expression, "^") || !strings.HasSuffix(expression, "$") {
		return nil, fmt.Errorf("%s must be anchored", name)
	}
	pattern, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	available := map[string]bool{}
	for _, group := range pattern.SubexpNames() {
		if group != "" {
			available[group] = true
		}
	}
	for _, group := range groups {
		if !available[group] {
			return nil, fmt.Errorf("%s is missing capture group %q", name, group)
		}
	}
	return pattern, nil
}

func namedCapture(pattern *regexp.Regexp, match []string, name string) string {
	for index, group := range pattern.SubexpNames() {
		if group == name && index < len(match) {
			return match[index]
		}
	}
	return ""
}
