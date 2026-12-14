package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
)

func TestBodyDumpHandlerLogsHandlerError(t *testing.T) {
	var logs strings.Builder
	log := logger.NewLogger(t.Context(), "test", "debug", &logs)
	request := httptest.NewRequest(http.MethodPost, "/requests", nil)
	request = request.WithContext(log.WithContext(request.Context()))
	e := echo.New()
	c := e.NewContext(request, httptest.NewRecorder())
	sentinel := errors.New("handler failed")

	BodyDumpHandler(c, nil, nil, sentinel)

	require.Contains(t, logs.String(), sentinel.Error())
	require.Contains(t, logs.String(), "request completed with error")
}

func TestFileAndHealtchCheckSkipperSkipsEveryHealthPath(t *testing.T) {
	for _, path := range []string{
		"/healthcheck",
		"/health/alive",
		"/health/ready",
		"/metrics",
	} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			ctx := echo.New().NewContext(request, httptest.NewRecorder())

			require.True(t, FileAndHealtchCheckSkipper(ctx))
		})
	}

	request := httptest.NewRequest(http.MethodGet, "/resource", nil)
	ctx := echo.New().NewContext(request, httptest.NewRecorder())
	require.False(t, FileAndHealtchCheckSkipper(ctx))
}
