package middleware

import (
	"bytes"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/labstack/echo/v5"
	"github.com/rs/zerolog"
)

// FileAndHealtchCheckSkipper skips health, metrics, and multipart requests.
func FileAndHealtchCheckSkipper(c *echo.Context) bool {
	// skip healthcheck requests
	// ToDo
	// CreateConfig to ignore log URLS
	switch c.Request().URL.Path {
	case "/healthcheck", "/health/alive", "/health/ready", "/metrics":
		return true
	}
	// do not dump body for multipart requests
	contentType := c.Request().Header.Get("Content-Type")
	if len(contentType) > 10 && contentType[0:10] == "multipart/" {
		return true
	}

	return false
}

// BodyDumpHandler writes sanitized request and response bodies to the trace log.
func BodyDumpHandler(c *echo.Context, incoming []byte, outcoming []byte, handlerErr error) {
	// Remove \t and \n from the dump
	incoming = bytes.ReplaceAll(incoming, []byte("\t"), []byte(""))
	incoming = bytes.ReplaceAll(incoming, []byte("\n"), []byte(""))
	outcoming = bytes.ReplaceAll(outcoming, []byte("\t"), []byte(""))
	outcoming = bytes.ReplaceAll(outcoming, []byte("\n"), []byte(""))

	log := zerolog.Ctx(c.Request().Context())
	log.Trace().Str("path", c.Request().RequestURI).
		Interface("headers", c.Request().Header).
		Interface("body", string(incoming)).Msg("incoming request")
	// ToDo
	// headers = Fix error marshaling error: json: unsupported type: func() http.Header
	log.Trace().Interface("headers", c.Response().Header()).
		Interface("body", string(outcoming)).Msg("outcoming request")

	if handlerErr != nil {
		logger.FromCtx(c.Request().Context(), "body_dump").Debug().Err(handlerErr).
			Msg("request completed with error")
	}
}
