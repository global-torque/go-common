package tests

import "context"

type FixturesManager interface {
	CleanAndApply() error
	SetCTX(ctx context.Context) context.Context
}
