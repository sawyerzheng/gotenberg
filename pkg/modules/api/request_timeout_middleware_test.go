package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/labstack/echo/v5"
)

func TestRequestTimeoutMiddleware(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		name := "http1"
		if http2 {
			name = "http2"
		}
		t.Run(name, func(t *testing.T) { testRequestTimeoutMiddleware(t, http2) })
	}
}

func testRequestTimeoutMiddleware(t *testing.T, http2 bool) {
	t.Helper()
	server := echo.New()
	server.HTTPErrorHandler = func(c *echo.Context, err error) {
		c.String(http.StatusBadRequest, err.Error())
	}
	server.GET("/", func(c *echo.Context) error {
		deadline, present := c.Request().Context().Deadline()
		remaining := time.Until(deadline)
		return c.JSON(http.StatusOK, map[string]interface{}{
			"deadline":     present,
			"remaining_ms": remaining.Milliseconds(),
		})
	}, requestTimeoutMiddleware())
	instance := httptest.NewUnstartedServer(server)
	instance.EnableHTTP2 = http2
	if http2 {
		instance.StartTLS()
	} else {
		instance.Start()
	}
	defer instance.Close()

	tests := []struct {
		name         string
		value        string
		status       int
		deadline     bool
		minRemaining int64
	}{
		{name: "absent", status: 200},
		{name: "unlimited", value: "0", status: 200},
		{name: "long timeout", value: "1500000", status: 200, deadline: true, minRemaining: 1499000},
		{name: "invalid", value: "-1", status: 400},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodGet, instance.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if test.name != "absent" {
				request.Header.Set(requestTimeoutHeader, test.value)
			}
			response, err := instance.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != test.status {
				t.Fatalf("status = %d", response.StatusCode)
			}
			if test.name != "absent" && test.status == 200 && response.Header.Get("X-MDQ-Timeout-Protocol") != "1" {
				t.Fatal("response does not confirm timeout protocol")
			}
			if test.status != 200 {
				return
			}
			var result struct {
				Deadline  bool  `json:"deadline"`
				Remaining int64 `json:"remaining_ms"`
			}
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if result.Deadline != test.deadline || (test.deadline && result.Remaining < test.minRemaining) {
				t.Fatalf("unexpected context: %+v", result)
			}
		})
	}
}

func TestCapabilitiesIdentifiesTimeoutProtocol(t *testing.T) {
	server := echo.New()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/mdq/capabilities", nil)
	if err := capabilitiesHandler(server.NewContext(request, response)); err != nil {
		t.Fatal(err)
	}
	var result struct {
		RequestTimeout int `json:"request_timeout"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || result.RequestTimeout != 1 {
		t.Fatalf("unexpected capability response: %d %s", response.Code, response.Body.String())
	}
}

func TestTimeoutResponseIdentifiesDeadlineWithoutMislabelingOther503(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		marker string
	}{
		{name: "deadline", err: context.DeadlineExceeded, marker: "1"},
		{name: "other unavailable", err: echo.NewHTTPError(http.StatusServiceUnavailable, "unavailable")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := echo.New()
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/forms/libreoffice/convert", nil)
			ctx := server.NewContext(request, response)
			ctx.Set("logger", slog.Default())
			ctx.Set(requestTimeoutContextKey, time.Duration(0))
			httpErrorHandler()(ctx, test.err)
			if response.Code != http.StatusServiceUnavailable || response.Header().Get("X-MDQ-Timeout-Exceeded") != test.marker {
				t.Fatalf("unexpected response: %d %v", response.Code, response.Header())
			}
		})
	}
}

func TestMultipartTimeoutOverridesServerLimits(t *testing.T) {
	for _, http2 := range []bool{false, true} {
		name := "http1"
		if http2 {
			name = "http2"
		}
		t.Run(name, func(t *testing.T) {
			server := newEchoServer()
			server.Pre(latencyMiddleware(), rootPathMiddleware("/"), outputFilenameMiddleware(),
				telemetryMiddleware(slog.New(slog.DiscardHandler), "", ":3000", "Gotenberg-Trace", nil))
			fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
			server.POST("/forms/test", func(c *echo.Context) error {
				ctx := c.Get("context").(*Context)
				select {
				case <-time.After(180 * time.Millisecond):
					return ErrNoOutputFile
				case <-ctx.Done():
					return ctx.Err()
				}
			}, requestTimeoutMiddleware(), contextMiddleware(fs, 100*time.Millisecond, 0, downloadFromConfig{disable: true}, archiveConfig{}), hardTimeoutMiddleware(150*time.Millisecond))
			instance := httptest.NewUnstartedServer(server)
			instance.Config.ReadTimeout = 100 * time.Millisecond
			instance.Config.WriteTimeout = 200 * time.Millisecond
			instance.EnableHTTP2 = http2
			if http2 {
				instance.StartTLS()
			} else {
				instance.Start()
			}
			defer instance.Close()
			for _, test := range []struct {
				name, header string
				status       int
				marker       string
			}{
				{name: "legacy", status: 503},
				{name: "short", header: "50", status: 503, marker: "1"},
				{name: "long", header: "600", status: 200},
				{name: "unlimited", header: "0", status: 200},
			} {
				t.Run(test.name, func(t *testing.T) {
					var body bytes.Buffer
					form := multipart.NewWriter(&body)
					if err := form.WriteField("sample", "value"); err != nil {
						t.Fatal(err)
					}
					if err := form.Close(); err != nil {
						t.Fatal(err)
					}
					request, err := http.NewRequest(http.MethodPost, instance.URL+"/forms/test", &body)
					if err != nil {
						t.Fatal(err)
					}
					request.Header.Set("Content-Type", form.FormDataContentType())
					if test.header != "" {
						request.Header.Set(requestTimeoutHeader, test.header)
					}
					response, err := instance.Client().Do(request)
					if err != nil {
						t.Fatal(err)
					}
					defer response.Body.Close()
					if response.StatusCode != test.status || response.Header.Get("X-MDQ-Timeout-Exceeded") != test.marker {
						t.Fatalf("status = %d, header = %v", response.StatusCode, response.Header)
					}
				})
			}
			t.Run("concurrent requests", func(t *testing.T) {
				type result struct {
					status int
					err    error
				}
				results := make(chan result, 2)
				for _, timeout := range []string{"50", "600"} {
					go func(timeout string) {
						var body bytes.Buffer
						form := multipart.NewWriter(&body)
						if err := form.WriteField("sample", "value"); err != nil {
							results <- result{err: err}
							return
						}
						if err := form.Close(); err != nil {
							results <- result{err: err}
							return
						}
						request, err := http.NewRequest(http.MethodPost, instance.URL+"/forms/test", &body)
						if err != nil {
							results <- result{err: err}
							return
						}
						request.Header.Set("Content-Type", form.FormDataContentType())
						request.Header.Set(requestTimeoutHeader, timeout)
						response, err := instance.Client().Do(request)
						if err != nil {
							results <- result{err: err}
							return
						}
						response.Body.Close()
						results <- result{status: response.StatusCode}
					}(timeout)
				}
				statuses := map[int]int{}
				for range 2 {
					outcome := <-results
					if outcome.err != nil {
						t.Fatal(outcome.err)
					}
					statuses[outcome.status]++
				}
				if statuses[200] != 1 || statuses[503] != 1 {
					t.Fatalf("unexpected statuses: %v", statuses)
				}
			})
		})
	}
}

func TestClientDisconnectCancelsMultipartConversion(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	server := newEchoServer()
	server.Pre(latencyMiddleware(), rootPathMiddleware("/"), outputFilenameMiddleware(),
		telemetryMiddleware(slog.New(slog.DiscardHandler), "", ":3000", "Gotenberg-Trace", nil))
	fs := gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))
	server.POST("/forms/test", func(c *echo.Context) error {
		ctx := c.Get("context").(*Context)
		close(started)
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}, requestTimeoutMiddleware(), contextMiddleware(fs, time.Minute, 0, downloadFromConfig{disable: true}, archiveConfig{}), hardTimeoutMiddleware(time.Minute))
	instance := httptest.NewServer(server)
	defer instance.Close()

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("sample", "value"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	requestContext, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, instance.URL+"/forms/test", &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.Header.Set(requestTimeoutHeader, "0")
	result := make(chan error, 1)
	go func() {
		response, err := instance.Client().Do(request)
		if response != nil {
			response.Body.Close()
		}
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not cancel conversion")
	}
	if err := <-result; err == nil {
		t.Fatal("canceled request unexpectedly succeeded")
	}
}
