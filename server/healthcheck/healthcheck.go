package healthcheck

import (
	"net/http"

	"github.com/labstack/echo/v5"
)

func Healthcheck(c *echo.Context) error {
	return c.String(http.StatusOK, "OK")
}
