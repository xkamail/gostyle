package storage

import (
	"context"
	"errors"
	"fmt"
)

type GetParams struct{}

type GetResult struct{}

func Get(ctx context.Context, p GetParams) (*GetResult, error) {
	return nil, fmt.Errorf("x: %w", errors.ErrUnsupported)
}
