package server

import (
	"errors"
	"net/http"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/global-torque/go-common/response/v2"
	"github.com/labstack/echo/v5"
)

func ErrorResponse(e *echo.Context, err error) error {
	log := logger.FromCtx(e.Request().Context(), pkgName)

	var respErr *response.Error
	if errors.As(err, &respErr) {
		if respErr.StatusCode >= http.StatusInternalServerError {
			log.Error().Stack().Err(err).Msgf("system error happen")
		}

		log.Debug().Err(err).Msgf("error response")

		return e.JSON(respErr.StatusCode, respErr.Message)
	}

	// If we have not a response.Error but something else
	log.Warn().Stack().Err(err).Msgf("app return invalid error type")

	return e.JSON(
		http.StatusNotImplemented,
		map[string]any{
			"__error__": err.Error(),
		},
	)
}

func ErrorBadRequestResponse(e *echo.Context, err error) error {
	log := logger.FromCtx(e.Request().Context(), pkgName)
	log.Debug().Err(err).Msgf("cannot decode request")

	var resp any

	var respErr *response.Error

	if errors.As(err, &respErr) {
		resp = respErr.Message
	} else {
		var HTTPError *echo.HTTPError

		switch {
		case errors.As(err, &HTTPError):
			resp = map[string]any{"__error__": []string{HTTPError.Message}}
		default:
			resp = map[string]any{"__error__": []string{err.Error()}}
		}
	}

	return e.JSON(http.StatusBadRequest, resp)
}

func (s *HTTPServer) httpErrorHandler(c *echo.Context, err error) {
	resp, unwrapErr := echo.UnwrapResponse(c.Response())
	if unwrapErr == nil && resp.Committed {
		return
	}

	var appErr *response.Error
	if !errors.As(err, &appErr) {
		code := echo.StatusCode(err)
		if code == 0 {
			code = http.StatusInternalServerError
		}

		message := http.StatusText(code)

		var echoErr *echo.HTTPError
		if errors.As(err, &echoErr) && echoErr.Message != "" {
			message = echoErr.Message
		}

		appErr = &response.Error{
			StatusCode: code,
			Message:    response.SingleErrorMessage(message),
			Err:        err,
		}
	}

	// Send response
	if c.Request().Method == http.MethodHead { // Issue #608
		err = c.NoContent(appErr.StatusCode)
	} else {
		err = c.JSON(appErr.StatusCode, appErr.Message)
	}

	if err != nil {
		s.log.Err(err).Msg("cannot send error response")
	}
}
