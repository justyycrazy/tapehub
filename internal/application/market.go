package application

import (
	"context"
	"errors"
	"time"

	"github.com/YYCrazy/tapehub/internal/domain"
)

type MarketService struct {
	router  *ProviderRouter
	timeout time.Duration
}

func NewMarketService(router *ProviderRouter, timeout time.Duration) *MarketService {
	return &MarketService{router: router, timeout: timeout}
}

func (s *MarketService) FetchBars(ctx context.Context, query domain.BarQuery) (domain.BarBatch, domain.BarQuery, error) {
	selection, err := s.router.SelectBars(query)
	if err != nil {
		return domain.BarBatch{}, query, err
	}
	query.Variant = selection.Variant
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	batch, err := selection.Record.Adapter.FetchBars(callCtx, query)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return domain.BarBatch{}, query, domain.NewError(domain.CodeUpstreamTimeout, "Upstream request timed out.", 504, map[string]any{"provider": selection.Record.Name, "timeout_s": s.timeout.Seconds()})
	}
	return batch, query, err
}

func (s *MarketService) FetchQuote(ctx context.Context, query domain.QuoteQuery) (domain.Quote, domain.QuoteQuery, error) {
	selection, err := s.router.SelectQuote(query)
	if err != nil {
		return domain.Quote{}, query, err
	}
	query.Variant = selection.Variant
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	quote, err := selection.Record.Adapter.FetchQuote(callCtx, query)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return domain.Quote{}, query, domain.NewError(domain.CodeUpstreamTimeout, "Upstream request timed out.", 504, map[string]any{"provider": selection.Record.Name, "timeout_s": s.timeout.Seconds()})
	}
	return quote, query, err
}
