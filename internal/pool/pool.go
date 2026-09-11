package pool

import (
	"context"
	"fmt"
	"sync"
)

type Result[R any] struct {
	Value R
	Err   error
	Index int
}

func Map[T any, R any](
	ctx context.Context,
	items []T,
	concurrency int,
	fn func(ctx context.Context, item T) (R, error),
) []Result[R] {
	if len(items) == 0 {
		return nil
	}

	if concurrency <= 0 || concurrency > len(items) {
		concurrency = len(items)
	}

	results := make([]Result[R], len(items))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for i, item := range items {
		select {
		case <-ctx.Done():
			results[i] = Result[R]{Index: i, Err: ctx.Err()}
			continue
		case sem <- struct{}{}:
		}

		wg.Add(1)
		go func(idx int, it T) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					results[idx] = Result[R]{Index: idx, Err: fmt.Errorf("panic: %v", r)}
				}
			}()

			if ctx.Err() != nil {
				results[idx] = Result[R]{Index: idx, Err: ctx.Err()}
				return
			}

			val, err := fn(ctx, it)
			results[idx] = Result[R]{
				Value: val,
				Err:   err,
				Index: idx,
			}
		}(i, item)
	}

	wg.Wait()
	return results
}

func ForEach[T any](
	ctx context.Context,
	items []T,
	concurrency int,
	fn func(ctx context.Context, item T),
) {
	if len(items) == 0 {
		return
	}

	if concurrency <= 0 || concurrency > len(items) {
		concurrency = len(items)
	}

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

loop:
	for _, item := range items {
		select {
		case <-ctx.Done():
			break loop
		case sem <- struct{}{}:
		}

		wg.Add(1)
		go func(it T) {
			defer wg.Done()
			defer func() { <-sem }()

			if ctx.Err() != nil {
				return
			}
			fn(ctx, it)
		}(item)
	}

	wg.Wait()
}
