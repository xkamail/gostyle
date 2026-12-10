package user

import (
	"context"
	"errors"
	"fmt"
)

type GetParams struct{}

type GetResult struct{}

func Get(ctx context.Context, p GetParams) (*GetResult, error) {
	if err := load(); err != nil {
		return nil, fmt.Errorf("x: %w", err) // want `no need to wrap with fmt.Errorf in a handler; return err directly`
	}
	return &GetResult{}, nil
}

func GetPointer(ctx context.Context, p *GetParams) (*GetResult, error) {
	if err := load(); err != nil {
		return nil, fmt.Errorf("x: %w", err) // want `no need to wrap with fmt.Errorf in a handler; return err directly`
	}
	return &GetResult{}, nil
}

func GetClosure(ctx context.Context, p GetParams) (*GetResult, error) {
	err := func() error {
		return fmt.Errorf("x: %w", errors.ErrUnsupported) // want `no need to wrap with fmt.Errorf in a handler; return err directly`
	}()
	return nil, err
}

func GetDirect(ctx context.Context, p GetParams) (*GetResult, error) {
	if err := load(); err != nil {
		return nil, err
	}
	return &GetResult{}, nil
}

func Refresh(ctx context.Context, id string) (*GetResult, error) {
	return nil, fmt.Errorf("x: %w", load())
}

func load() error {
	return fmt.Errorf("x: %w", errors.ErrUnsupported)
}

func get(ctx context.Context, p GetParams) (*GetResult, error) {
	return nil, fmt.Errorf("x: %w", load())
}
