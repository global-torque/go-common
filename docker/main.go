package main

import (
	"context"
	"fmt"

	_ "github.com/ethereum/go-ethereum"
	_ "github.com/ethereum/go-ethereum/crypto"
	"github.com/global-torque/go-common/configurator/v2"
	_ "github.com/global-torque/go-common/db/v2"
	_ "github.com/global-torque/go-common/httputils/v2"
	"github.com/global-torque/go-common/logger/v2"
	_ "github.com/global-torque/go-common/queue/v3"
	_ "github.com/global-torque/go-common/response/v2"
	_ "github.com/global-torque/go-common/tests/v2"
	_ "github.com/global-torque/go-common/validator/v2"
	"github.com/global-torque/go-common/verser/v2"
	_ "github.com/labstack/echo/v5"
	"go.uber.org/fx"
)

//nolint:gochecknoglobals // Build metadata is injected by the linker before process startup.
var (
	service    string
	version    string
	repository string
	revisionID string
)

func main() {
	verser.SetServiceVersionRepositoryRevision(service, version, repository, revisionID)
	fx.New(
		fx.Provide(
			// logger
			logger.NewDefaultLogger,
			context.Background,
			configurator.NewConfigurator,
			// Dwolla
		),
		fx.Invoke(
			// Create dwolla webhook
			fmt.Println, //nolint:forbidigo // The builder smoke executable intentionally exposes startup through stdout.
			// ToDo
			// Add kill signal after 5 seconds
		),
	).Run()
}
