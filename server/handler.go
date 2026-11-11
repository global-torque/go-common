package server

import (
	"github.com/global-torque/go-common/server/v3/route"
	"go.uber.org/fx"
)

func InitHandlerGroups(srv *HTTPServer, rg route.ConfiguratorIn) {
	for _, group := range rg.Configurators {
		srv.InitRoutes(group)
	}
}

//nolint:ireturn // Fx exposes module composition through its Option interface.
func NewHandlerGroups(groups ...any) fx.Option {
	//nolint:prealloc
	var annotates []any

	for _, group := range groups {
		annotates = append(
			annotates,
			fx.Annotate(
				group,
				fx.ResultTags(`group:"route_configurator"`),
				fx.As(new(route.Configurator)),
			),
		)
	}

	return fx.Provide(annotates...)
}
