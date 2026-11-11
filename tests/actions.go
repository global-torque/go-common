package tests

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/global-torque/go-common/httputils/v2"
	"github.com/stretchr/testify/assert"
)

type TestContext struct {
	T *testing.T
	//nolint:containedctx
	Ctx context.Context
}

type (
	SomeAction     func(t TestContext) error
	ExpectedResult map[string]any
)

type ExpectedResponse struct {
	Code    int
	Body    []byte
	Headers http.Header
}

// Deprecated: use SendHTTPRequest instead.
func SendHTTPRequst(req httputils.Request, expected ExpectedResponse) SomeAction {
	return SendHTTPRequest(req, expected)
}

func SendHTTPRequest(req httputils.Request, expected ExpectedResponse) SomeAction {
	return func(t TestContext) error {
		newReq, err := httputils.CreateDefaultRequest(t.Ctx, req)
		//nolint:testifylint // The action records the assertion and returns the same error to its table runner.
		if !assert.NoError(t.T, err) {
			return err
		}

		doRequest := httputils.SendRequest
		if req.HttpClient != nil {
			//nolint:bodyclose // The selected helper reads and closes response bodies internally.
			doRequest = httputils.SendRequestWithClient(req.HttpClient)
		}

		//nolint:bodyclose // Request helpers close the body before returning response metadata.
		result, resp, err := doRequest(newReq)
		//nolint:testifylint // The action records the assertion and returns the same error to its table runner.
		if !assert.NoError(t.T, err) {
			return err
		}

		if !assert.NotNil(t.T, resp, "missing HTTP response") {
			return errors.New("missing HTTP response") //nolint:err113 // Each action reports its own missing-response failure.
		}

		assert.Equal(t.T, expected.Code, resp.StatusCode, "Invalid response code")

		if expected.Headers != nil {
			asserts := assert.New(t.T)

			for key := range expected.Headers {
				expectedValue := expected.Headers[key][0]
				actualValue := resp.Header.Get(key)

				if expectedValue == anyValuePlaceholder {
					continue
				}

				asserts.Equal(expectedValue, actualValue, "Invalid header value for %s", key)
			}
		}

		if expected.Body != nil {
			CompareJSONBody(t.T, result, expected.Body)
		}

		return nil
	}
}

func SendHTTPRequestFiles(
	req httputils.Request,
	body map[string]any,
	files map[string]string,
	expected ExpectedResponse,
) SomeAction {
	return func(t TestContext) error {
		newReq, err := httputils.CreateRequestWithFiles(t.Ctx, req, body, files)
		//nolint:testifylint // The action records the assertion and returns the same error to its table runner.
		if !assert.NoError(t.T, err) {
			return err
		}

		doRequest := httputils.SendRequest
		if req.HttpClient != nil {
			//nolint:bodyclose // The selected helper reads and closes response bodies internally.
			doRequest = httputils.SendRequestWithClient(req.HttpClient)
		}

		//nolint:bodyclose // Request helpers close the body before returning response metadata.
		result, resp, err := doRequest(newReq)
		//nolint:testifylint // The action records the assertion and returns the same error to its table runner.
		if !assert.NoError(t.T, err) {
			return err
		}

		if !assert.NotNil(t.T, resp, "missing HTTP response") {
			return errors.New("missing HTTP response") //nolint:err113 // Each action reports its own missing-response failure.
		}

		assert.Equal(t.T, expected.Code, resp.StatusCode, "Invalid response code")

		if expected.Headers != nil {
			asserts := assert.New(t.T)

			for key := range expected.Headers {
				expectedValue := expected.Headers[key][0]
				actualValue := resp.Header.Get(key)

				if expectedValue == anyValuePlaceholder {
					continue
				}

				asserts.Equal(expectedValue, actualValue, "Invalid header value for %s", key)
			}
		}

		if expected.Body != nil {
			CompareJSONBody(t.T, result, expected.Body)
		}

		return nil
	}
}

func Sleep(d time.Duration) SomeAction {
	return func(_ TestContext) error {
		time.Sleep(d)

		return nil
	}
}
