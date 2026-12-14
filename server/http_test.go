package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/global-torque/go-common/response/v2"
	"github.com/global-torque/go-common/server/v3/healthcheck"
	"github.com/global-torque/go-common/server/v3/middleware"
	"github.com/global-torque/go-common/server/v3/route"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func setServerTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ENV_FILE", "")
	t.Setenv("HOST", "127.0.0.1")
	t.Setenv("PORT", "8080")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://admin.example.com, https://api.example.com")
	t.Setenv("HTTP_PROMETHEUS", "false")
	t.Setenv("HTTP_BODY_DUMP", "false")
	t.Setenv("HTTP_REQUEST_LOGGER", "false")
	t.Setenv("HTTP_REQUEST_RECOVER", "false")
}

func TestDefaultMiddlewareReturnedErrorObservability(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("HTTP_PROMETHEUS", "true")
	t.Setenv("HTTP_BODY_DUMP", "true")
	registry := prometheus.NewRegistry()
	oldRegisterer, oldGatherer := prometheus.DefaultRegisterer, prometheus.DefaultGatherer
	prometheus.DefaultRegisterer, prometheus.DefaultGatherer = registry, registry
	t.Cleanup(func() { prometheus.DefaultRegisterer, prometheus.DefaultGatherer = oldRegisterer, oldGatherer })
	srv, err := NewServer()
	require.NoError(t, err)
	AddDefaultMiddlewares(srv)
	var logs strings.Builder
	requestLog := logger.NewLogger(t.Context(), "test", "trace", &logs)
	srv.Echo.POST("/bad", func(c *echo.Context) error {
		c.SetRequest(c.Request().WithContext(requestLog.Logger.WithContext(c.Request().Context())))
		return response.BadRequest(errors.New("bad"), "bad request")
	})
	w := httptest.NewRecorder()
	srv.Echo.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bad", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	foundDump := false
	for _, line := range strings.Split(logs.String(), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["message"] == "outcoming request" {
			foundDump = true
			require.Equal(t, strings.TrimSpace(w.Body.String()), entry["body"])
		}
	}
	require.True(t, foundDump)
	require.JSONEq(t, `{"__error__":["bad request"]}`, w.Body.String())
	families, err := registry.Gather()
	require.NoError(t, err)
	foundMetric := false
	for _, family := range families {
		if family.GetName() == "http_server_requests_total" {
			for _, metric := range family.Metric {
				for _, label := range metric.Label {
					if label.GetName() == "code" {
						foundMetric = true
						require.Equal(t, "400", label.GetValue())
					}
				}
			}
		}
	}
	require.True(t, foundMetric)
}

func TestDefaultMiddlewareRequestLoggerReturnedError(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("HTTP_REQUEST_LOGGER", "true")
	srv, err := NewServer()
	require.NoError(t, err)
	var logs strings.Builder
	srv.log = logger.NewLogger(t.Context(), "test", "trace", &logs)
	AddDefaultMiddlewares(srv)
	srv.Echo.GET("/bad", func(*echo.Context) error { return echo.NewHTTPError(400, "bad") })
	w := httptest.NewRecorder()
	srv.Echo.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/bad", nil))
	require.Equal(t, 400, w.Code)
	count := 0
	for _, line := range strings.Split(logs.String(), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["message"] == "request" {
			count++
			require.Equal(t, "error", entry["level"])
			require.Equal(t, float64(400), entry["status"])
		}
	}
	require.Equal(t, 1, count)
}

type finalizerTestTx struct {
	pgx.Tx
	rollbacks int
}

func (tx *finalizerTestTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

type finalizerTestDB struct{ tx *finalizerTestTx }

func (db finalizerTestDB) BeginScope(ctx context.Context, _ pgx.TxOptions) (context.Context, pgx.Tx, error) {
	return context.WithValue(ctx, finalizerTestScopeKey{}, true), db.tx, nil
}

type finalizerTestScopeKey struct{}

func TestDefaultMiddlewareFinalizerAfterAtomicAndCustomHandler(t *testing.T) {
	setServerTestEnv(t)
	srv, err := NewServer()
	require.NoError(t, err)
	AddDefaultMiddlewares(srv)
	tx := &finalizerTestTx{}
	atomic, err := middleware.NewAtomic(finalizerTestDB{tx}, middleware.AtomicConfig{})
	require.NoError(t, err)
	var originalRequest *http.Request
	var originalWriter http.ResponseWriter
	srv.Echo.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			originalRequest, originalWriter = c.Request(), c.Response()
			return next(c)
		}
	})
	wantErr := errors.New("handler failure")
	srv.Echo.POST("/bad", func(c *echo.Context) error {
		c.Response().Header().Set("X-Success", "leak")
		require.NoError(t, c.String(201, "success leak"))
		return wantErr
	}, atomic)
	calls := 0
	srv.Echo.HTTPErrorHandler = func(c *echo.Context, got error) {
		calls++
		require.ErrorIs(t, got, wantErr)
		require.Equal(t, 1, tx.rollbacks)
		require.Same(t, originalRequest, c.Request())
		require.Same(t, originalWriter, c.Response())
		require.Nil(t, c.Request().Context().Value(finalizerTestScopeKey{}))
		require.Empty(t, c.Response().Header().Get("X-Success"))
		if calls == 1 {
			require.NoError(t, c.String(400, "custom error"))
		}
	}
	w := httptest.NewRecorder()
	srv.Echo.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bad", nil))
	require.Equal(t, 2, calls)
	require.Equal(t, 400, w.Code)
	require.Equal(t, "custom error", w.Body.String())
}

func TestNewServerCORS(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("CORS_ALLOW_HEADERS", "")

	server, err := NewServer()
	require.NoError(t, err)
	server.Echo.GET("/resource", func(c *echo.Context) error {
		return c.NoContent(http.StatusNoContent)
	})
	server.Echo.OPTIONS("/schema", func(c *echo.Context) error {
		return c.String(http.StatusAccepted, "schema")
	})

	for _, tc := range []struct {
		name        string
		origin      string
		path        string
		wantStatus  int
		wantOrigin  string
		wantHeaders string
		wantBody    string
	}{
		{"allowed", "https://admin.example.com", "/resource", 204, "https://admin.example.com", "Idempotency-Key", ""},
		{"rejected", "https://rejected.example.com", "/resource", 204, "", "", ""},
		{"explicit options skipper", "https://admin.example.com", "/schema?schema=request", 202, "", "", "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodOptions, tc.path, nil)
			request.Header.Set(echo.HeaderOrigin, tc.origin)
			request.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodGet)
			request.Header.Set(echo.HeaderAccessControlRequestHeaders, "Idempotency-Key")
			response := httptest.NewRecorder()

			server.Echo.ServeHTTP(response, request)

			require.Equal(t, tc.wantStatus, response.Code)
			require.Equal(t, tc.wantOrigin, response.Header().Get(echo.HeaderAccessControlAllowOrigin))
			require.Contains(t, response.Header().Get(echo.HeaderAccessControlAllowHeaders), tc.wantHeaders)
			require.Contains(t, response.Body.String(), tc.wantBody)
		})
	}
}

func TestHealthcheckSwitchAndReadinessOptIn(t *testing.T) {
	for _, test := range []struct {
		name       string
		enabled    string
		wantStatus int
		wantBody   string
	}{
		{name: "enabled by default", enabled: "true", wantStatus: http.StatusOK, wantBody: "OK"},
		{name: "disabled", enabled: "false", wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			setServerTestEnv(t)
			t.Setenv("HTTP_HEALTHCHECK", test.enabled)

			srv, err := NewServer()
			require.NoError(t, err)

			healthcheck := httptest.NewRecorder()
			srv.Echo.ServeHTTP(healthcheck, httptest.NewRequest(http.MethodGet, "/healthcheck", nil))
			require.Equal(t, test.wantStatus, healthcheck.Code)
			if test.wantStatus == http.StatusOK {
				require.Equal(t, test.wantBody, healthcheck.Body.String())
			}

			for _, path := range []string{"/health/alive", "/health/ready"} {
				response := httptest.NewRecorder()
				srv.Echo.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				require.Equal(t, http.StatusNotFound, response.Code)
			}
		})
	}
}

func TestReadinessErrorsAndRequestDataAreNotLogged(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("HTTP_BODY_DUMP", "true")
	t.Setenv("HTTP_REQUEST_LOGGER", "true")

	srv, err := NewServer()
	require.NoError(t, err)
	var logs strings.Builder
	srv.log = logger.NewLogger(t.Context(), "test", "trace", &logs)
	AddDefaultMiddlewares(srv)

	var configurators []route.Configurator
	app := fx.New(
		healthcheck.Provide(),
		fx.Provide(fx.Annotate(
			func() healthcheck.Check {
				return healthcheck.Check{
					Name:     "database",
					Required: true,
					Check: func(context.Context) error {
						return errors.New("https://rpc.private.example/path credential=secret account=private-id provider-body")
					},
				}
			},
			fx.ResultTags(`group:"health_checks"`),
		)),
		fx.Invoke(func(in route.ConfiguratorIn) {
			configurators = in.Configurators
		}),
		fx.NopLogger,
	)
	require.NoError(t, app.Err())
	require.Len(t, configurators, 1)
	srv.InitRoutes(configurators[0])

	request := httptest.NewRequest(
		http.MethodGet,
		"/health/ready?access_token=url-secret",
		strings.NewReader("private-request-body"),
	)
	response := httptest.NewRecorder()
	srv.Echo.ServeHTTP(response, request)

	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	for _, privateValue := range []string{
		"rpc.private.example",
		"credential=secret",
		"account=private-id",
		"provider-body",
		"url-secret",
		"private-request-body",
		`"message":"request"`,
		"incoming request",
		"outcoming request",
	} {
		require.NotContains(t, response.Body.String(), privateValue)
		require.NotContains(t, logs.String(), privateValue)
	}
}

func TestNewServerRejectsInvalidCORSAndBodyLimit(t *testing.T) {
	setServerTestEnv(t)

	for _, tc := range []struct {
		name, origins, limit string
	}{
		{"empty origins", " , ", "20M"},
		{"wildcard origin", "https://example.com, *", "20M"},
		{"malformed origin", "://bad", "20M"},
		{"malformed body limit", "https://example.com", "many"},
		{"negative body limit", "https://example.com", "-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CORS_ALLOWED_ORIGINS", tc.origins)
			t.Setenv("HTTP_BODY_LIMIT", tc.limit)
			_, err := NewServer()
			require.Error(t, err)
		})
	}

	for _, value := range []string{"", "0", "20M"} {
		t.Run("valid "+value, func(t *testing.T) {
			t.Setenv("CORS_ALLOWED_ORIGINS", "https://example.com")
			t.Setenv("HTTP_BODY_LIMIT", value)
			_, err := NewServer()
			require.NoError(t, err)
		})
	}
}

func TestBodyLimitRejectsOversizedRequest(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("HTTP_BODY_LIMIT", "3")
	server, err := NewServer()
	require.NoError(t, err)
	AddDefaultMiddlewares(server)
	server.Echo.POST("/resource", func(c *echo.Context) error {
		_, readErr := io.ReadAll(c.Request().Body)
		return readErr
	})

	request := httptest.NewRequest(http.MethodPost, "/resource", strings.NewReader("four"))
	response := httptest.NewRecorder()
	server.Echo.ServeHTTP(response, request)

	require.Equal(t, http.StatusRequestEntityTooLarge, response.Code)
}

func TestDefaultMiddlewarePanicRecoveryAndRequestLogging(t *testing.T) {
	setServerTestEnv(t)
	t.Setenv("HTTP_REQUEST_LOGGER", "true")
	t.Setenv("HTTP_REQUEST_RECOVER", "true")
	server, err := NewServer()
	require.NoError(t, err)
	var logs strings.Builder
	server.log = logger.NewLogger(t.Context(), "test", "trace", &logs)
	AddDefaultMiddlewares(server)
	server.Echo.GET("/panic", func(*echo.Context) error {
		panic("boom")
	})

	response := httptest.NewRecorder()
	server.Echo.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/panic", nil))

	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.Equal(t, 1, strings.Count(logs.String(), `"message":"panic recover"`))
	require.Contains(t, logs.String(), `"status":500`)
}
