package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/global-torque/go-common/configurator/v2"
	"github.com/global-torque/go-common/context/v2/keys"
	"github.com/global-torque/go-common/logger/v2"
	"github.com/global-torque/go-common/server/v3/healthcheck"
	"github.com/global-torque/go-common/server/v3/middleware"
	"github.com/global-torque/go-common/server/v3/route"
	"github.com/global-torque/go-common/validator/v2"
	"github.com/labstack/echo-contrib/v5/echoprometheus"
	"github.com/labstack/echo/v5"
	echoMW "github.com/labstack/echo/v5/middleware"
	gommonbytes "github.com/labstack/gommon/bytes"
	"go.uber.org/fx"
)

const (
	pkgName          = "http_server"
	disabledEnvValue = "false"
	recoverStackSize = 10 << 10
)

var errInvalidHTTPServerConfig = errors.New("invalid HTTP server configuration")

//nolint:gochecknoglobals // Echo CORS defaults are immutable shared configuration.
var defaultCORSAllowedHeaders = []string{
	echo.HeaderAuthorization,
	echo.HeaderContentType,
	"X-API-Key",
	echo.HeaderXRequestedWith,
	echo.HeaderXRequestID,
	"Idempotency-Key",
	echo.HeaderVary,
	"X-PINGOTHER",
}

type HTTPServer struct {
	Echo       *echo.Echo
	log        logger.Logger
	config     *Config
	httpServer *http.Server
	bodyLimit  int64
}

func InitAndRun() fx.Option { //nolint:ireturn // Fx exposes module composition through its Option interface.
	return fx.Module(pkgName,
		// Init http server
		fx.Provide(NewServer),
		fx.Invoke(
			//
			AddDefaultMiddlewares,
			// Registration routes and handlers for http server
			InitHandlerGroups,
			// Run HTTP server
			StartServer,
		),
	)
}

func (s *HTTPServer) InitRoutes(rg route.Configurator) {
	for _, r := range rg.GetRoutes() {
		s.AddRoute(&r)
	}
}

// AddRoute adds route to the router.
func (s *HTTPServer) AddRoute(route *route.Route) {
	s.Echo.Add(route.Method, route.Path, route.Handler, route.Middlewares...)
}

// NewServer returns new API instance.
func NewServer() (*HTTPServer, error) { //nolint:funcorder // Preserve the established public declaration order.
	var (
		cfg = &Config{} //nolint:exhaustruct
		l   = logger.NewComponentLogger(context.TODO(), pkgName)
	)

	err := configurator.NewConfiguration(cfg)
	if err != nil {
		return nil, fmt.Errorf("load http server configuration: %w", err)
	}

	allowedOrigins, err := parseCORSAllowedOrigins(cfg.CORSAllowedOrigins)
	if err != nil {
		return nil, err
	}

	limit, err := parseBodyLimit(os.Getenv("HTTP_BODY_LIMIT"))
	if err != nil {
		return nil, err
	}

	echoLogger := slog.New(slog.DiscardHandler)
	e := echo.NewWithConfig(echo.Config{Logger: echoLogger}) //nolint:exhaustruct

	cors, err := (echoMW.CORSConfig{ //nolint:exhaustruct
		Skipper: func(ctx *echo.Context) bool {
			// Get the query parameter value
			schemaData := ctx.QueryParam("schema")
			// Skip OPTIONS requests if the application already defined one.
			for _, route := range ctx.Echo().Router().Routes() {
				// Route might have dynamic attributes like :id.
				if route.Method == http.MethodOptions && schemaData != "" {
					return true
				}
			}

			return false
		},
		AllowOrigins:     allowedOrigins,
		AllowCredentials: true,
		AllowMethods: []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodOptions,
			http.MethodDelete,
			http.MethodPatch,
		},
		AllowHeaders: corsAllowedHeaders(cfg.CORSAllowHeaders),
	}).ToMiddleware()
	if err != nil {
		return nil, fmt.Errorf("configure CORS allowlist: %w", err)
	}
	// sets CORS headers if Origin is present.
	e.Use(cors)

	if os.Getenv("HTTP_HEALTHCHECK") != disabledEnvValue {
		// Add the healthcheck endpoint
		e.GET(`/healthcheck`, healthcheck.Healthcheck)
	}

	// get an instance of a validator
	e.Validator = validator.New()

	newSrv := &HTTPServer{
		Echo:       e,
		config:     cfg,
		log:        l,
		httpServer: nil,
		bodyLimit:  limit,
	}

	// add HTTPErrorHandler
	newSrv.Echo.HTTPErrorHandler = newSrv.httpErrorHandler

	return newSrv, nil
}

func corsAllowedHeaders(configured string) []string {
	headers := make([]string, 0)

	for header := range strings.SplitSeq(configured, ",") {
		if header = strings.TrimSpace(header); header != "" {
			headers = append(headers, header)
		}
	}

	if len(headers) == 0 {
		return defaultCORSAllowedHeaders
	}

	return headers
}

// MustNewServer is NewServer with fatal-on-error semantics for app main packages.
//
//nolint:funcorder // Keep the startup helper beside CORS parsing behavior used by NewServer.
func MustNewServer() *HTTPServer {
	srv, err := NewServer()
	if err != nil {
		log := logger.NewComponentLogger(context.TODO(), pkgName)
		log.Fatal().Err(err).Msg("failed to create http server")
	}

	return srv
}

func AddDefaultMiddlewares(srv *HTTPServer) {
	srv.Echo.Use(echoMW.BodyLimit(srv.bodyLimit))
	srv.Echo.Use(middleware.SetIPAddress)
	srv.Echo.Use(middleware.SetRequestTime)

	// Trace ID middleware generates a unique id for a request.
	srv.Echo.Use(echoMW.RequestIDWithConfig(echoMW.RequestIDConfig{ //nolint:exhaustruct
		RequestIDHandler: func(c *echo.Context, requestID string) {
			c.Set(echo.HeaderXRequestID, requestID)

			ctx := context.WithValue(c.Request().Context(), keys.RequestID, requestID)
			c.SetRequest(c.Request().WithContext(ctx))
		},
	}))

	// Set context logger after request/IP/request-id enrichment.
	srv.Echo.Use(middleware.SetLogger)

	if os.Getenv("HTTP_PROMETHEUS") != disabledEnvValue {
		srv.Echo.Use(echoprometheus.NewMiddleware(pkgName))
		srv.Echo.GET("/metrics", echoprometheus.NewHandler())
	}

	if os.Getenv("HTTP_BODY_DUMP") != disabledEnvValue {
		srv.Echo.Use(echoMW.BodyDumpWithConfig(echoMW.BodyDumpConfig{ //nolint:exhaustruct
			Skipper: middleware.FileAndHealtchCheckSkipper,
			Handler: middleware.BodyDumpHandler,
		}))
	}

	if os.Getenv("HTTP_REQUEST_LOGGER") == "true" {
		srv.Echo.Use(echoMW.RequestLoggerWithConfig(echoMW.RequestLoggerConfig{ //nolint:exhaustruct
			LogURI:       true,
			LogStatus:    true,
			LogMethod:    true,
			LogLatency:   true,
			LogURIPath:   true,
			LogRequestID: true,
			HandleError:  false,

			Skipper: middleware.FileAndHealtchCheckSkipper,
			LogValuesFunc: func(_ *echo.Context, v echoMW.RequestLoggerValues) error {
				if v.Error != nil {
					srv.log.Error().Err(v.Error).
						Str("method", v.Method).
						Str("URI", v.URI).
						Int("status", v.Status).
						Str("request_id", v.RequestID).
						Str("latency", v.Latency.String()).
						Msg("request")

					return nil //nolint:nilerr // The callback logs but must not replace the downstream error.
				}

				srv.log.Info().
					Str("method", v.Method).
					Str("URI", v.URI).
					Int("status", v.Status).
					Str("request_id", v.RequestID).
					Str("latency", v.Latency.String()).
					Msg("request")

				return nil
			},
		}))
	}

	srv.Echo.Use(finalizeErrors)

	if os.Getenv("HTTP_REQUEST_RECOVER") != disabledEnvValue {
		srv.Echo.Use(panicLogger(srv.log))
		srv.Echo.Use(echoMW.RecoverWithConfig(echoMW.RecoverConfig{ //nolint:exhaustruct
			StackSize: recoverStackSize,
		}))
	}
}

// finalizeErrors renders after inner middleware unwinds, while preserving the error
// for observers. Echo's dispatcher may invoke a custom error handler again.
func finalizeErrors(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		err := next(c)
		if err != nil {
			c.Echo().HTTPErrorHandler(c, err)
		}
		return err
	}
}

func panicLogger(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			err := next(c)

			var panicErr *echoMW.PanicStackError
			if errors.As(err, &panicErr) {
				log.Error().Err(panicErr.Unwrap()).Bytes("stacktrace", panicErr.Stack).Msg("panic recover")
			}

			return err
		}
	}
}

// StartServer is function that registers start of http server in lifecycle
func StartServer(lc fx.Lifecycle, srv *HTTPServer) {
	lc.Append(
		fx.Hook{
			OnStart: func(ctx context.Context) error {
				on := fmt.Sprintf("%s:%s", srv.config.Host, srv.config.Port)

				srv.log.Info().Msgf("starting server on %s", on)

				listener, err := new(net.ListenConfig).Listen(ctx, "tcp", on)
				if err != nil {
					return fmt.Errorf("listen on %s: %w", on, err)
				}

				httpSrv := &http.Server{ //nolint:exhaustruct
					Addr:              on,
					Handler:           srv.Echo,
					ReadTimeout:       seconds(srv.config.ReadTimeoutSeconds),
					ReadHeaderTimeout: seconds(srv.config.ReadHeaderTimeoutSeconds),
					WriteTimeout:      seconds(srv.config.WriteTimeoutSeconds),
					IdleTimeout:       seconds(srv.config.IdleTimeoutSeconds),
				}
				srv.httpServer = httpSrv

				startErr := make(chan error, 1)

				go func() {
					serveErr := httpSrv.Serve(listener)
					if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
						srv.log.Error().Err(serveErr).Msgf("stop server %s", on)

						startErr <- serveErr
					}
				}()

				grace := time.Duration(srv.config.StartupGraceMilliseconds) * time.Millisecond
				select {
				case err := <-startErr:
					return fmt.Errorf("start http server on %s: %w", on, err)
				case <-time.After(grace):
					return nil
				case <-ctx.Done():
					closeErr := httpSrv.Close()
					if closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
						srv.log.Error().Err(closeErr).Msg("close server after startup cancellation")
					}

					return ctx.Err()
				}
			},
			OnStop: func(ctx context.Context) error {
				if srv.httpServer == nil {
					return nil
				}

				err := srv.httpServer.Shutdown(ctx)
				if err != nil {
					srv.log.Info().Err(err).Msg("couldn't stop server")
				}

				return nil
			},
		},
	)
}

func parseCORSAllowedOrigins(value string) ([]string, error) {
	parts := strings.Split(value, ",")

	allowed := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			if part == "*" {
				return nil, fmt.Errorf("%w: CORS allowlist must not contain wildcard origin *", errInvalidHTTPServerConfig)
			}

			allowed = append(allowed, part)
		}
	}

	if len(allowed) == 0 {
		return nil, fmt.Errorf("%w: CORS allowlist is required: set CORS_ALLOWED_ORIGINS", errInvalidHTTPServerConfig)
	}

	return allowed, nil
}

func parseBodyLimit(value string) (int64, error) {
	if value == "" {
		value = "20M"
	}

	limit, err := gommonbytes.Parse(value)
	if err != nil {
		return 0, fmt.Errorf("parse HTTP_BODY_LIMIT %q: %w", value, err)
	}

	if limit < 0 {
		return 0, fmt.Errorf("%w: parse HTTP_BODY_LIMIT %q: value must not be negative", errInvalidHTTPServerConfig, value)
	}

	return limit, nil
}

func seconds(value int) time.Duration {
	if value <= 0 {
		return 0
	}

	return time.Duration(value) * time.Second
}
