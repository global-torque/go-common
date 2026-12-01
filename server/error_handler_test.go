package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/global-torque/go-common/response/v2"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
)

func newErrorTestServer(t *testing.T) *HTTPServer {
	t.Helper()
	e := echo.New()
	server := &HTTPServer{Echo: e, log: logger.NewLogger(t.Context(), "test", "disabled", io.Discard)}
	e.HTTPErrorHandler = server.httpErrorHandler
	return server
}

func TestHTTPErrorHandler(t *testing.T) {
	for _, tc := range []struct {
		name       string
		method     string
		register   func(*echo.Echo)
		wantStatus int
		wantBody   string
		wantAllow  string
	}{
		{
			name: "application error", method: http.MethodGet, wantStatus: http.StatusUnprocessableEntity,
			register: func(e *echo.Echo) {
				e.GET("/", func(*echo.Context) error { return response.NewError(errors.New("invalid"), 422, "invalid input") })
			},
			wantBody: `{"__error__":["invalid input"]}`,
		},
		{
			name: "echo error message", method: http.MethodGet, wantStatus: http.StatusTeapot,
			register: func(e *echo.Echo) { e.GET("/", func(*echo.Context) error { return echo.NewHTTPError(418, "teapot") }) },
			wantBody: `{"__error__":["teapot"]}`,
		},
		{name: "not found", method: http.MethodGet, wantStatus: http.StatusNotFound, register: func(*echo.Echo) {}, wantBody: `{"__error__":["Not Found"]}`},
		{
			name: "method not allowed", method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed,
			register: func(e *echo.Echo) { e.GET("/", func(c *echo.Context) error { return c.NoContent(204) }) },
			wantBody: `{"__error__":["Method Not Allowed"]}`, wantAllow: http.MethodGet,
		},
		{
			name: "unknown error", method: http.MethodGet, wantStatus: http.StatusInternalServerError,
			register: func(e *echo.Echo) { e.GET("/", func(*echo.Context) error { return errors.New("private") }) },
			wantBody: `{"__error__":["Internal Server Error"]}`,
		},
		{
			name: "head has no body", method: http.MethodHead, wantStatus: http.StatusBadRequest,
			register: func(e *echo.Echo) {
				e.HEAD("/", func(*echo.Context) error { return response.BadRequest(errors.New("bad"), "bad request") })
			},
			wantBody: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newErrorTestServer(t)
			tc.register(server.Echo)
			recorder := httptest.NewRecorder()
			server.Echo.ServeHTTP(recorder, httptest.NewRequest(tc.method, "/", nil))
			require.Equal(t, tc.wantStatus, recorder.Code)
			require.JSONEq(t, defaultJSON(tc.wantBody), defaultJSON(recorder.Body.String()))
			require.Contains(t, recorder.Header().Get(echo.HeaderAllow), tc.wantAllow)
		})
	}
}

func TestHTTPErrorHandlerDoesNotRewriteCommittedResponse(t *testing.T) {
	server := newErrorTestServer(t)
	server.Echo.GET("/", func(c *echo.Context) error {
		if err := c.String(http.StatusAccepted, "kept"); err != nil {
			return err
		}
		return errors.New("late")
	})
	recorder := httptest.NewRecorder()
	server.Echo.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusAccepted, recorder.Code)
	require.Equal(t, "kept", recorder.Body.String())
}

func TestErrorResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
	}{
		{
			name:       "application error",
			err:        response.NewError(errors.New("invalid"), http.StatusUnprocessableEntity, "invalid input"),
			wantStatus: http.StatusUnprocessableEntity,
			wantBody:   `{"__error__":["invalid input"]}`,
		},
		{
			name:       "unknown error",
			err:        errors.New("private"),
			wantStatus: http.StatusNotImplemented,
			wantBody:   `{"__error__":"private"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			recorder := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), recorder)

			require.NoError(t, ErrorResponse(c, tc.err))
			require.Equal(t, tc.wantStatus, recorder.Code)
			require.JSONEq(t, tc.wantBody, recorder.Body.String())
		})
	}
}

func TestErrorBadRequestResponse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantBody string
	}{
		{
			name:     "application error",
			err:      response.NewError(errors.New("invalid"), http.StatusUnprocessableEntity, "invalid input"),
			wantBody: `{"__error__":["invalid input"]}`,
		},
		{
			name:     "echo HTTP error string message",
			err:      echo.NewHTTPError(http.StatusTeapot, "teapot"),
			wantBody: `{"__error__":["teapot"]}`,
		},
		{
			name:     "unknown error",
			err:      errors.New("cannot decode"),
			wantBody: `{"__error__":["cannot decode"]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			recorder := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequest(http.MethodPost, "/", nil), recorder)

			require.NoError(t, ErrorBadRequestResponse(c, tc.err))
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.JSONEq(t, tc.wantBody, recorder.Body.String())
		})
	}
}

func defaultJSON(value string) string {
	if value == "" {
		return `{}`
	}
	return value
}
