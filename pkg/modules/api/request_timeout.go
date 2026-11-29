package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
)

const requestTimeoutHeader = "X-MDQ-Timeout-Ms"
const requestTimeoutContextKey = "mdqRequestTimeout"

func capabilitiesHandler(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]int{"request_timeout": 1})
}

// requestTimeout 解析逐请求时间预算；0 表示不设置业务期限。
func requestTimeout(headers http.Header) (time.Duration, bool, error) {
	values := headers.Values(requestTimeoutHeader)
	if len(values) == 0 {
		return 0, false, nil
	}
	if len(values) != 1 || len(values[0]) == 0 {
		return 0, false, errors.New("invalid request timeout header")
	}
	for _, character := range values[0] {
		if character < '0' || character > '9' {
			return 0, false, errors.New("invalid request timeout header")
		}
	}
	milliseconds, err := strconv.ParseUint(values[0], 10, 64)
	if err != nil || milliseconds > uint64(math.MaxInt64/int64(time.Millisecond)) {
		return 0, false, errors.New("invalid request timeout header")
	}
	return time.Duration(milliseconds) * time.Millisecond, true, nil
}

// requestTimeoutMiddleware 将 table 预算绑定到该请求和对应的读写期限。
func requestTimeoutMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			timeout, present, err := requestTimeout(c.Request().Header)
			if err != nil {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid request timeout header")
			}
			if !present {
				return next(c)
			}
			c.Response().Header().Set("X-MDQ-Timeout-Protocol", "1")

			var deadline time.Time
			var requestContext context.Context
			var cancel context.CancelFunc
			if timeout == 0 {
				requestContext, cancel = context.WithCancel(c.Request().Context())
			} else {
				deadline = time.Now().Add(timeout)
				requestContext, cancel = context.WithDeadline(c.Request().Context(), deadline)
			}
			defer cancel()

			controller := http.NewResponseController(c.Response())
			if err := controller.SetReadDeadline(deadline); err != nil {
				return fmt.Errorf("set request read deadline: %w", err)
			}
			writeDeadline := deadline
			if !deadline.IsZero() {
				writeDeadline = deadline.Add(5 * time.Second)
			}
			if err := controller.SetWriteDeadline(writeDeadline); err != nil {
				return fmt.Errorf("set request write deadline: %w", err)
			}
			c.Set(requestTimeoutContextKey, timeout)
			c.SetRequest(c.Request().WithContext(requestContext))
			return next(c)
		}
	}
}
